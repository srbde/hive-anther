package quorum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeAnswers[T any](vals ...T) []Answer[T] {
	out := make([]Answer[T], len(vals))
	for i, v := range vals {
		out[i] = Answer[T]{Node: i, Value: v}
	}
	return out
}

func TestIdenticalGroup(t *testing.T) {
	if got := IdenticalGroup(makeAnswers(1, 2, 1), 2); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
	if got := IdenticalGroup(makeAnswers(1, 2, 3), 2); got != -1 {
		t.Fatalf("got %d, want -1", got)
	}
	if got := IdenticalGroup(makeAnswers(7), 1); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
	if got := IdenticalGroup(makeAnswers(7, 7), 0); got != -1 {
		t.Fatalf("got %d, want -1", got)
	}
}

func TestHighestClusterBy(t *testing.T) {
	k := func(v uint64) uint64 { return v }
	// Two lagging nodes near 100, two leaders near 1000: leaders win.
	got := HighestClusterBy(makeAnswers[uint64](100, 110, 1000, 1010), 2, k, 200)
	if !reflect.DeepEqual(got, []int{2, 3}) {
		t.Fatalf("got %v, want [2 3]", got)
	}
	// A lone leader far ahead cannot form a cluster by itself.
	got = HighestClusterBy(makeAnswers[uint64](100, 110, 5000), 2, k, 200)
	if !reflect.DeepEqual(got, []int{0, 1}) {
		t.Fatalf("got %v, want [0 1]", got)
	}
	// Nobody within spread.
	if got := HighestClusterBy(makeAnswers[uint64](0, 1000, 2000), 2, k, 200); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
	if got := HighestClusterBy(makeAnswers[uint64](5), 2, k, 200); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
	if got := HighestClusterBy(makeAnswers[uint64](5, 6), 0, k, 200); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
}

func mockNode(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func okJSON(v any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": v})
	return string(b)
}

func TestNewClientValidationAndDedup(t *testing.T) {
	if _, err := NewClient([]string{"http://127.0.0.1:1"}, Options{Quorum: 2}); err == nil {
		t.Fatalf("expected error when quorum > nodes")
	}
	// Duplicates (case, trailing slash) must not count twice toward quorum.
	if _, err := NewClient([]string{"http://127.0.0.1:1", "HTTP://127.0.0.1:1/"}, Options{Quorum: 2}); err == nil {
		t.Fatalf("expected duplicate URLs to be deduplicated")
	}
	if _, err := NewClient([]string{"http://example.com", "http://example.org"}, Options{Quorum: 2, RequireHTTPS: true}); err == nil {
		t.Fatalf("expected RequireHTTPS to reject plain http")
	}
}

func TestCallQuorumAgreementAndDisagreement(t *testing.T) {
	ctx := context.Background()
	a, _ := mockNode(t, 200, okJSON("real"))
	b, _ := mockNode(t, 200, okJSON("real"))
	c, err := NewClient([]string{a.URL, b.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	v, err := CallQuorum[string](ctx, c, "m", nil)
	if err != nil || v != "real" {
		t.Fatalf("got (%q, %v), want (real, nil)", v, err)
	}

	x, _ := mockNode(t, 200, okJSON("A"))
	y, _ := mockNode(t, 200, okJSON("B"))
	c2, _ := NewClient([]string{x.URL, y.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})
	if _, err := CallQuorum[string](ctx, c2, "m", nil); !errors.Is(err, ErrQuorumNotReached) {
		t.Fatalf("expected ErrQuorumNotReached, got %v", err)
	}
}

func TestOneDishonestNodeTieBreak(t *testing.T) {
	ctx := context.Background()
	liar, _ := mockNode(t, 200, okJSON("forged"))
	h1, _ := mockNode(t, 200, okJSON("real"))
	h2, _ := mockNode(t, 200, okJSON("real"))
	c, _ := NewClient([]string{liar.URL, h1.URL, h2.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})
	v, err := CallQuorum[string](ctx, c, "m", nil)
	if err != nil || v != "real" {
		t.Fatalf("got (%q, %v), want (real, nil)", v, err)
	}
}

func TestFailingNodeGoesOnCooldownAndIsSkipped(t *testing.T) {
	ctx := context.Background()
	bad, badHits := mockNode(t, 500, "")
	g1, _ := mockNode(t, 200, okJSON(1))
	g2, _ := mockNode(t, 200, okJSON(1))
	c, _ := NewClient([]string{bad.URL, g1.URL, g2.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})

	v, err := CallQuorum[int](ctx, c, "m", nil)
	if err != nil || v != 1 {
		t.Fatalf("round 1: got (%d, %v), want (1, nil)", v, err)
	}
	if badHits.Load() != 1 {
		t.Fatalf("expected 1 hit on bad node, got %d", badHits.Load())
	}

	c.Prefer(0)
	if _, err := CallQuorum[int](ctx, c, "m", nil); err != nil {
		t.Fatalf("round 2 failed: %v", err)
	}
	if badHits.Load() != 1 {
		t.Fatalf("cooled node was queried again (hits=%d)", badHits.Load())
	}
}

func TestRateLimitedAndOversizedPayloadFlagged(t *testing.T) {
	ctx := context.Background()
	rl, _ := mockNode(t, 429, "")
	huge, _ := mockNode(t, 200, okJSON(strings.Repeat("x", 4096)))
	c, _ := NewClient([]string{rl.URL, huge.URL}, Options{
		Quorum:           1,
		MaxResponseBytes: 512,
		Timeout:          2 * time.Second,
	})
	got := Collect(ctx, c, "m", nil, CollectOptions{}, func(v any) (any, error) { return v, nil }, func(a []Answer[any]) bool {
		return len(a) > 0
	})
	if len(got.Answers) != 0 || !got.SawPayloadFailure {
		t.Fatalf("unexpected collected: %+v", got)
	}
	var sawRL, sawPayload bool
	for _, f := range got.Failures {
		if f.Kind == FailureRateLimited {
			sawRL = true
		}
		if f.Kind == FailurePayload {
			sawPayload = true
		}
	}
	if !sawRL || !sawPayload {
		t.Fatalf("expected both RateLimited and Payload failures, got %+v", got.Failures)
	}
	if !errors.Is(got.NoAnswerError(), ErrPayload) {
		t.Fatalf("expected ErrPayload, got %v", got.NoAnswerError())
	}
}

func TestAllReadyAndRejectedDecode(t *testing.T) {
	ctx := context.Background()
	a, _ := mockNode(t, 200, okJSON(5))
	b, _ := mockNode(t, 200, okJSON(-1))
	d, _ := mockNode(t, 200, okJSON(5))
	c, _ := NewClient([]string{a.URL, b.URL, d.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})

	got := Collect(
		ctx,
		c,
		"m",
		nil,
		CollectOptions{AllReady: true},
		func(v int64) (int64, error) {
			if v < 0 {
				return 0, fmt.Errorf("negative %d", v)
			}
			return v, nil
		},
		func([]Answer[int64]) bool { return false },
	)
	if len(got.Answers) != 2 || got.SawPayloadFailure {
		t.Fatalf("unexpected collected: %+v", got)
	}
	if len(got.Failures) != 1 || got.Failures[0].Kind != FailureRejected {
		t.Fatalf("expected 1 Rejected failure, got %+v", got.Failures)
	}
}

func TestNullResultValidForPointerAndErrorTakesPrecedence(t *testing.T) {
	ctx := context.Background()
	n1, _ := mockNode(t, 200, okJSON(nil))
	n2, _ := mockNode(t, 200, okJSON(nil))
	c, _ := NewClient([]string{n1.URL, n2.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})
	v, err := CallQuorum[*uint64](ctx, c, "get_block", []any{999999})
	if err != nil || v != nil {
		t.Fatalf("expected (nil, nil) for null result, got (%v, %v)", v, err)
	}

	errWithResult := `{"jsonrpc":"2.0","id":1,"result":"not-a-number","error":{"code":-32603,"message":"internal error"}}`
	errNode, _ := mockNode(t, 200, errWithResult)
	c2, _ := NewClient([]string{errNode.URL}, Options{Quorum: 1, Timeout: 2 * time.Second})
	got := Collect(ctx, c2, "m", nil, CollectOptions{}, func(v uint64) (uint64, error) { return v, nil }, func(a []Answer[uint64]) bool {
		return len(a) > 0
	})
	if len(got.Answers) != 0 || got.SawPayloadFailure || len(got.Failures) != 1 || got.Failures[0].Kind != FailureRPC {
		t.Fatalf("expected FailureRPC without SawPayloadFailure, got %+v", got)
	}
}

func TestFirstWaveDoesNotHitCooledNodesWhenReadyNodesSuffice(t *testing.T) {
	ctx := context.Background()
	bad, badHits := mockNode(t, 500, "")
	good, _ := mockNode(t, 200, okJSON(42))
	c, _ := NewClient([]string{bad.URL, good.URL}, Options{Quorum: 1, Timeout: 2 * time.Second})

	got := Collect(ctx, c, "m", nil, CollectOptions{}, func(v int) (int, error) { return v, nil }, func(a []Answer[int]) bool {
		return len(a) > 0
	})
	if len(got.Answers) != 1 || badHits.Load() != 1 {
		t.Fatalf("round 1 unexpected: %+v hits=%d", got, badHits.Load())
	}

	c.Prefer(0)
	got = Collect(ctx, c, "m", nil, CollectOptions{FirstWave: 2}, func(v int) (int, error) { return v, nil }, func(a []Answer[int]) bool {
		return len(a) > 0
	})
	if len(got.Answers) != 1 || got.Answers[0].Value != 42 {
		t.Fatalf("round 2 unexpected answers: %+v", got)
	}
	if badHits.Load() != 1 {
		t.Fatalf("cooled node was queried during FirstWave (hits=%d)", badHits.Load())
	}
}

func TestCallNodeAsksOnlyThatNode(t *testing.T) {
	ctx := context.Background()
	a, hitsA := mockNode(t, 200, okJSON("from-a"))
	b, hitsB := mockNode(t, 200, okJSON("from-b"))
	c, _ := NewClient([]string{a.URL, b.URL}, Options{Quorum: 2, Timeout: 2 * time.Second})

	v, err := CallNode[string](ctx, c, 1, "m", nil)
	if err != nil || v != "from-b" {
		t.Fatalf("got (%q, %v), want (from-b, nil)", v, err)
	}
	if hitsA.Load() != 0 || hitsB.Load() != 1 {
		t.Fatalf("expected hits a=0 b=1, got a=%d b=%d", hitsA.Load(), hitsB.Load())
	}
}

func TestCallNodeClassifiesFailuresAndFeedsCooldown(t *testing.T) {
	ctx := context.Background()
	bad, badHits := mockNode(t, 500, "")
	good, _ := mockNode(t, 200, okJSON(1))
	c, _ := NewClient([]string{bad.URL, good.URL}, Options{Quorum: 1, Timeout: 2 * time.Second})

	_, err := CallNode[int](ctx, c, 0, "m", nil)
	var nf *NodeFailure
	if !errors.As(err, &nf) || nf.Node != 0 || nf.Kind != FailureHTTP {
		t.Fatalf("expected *NodeFailure(node=0, FailureHTTP), got %v", err)
	}
	if badHits.Load() != 1 {
		t.Fatalf("expected 1 hit on bad node, got %d", badHits.Load())
	}

	c.Prefer(0)
	got := Collect(ctx, c, "m", nil, CollectOptions{}, func(v int) (int, error) { return v, nil }, func(a []Answer[int]) bool {
		return len(a) > 0
	})
	if len(got.Answers) != 1 || got.Answers[0].Node != 1 {
		t.Fatalf("expected answer from node 1, got %+v", got.Answers)
	}
	if badHits.Load() != 1 {
		t.Fatalf("cooled node was queried again (hits=%d)", badHits.Load())
	}
}

func TestCallNodePayloadNoCooldownAndBadIndex(t *testing.T) {
	ctx := context.Background()
	huge, hugeHits := mockNode(t, 200, okJSON(strings.Repeat("x", 4096)))
	good, _ := mockNode(t, 200, okJSON("ok"))
	c, _ := NewClient([]string{huge.URL, good.URL}, Options{
		Quorum:           1,
		MaxResponseBytes: 512,
		Timeout:          2 * time.Second,
	})

	_, err := CallNode[string](ctx, c, 0, "m", nil)
	var nf *NodeFailure
	if !errors.As(err, &nf) || nf.Kind != FailurePayload {
		t.Fatalf("expected FailurePayload, got %v", err)
	}
	// Payload failure sets no cooldown, so Collect still tries node 0 first.
	c.Prefer(0)
	got := Collect(ctx, c, "m", nil, CollectOptions{}, func(v string) (string, error) { return v, nil }, func(a []Answer[string]) bool {
		return len(a) > 0
	})
	if hugeHits.Load() != 2 || len(got.Answers) != 1 || got.Answers[0].Node != 1 {
		t.Fatalf("expected hugeHits=2 and answer from node 1, got hits=%d answers=%+v", hugeHits.Load(), got.Answers)
	}

	_, err = CallNode[string](ctx, c, 7, "m", nil)
	if !errors.As(err, &nf) || nf.Kind != FailureRPC || !strings.Contains(nf.Message, "no node with index 7") {
		t.Fatalf("expected out-of-range NodeFailure, got %v", err)
	}
}
