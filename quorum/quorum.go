// Package quorum implements quorum JSON-RPC reads across distinct Hive nodes so callers
// never trust a single endpoint.
//
// This package is mechanism, not policy: Collect queries distinct nodes (preferred node
// first, failing or rate-limited nodes last), decodes each answer, and lets a caller-supplied
// done predicate decide when enough answers have been gathered. IdenticalGroup,
// IdenticalGroupFunc, and HighestClusterBy cover common agreement rules, and CallQuorum /
// CallQuorumEqual wrap the N-identical shortcut.
package quorum

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/srbde/hive-anther/client"
)

// FailureKind classifies why one node failed to produce a usable answer.
type FailureKind int

const (
	// FailureTransport covers connection, TLS, or body read errors.
	FailureTransport FailureKind = iota
	// FailureHTTP covers non-2xx HTTP status codes other than 429.
	FailureHTTP
	// FailureRateLimited covers HTTP 429; the node is placed on a longer cooldown.
	FailureRateLimited
	// FailureRPC covers JSON-RPC error responses or missing result fields.
	FailureRPC
	// FailureTimeout covers nodes that did not answer within AllReadyTimeout.
	FailureTimeout
	// FailurePayload covers oversized or unparseable JSON bodies. No cooldown.
	FailurePayload
	// FailureRejected covers answers rejected by the caller's decode function. No cooldown.
	FailureRejected
)

// NodeFailure records a single failed node query during a Collect round or CallNode call.
type NodeFailure struct {
	// Node is the index into Client.Nodes().
	Node    int
	URL     string
	Kind    FailureKind
	Message string
}

func (f *NodeFailure) Error() string {
	if f.URL == "" {
		return fmt.Sprintf("node %d: %s", f.Node, f.Message)
	}
	return fmt.Sprintf("%s: %s", f.URL, f.Message)
}

// Answer pairs a decoded value with the node index that returned it.
type Answer[T any] struct {
	Node  int
	Value T
}

// Collected holds everything gathered during one Collect round.
type Collected[T any] struct {
	Answers           []Answer[T]
	Failures          []NodeFailure
	SawPayloadFailure bool
}

var (
	// ErrAllNodesFailed indicates no node returned a usable answer.
	ErrAllNodesFailed = errors.New("all nodes failed")
	// ErrPayload indicates nodes returned oversized or malformed payloads and none gave a usable answer.
	ErrPayload = errors.New("invalid node payload")
	// ErrQuorumNotReached indicates answers arrived but too few agreed.
	ErrQuorumNotReached = errors.New("quorum not reached")
)

// QuorumError wraps a sentinel quorum failure kind with diagnostic details.
type QuorumError struct {
	Kind   error
	Detail string
}

func (e *QuorumError) Error() string {
	return fmt.Sprintf("%s: %s", e.Kind.Error(), e.Detail)
}

func (e *QuorumError) Unwrap() error {
	return e.Kind
}

func (e *QuorumError) Is(target error) bool {
	return target == e.Kind
}

// NoAnswerError returns the appropriate QuorumError when Collected.Answers is empty.
func (c *Collected[T]) NoAnswerError() error {
	msg := "no endpoints configured"
	if len(c.Failures) > 0 {
		last := c.Failures[len(c.Failures)-1]
		msg = fmt.Sprintf("%s: %s", last.URL, last.Message)
	}
	if c.SawPayloadFailure {
		return &QuorumError{Kind: ErrPayload, Detail: msg}
	}
	return &QuorumError{Kind: ErrAllNodesFailed, Detail: msg}
}

// CollectOptions controls how Collect fans out one round.
type CollectOptions struct {
	// AllReady asks every node not in cooldown concurrently (each bounded by
	// AllReadyTimeout) instead of stopping as soon as done is satisfied.
	AllReady bool
	// FirstWave queries up to this many ready nodes concurrently in the first wave
	// (0 = strictly sequential). Ignored when AllReady is true.
	FirstWave int
}

// Options configures a QuorumClient. Zero values use sensible defaults.
type Options struct {
	// Quorum is the number of distinct nodes that must agree (default 2).
	Quorum            int
	Timeout           time.Duration
	ConnectTimeout    time.Duration
	UserAgent         string
	MaxResponseBytes  int64
	RequireHTTPS      bool
	RateLimitCooldown time.Duration
	ErrorCooldown     time.Duration
	AllReadyTimeout   time.Duration
}

// Client performs quorum JSON-RPC reads across distinct Hive nodes.
type Client struct {
	nodes             []string
	quorum            int
	httpClient        *http.Client
	userAgent         string
	maxResponseBytes  int64
	rateLimitCooldown time.Duration
	errorCooldown     time.Duration
	allReadyTimeout   time.Duration
	cursor            atomic.Uint64
	startedAt         time.Time
	cooldownUntilMs   []atomic.Int64
}

// NewClient constructs a validated QuorumClient over distinct, normalized node URLs.
func NewClient(rawNodes []string, opts Options) (*Client, error) {
	nodes := make([]string, 0, len(rawNodes))
	for _, raw := range rawNodes {
		n := strings.TrimRight(strings.TrimSpace(raw), "/")
		if n == "" {
			continue
		}
		dup := false
		for _, existing := range nodes {
			if strings.EqualFold(existing, n) {
				dup = true
				break
			}
		}
		if !dup {
			nodes = append(nodes, n)
		}
	}

	if err := client.ValidateNodeURLs(nodes, !opts.RequireHTTPS); err != nil {
		return nil, err
	}

	q := opts.Quorum
	if q == 0 {
		q = 2
	}
	if q < 1 || q > len(nodes) {
		return nil, fmt.Errorf("quorum %d must be between 1 and the number of distinct nodes (%d)", q, len(nodes))
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	connectTimeout := opts.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = 5 * time.Second
	}
	maxBytes := opts.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = client.DefaultMaxResponseBytes
	}
	rlCooldown := opts.RateLimitCooldown
	if rlCooldown <= 0 {
		rlCooldown = 45 * time.Second
	}
	errCooldown := opts.ErrorCooldown
	if errCooldown <= 0 {
		errCooldown = 20 * time.Second
	}
	allReadyTimeout := opts.AllReadyTimeout
	if allReadyTimeout <= 0 {
		allReadyTimeout = 4 * time.Second
	}

	return &Client{
		nodes:             nodes,
		quorum:            q,
		httpClient:        client.NewHTTPClient(timeout, connectTimeout),
		userAgent:         opts.UserAgent,
		maxResponseBytes:  maxBytes,
		rateLimitCooldown: rlCooldown,
		errorCooldown:     errCooldown,
		allReadyTimeout:   allReadyTimeout,
		startedAt:         time.Now(),
		cooldownUntilMs:   make([]atomic.Int64, len(nodes)),
	}, nil
}

// Quorum returns the configured agreement threshold.
func (c *Client) Quorum() int {
	return c.quorum
}

// Nodes returns the distinct, normalized node URLs; Answer.Node indexes into this slice.
func (c *Client) Nodes() []string {
	out := make([]string, len(c.nodes))
	copy(out, c.nodes)
	return out
}

// Prefer makes node the first one queried in subsequent rounds.
func (c *Client) Prefer(node int) {
	if node >= 0 {
		c.cursor.Store(uint64(node))
	}
}

func (c *Client) nowMs() int64 {
	return time.Since(c.startedAt).Milliseconds()
}

func (c *Client) setCooldown(idx int, d time.Duration) {
	until := c.nowMs() + d.Milliseconds()
	c.cooldownUntilMs[idx].Store(until)
}

type endpointResult[R any] struct {
	value   R
	ok      bool
	kind    FailureKind
	message string
}

func callEndpoint[R any](ctx context.Context, c *Client, nodeURL string, payloadBytes []byte) endpointResult[R] {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, nodeURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return endpointResult[R]{kind: FailureTransport, message: fmt.Sprintf("request error: %v", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return endpointResult[R]{kind: FailureTimeout, message: "no answer in time"}
		}
		return endpointResult[R]{kind: FailureTransport, message: fmt.Sprintf("transport error: %v", err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kind := FailureHTTP
		if resp.StatusCode == http.StatusTooManyRequests {
			kind = FailureRateLimited
		}
		return endpointResult[R]{kind: kind, message: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	if resp.ContentLength > c.maxResponseBytes {
		return endpointResult[R]{kind: FailurePayload, message: fmt.Sprintf("response body exceeded %d byte cap", c.maxResponseBytes)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
	if err != nil {
		return endpointResult[R]{kind: FailureTransport, message: fmt.Sprintf("body read error: %v", err)}
	}
	if int64(len(body)) > c.maxResponseBytes {
		return endpointResult[R]{kind: FailurePayload, message: fmt.Sprintf("response body exceeded %d byte cap", c.maxResponseBytes)}
	}

	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawObj); err != nil {
		return endpointResult[R]{kind: FailurePayload, message: fmt.Sprintf("json decode error: %v", err)}
	}

	if rawErr, hasErr := rawObj["error"]; hasErr {
		trimmed := bytes.TrimSpace(rawErr)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return endpointResult[R]{kind: FailureRPC, message: fmt.Sprintf("rpc error %s", string(trimmed))}
		}
	}

	rawResult, hasResult := rawObj["result"]
	if !hasResult {
		return endpointResult[R]{kind: FailureRPC, message: "missing result field"}
	}

	var decoded R
	if err := json.Unmarshal(rawResult, &decoded); err != nil {
		return endpointResult[R]{kind: FailurePayload, message: fmt.Sprintf("json decode error: %v", err)}
	}
	return endpointResult[R]{value: decoded, ok: true}
}

func recordResult[R, T any](
	c *Client,
	idx int,
	res endpointResult[R],
	decode func(R) (T, error),
	done func([]Answer[T]) bool,
	out *Collected[T],
) bool {
	if res.ok {
		val, err := decode(res.value)
		if err != nil {
			out.Failures = append(out.Failures, NodeFailure{
				Node:    idx,
				URL:     c.nodes[idx],
				Kind:    FailureRejected,
				Message: err.Error(),
			})
			return false
		}
		c.cooldownUntilMs[idx].Store(0)
		out.Answers = append(out.Answers, Answer[T]{Node: idx, Value: val})
		return done(out.Answers)
	}

	switch res.kind {
	case FailurePayload:
		out.SawPayloadFailure = true
	case FailureRateLimited:
		c.setCooldown(idx, c.rateLimitCooldown)
	default:
		c.setCooldown(idx, c.errorCooldown)
	}
	out.Failures = append(out.Failures, NodeFailure{
		Node:    idx,
		URL:     c.nodes[idx],
		Kind:    res.kind,
		Message: res.message,
	})
	return false
}

// Collect queries distinct nodes (starting at the preferred node, cooled nodes last),
// decodes each answer with decode, and stops once done returns true or all nodes have
// been tried. When opts.AllReady is true, all nodes not in cooldown are queried
// concurrently with AllReadyTimeout before falling back to cooled nodes.
func Collect[R, T any](
	ctx context.Context,
	c *Client,
	method string,
	params any,
	opts CollectOptions,
	decode func(R) (T, error),
	done func([]Answer[T]) bool,
) Collected[T] {
	if params == nil {
		params = []any{}
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})

	n := len(c.nodes)
	out := Collected[T]{}
	if n == 0 {
		return out
	}

	start := int(c.cursor.Load() % uint64(n))
	now := c.nowMs()
	ready := make([]int, 0, n)
	cooled := make([]int, 0, n)
	for o := range n {
		idx := (start + o) % n
		if c.cooldownUntilMs[idx].Load() <= now {
			ready = append(ready, idx)
		} else {
			cooled = append(cooled, idx)
		}
	}
	readyNow := len(ready)
	ready = append(ready, cooled...)

	startPos := 0
	if opts.AllReady {
		startPos = readyNow
	} else if opts.FirstWave > 0 {
		startPos = min(opts.FirstWave, readyNow)
	}

	if startPos > 0 {
		results := make([]endpointResult[R], startPos)
		var wg sync.WaitGroup
		for i := range startPos {
			idx := ready[i]
			wg.Add(1)
			go func(pos, nodeIdx int) {
				defer wg.Done()
				callCtx := ctx
				var cancel context.CancelFunc
				if opts.AllReady {
					callCtx, cancel = context.WithTimeout(ctx, c.allReadyTimeout)
					defer cancel()
				}
				results[pos] = callEndpoint[R](callCtx, c, c.nodes[nodeIdx], payloadBytes)
			}(i, idx)
		}
		wg.Wait()

		waveDone := false
		for i := range startPos {
			if recordResult(c, ready[i], results[i], decode, done, &out) {
				waveDone = true
			}
		}
		if waveDone {
			return out
		}
	}

	for _, idx := range ready[startPos:] {
		res := callEndpoint[R](ctx, c, c.nodes[idx], payloadBytes)
		if recordResult(c, idx, res, decode, done, &out) {
			break
		}
	}
	return out
}

// CallNode queries one specific node (an index into c.Nodes()) and decodes its JSON-RPC result.
//
// For reads that must stay on one node — such as a history query that has to be at least as
// recent as a head block the same node just reported, or confirming a claimed block against the
// node claiming it. Uses the same size cap, redirect policy, failure classification, and
// cooldown bookkeeping as Collect (success clears cooldown, Payload sets none, RateLimited and
// other errors deprioritize the node for later Collect rounds).
//
// Returned errors are of concrete type *NodeFailure.
func CallNode[R any](ctx context.Context, c *Client, node int, method string, params any) (R, error) {
	var zero R
	if node < 0 || node >= len(c.nodes) {
		return zero, &NodeFailure{
			Node:    node,
			Kind:    FailureRPC,
			Message: fmt.Sprintf("no node with index %d (%d configured)", node, len(c.nodes)),
		}
	}
	if params == nil {
		params = []any{}
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})

	url := c.nodes[node]
	res := callEndpoint[R](ctx, c, url, payloadBytes)
	if res.ok {
		c.cooldownUntilMs[node].Store(0)
		return res.value, nil
	}

	switch res.kind {
	case FailurePayload:
	case FailureRateLimited:
		c.setCooldown(node, c.rateLimitCooldown)
	default:
		c.setCooldown(node, c.errorCooldown)
	}
	return zero, &NodeFailure{
		Node:    node,
		URL:     url,
		Kind:    res.kind,
		Message: res.message,
	}
}

// CallQuorum performs the simplest quorum read for comparable types: Quorum() distinct
// nodes must return identical values.
func CallQuorum[T comparable](ctx context.Context, c *Client, method string, params any) (T, error) {
	return CallQuorumEqual(ctx, c, method, params, func(a, b T) bool { return a == b })
}

// CallQuorumEqual performs a quorum read using a custom equality predicate eq.
func CallQuorumEqual[T any](ctx context.Context, c *Client, method string, params any, eq func(a, b T) bool) (T, error) {
	var zero T
	q := c.quorum
	firstWave := 0
	if q <= 2 {
		firstWave = q
	}
	got := Collect(
		ctx,
		c,
		method,
		params,
		CollectOptions{AllReady: false, FirstWave: firstWave},
		func(r T) (T, error) { return r, nil },
		func(a []Answer[T]) bool { return IdenticalGroupFunc(a, q, eq) >= 0 },
	)
	if len(got.Answers) == 0 {
		return zero, got.NoAnswerError()
	}
	if i := IdenticalGroupFunc(got.Answers, q, eq); i >= 0 {
		winner := got.Answers[i]
		c.Prefer(winner.Node)
		return winner.Value, nil
	}
	return zero, &QuorumError{
		Kind:   ErrQuorumNotReached,
		Detail: fmt.Sprintf("%d node(s) answered, no %d identical answers", len(got.Answers), q),
	}
}

// IdenticalGroup returns the index in answers of a value equal to at least quorum-1
// others (so quorum in total), or -1 if none exists.
func IdenticalGroup[T comparable](answers []Answer[T], quorum int) int {
	return IdenticalGroupFunc(answers, quorum, func(a, b T) bool { return a == b })
}

// IdenticalGroupFunc is like IdenticalGroup with a custom equality predicate.
func IdenticalGroupFunc[T any](answers []Answer[T], quorum int, eq func(a, b T) bool) int {
	if quorum <= 0 {
		return -1
	}
	for i := range answers {
		count := 0
		for j := range answers {
			if eq(answers[i].Value, answers[j].Value) {
				count++
			}
		}
		if count >= quorum {
			return i
		}
	}
	return -1
}

// HighestClusterBy returns the indices in answers of the highest group of at least
// quorum answers whose key values all lie within maxSpread of each other, ordered by
// key ascending (so the quorum-th from the end is a value reached by quorum members).
// Returns nil if no such cluster exists.
func HighestClusterBy[T any](answers []Answer[T], quorum int, key func(T) uint64, maxSpread uint64) []int {
	if quorum <= 0 || len(answers) < quorum {
		return nil
	}
	type entry struct {
		k   uint64
		pos int
	}
	ordered := make([]entry, len(answers))
	for i, a := range answers {
		ordered[i] = entry{k: key(a.Value), pos: i}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].k < ordered[j].k
	})

	for right := len(ordered); right >= quorum; right-- {
		hi := ordered[right-1].k
		left := right - 1
		for left > 0 && hi-ordered[left-1].k <= maxSpread {
			left--
		}
		if right-left >= quorum {
			out := make([]int, right-left)
			for i := left; i < right; i++ {
				out[i-left] = ordered[i].pos
			}
			return out
		}
	}
	return nil
}
