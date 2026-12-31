// Package l2 reads Hive L2 contract-protocol nodes: blocks, transactions and contract tables.
//
// Nothing is defaulted: the caller names both the node URLs and the L2 chain id.
package l2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/srbde/hive-anther/client"
)

// Options configures a Client. The zero value is usable.
type Options struct {
	Timeout          time.Duration // per request; 30s if zero
	UserAgent        string
	MaxResponseBytes int64 // client.DefaultMaxResponseBytes if zero
}

// Client reads from one or more nodes of a single L2 chain. It is safe for concurrent use.
type Client struct {
	nodes    []string
	chainID  string
	agent    string
	maxBytes int64
	http     *http.Client
	current  atomic.Uint32
}

// New returns a Client. Node URLs must be https, or http on a loopback host.
func New(nodes []string, chainID string, opts Options) (*Client, error) {
	if len(nodes) == 0 {
		return nil, errors.New("l2: at least one node URL is required")
	}
	if chainID == "" {
		return nil, errors.New("l2: chain id is required")
	}
	if err := client.ValidateNodeURLs(nodes, false); err != nil {
		return nil, fmt.Errorf("l2: %w", err)
	}
	trimmed := make([]string, len(nodes))
	for i, n := range nodes {
		trimmed[i] = strings.TrimRight(strings.TrimSpace(n), "/")
	}
	maxBytes := opts.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = client.DefaultMaxResponseBytes
	}
	return &Client{
		nodes:    trimmed,
		chainID:  chainID,
		agent:    opts.UserAgent,
		maxBytes: maxBytes,
		http:     client.NewHTTPClient(opts.Timeout, 0),
	}, nil
}

// ChainID is the L2 chain id the Client was built for.
func (c *Client) ChainID() string { return c.chainID }

// RPCError is an error the node answered with.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("l2: rpc error %d: %s", e.Code, e.Message) }

const codeInternal = -32603

// call posts one request to path ("blockchain" or "contracts"). Nodes that cannot be
// reached are skipped; an application error is returned as is. Each node is tried once,
// so the caller owns retry timing.
func (c *Client) call(ctx context.Context, path, method string, params, out any) error {
	body, err := json.Marshal(struct {
		Version string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", 1, method, params})
	if err != nil {
		return fmt.Errorf("l2: encode %s: %w", method, err)
	}

	var last error
	for range c.nodes {
		index := c.current.Load()
		result, err := c.post(ctx, c.nodes[int(index)%len(c.nodes)]+"/"+path, body)
		if err == nil {
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(result, out); err != nil {
				return fmt.Errorf("l2: decode %s: %w", method, err)
			}
			return nil
		}
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code != codeInternal {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last = err
		c.current.CompareAndSwap(index, index+1)
	}
	return fmt.Errorf("l2: %s failed on every node: %w", method, last)
}

func (c *Client) post(ctx context.Context, url string, body []byte) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.agent != "" {
		req.Header.Set("User-Agent", c.agent)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > c.maxBytes {
		return nil, fmt.Errorf("response body exceeded %d byte cap", c.maxBytes)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("invalid response: %w", err)
	}
	if envelope.Error != nil {
		return nil, envelope.Error
	}
	if envelope.Result == nil {
		return nil, errors.New("invalid response: no result")
	}
	return envelope.Result, nil
}
