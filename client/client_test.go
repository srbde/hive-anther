package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/srbde/hive-anther/transaction"
)

func TestClientGetNextNode(t *testing.T) {
	c := NewClient([]string{"http://node1", "http://node2"}, 30)

	node1 := c.GetNextNode()
	node2 := c.GetNextNode()
	node3 := c.GetNextNode()

	if node1 != "http://node1" || node2 != "http://node2" || node3 != "http://node1" {
		t.Fatalf("unexpected node rotation: %s %s %s", node1, node2, node3)
	}
}

func TestBuildPayload(t *testing.T) {
	c := NewClient([]string{"http://node"}, 30)

	payload, err := c.BuildPayload("condenser_api", "get_version", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if payload["params"].([]any) == nil {
		t.Fatalf("expected params to default to empty slice")
	}

	payload, err = c.BuildPayload("api", "method", map[string]any{"foo": "bar"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	params, ok := payload["params"].(map[string]any)
	if !ok || params["foo"] != "bar" {
		t.Fatalf("unexpected params value: %#v", payload["params"])
	}
}

func TestCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		method := payload["method"].(string)
		response := map[string]any{"jsonrpc": "2.0", "id": payload["id"]}

		if method == "condenser_api.get_dynamic_global_properties" {
			response["result"] = map[string]any{"head_block_number": 1}
		} else {
			response["error"] = map[string]any{"message": "boom"}
		}

		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	c := NewClient([]string{server.URL}, 30)

	result, err := c.Call("condenser_api", "get_dynamic_global_properties", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	respMap, ok := result.(map[string]any)
	if !ok || respMap["head_block_number"].(float64) != 1 {
		t.Fatalf("unexpected result: %#v", result)
	}

	if _, err := c.Call("other", "method", nil); err == nil {
		t.Fatalf("expected error for rpc error payload")
	}
}

func TestStreamBlocksAndOps(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		method := payload["method"].(string)
		response := map[string]any{"jsonrpc": "2.0", "id": payload["id"]}

		switch method {
		case "condenser_api.get_dynamic_global_properties":
			response["result"] = map[string]any{
				"head_block_number":           10.0,
				"last_irreversible_block_num": 8.0,
				"time":                        "2026-05-24T12:00:00",
			}
		case "condenser_api.get_block":
			params := payload["params"].([]any)
			blockNum := params[0].(float64)
			response["result"] = map[string]any{
				"block_id":  fmt.Sprintf("block-id-%d", int(blockNum)),
				"previous":  "prev-hash",
				"timestamp": "2026-05-24T12:00:00",
				"witness":   "initminer",
			}
		case "condenser_api.get_ops_in_block":
			params := payload["params"].([]any)
			blockNum := params[0].(float64)
			response["result"] = []any{
				map[string]any{
					"trx_id": "tx-123",
					"block":  blockNum,
					"op": []any{
						"transfer",
						map[string]any{
							"from":   "alice",
							"to":     "bob",
							"amount": "1.000 HIVE",
						},
					},
				},
				map[string]any{
					"trx_id": "tx-456",
					"block":  blockNum,
					"op": []any{
						"vote",
						map[string]any{
							"voter": "charlie",
						},
					},
				},
			}
		default:
			response["error"] = map[string]any{"message": "unknown method"}
		}

		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	c := NewClient([]string{server.URL}, 5)

	t.Run("StreamBlocks", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		blocks, errs := c.StreamBlocks(ctx, 8, Irreversible)

		select {
		case block := <-blocks:
			if block == nil || block.BlockID != "block-id-8" {
				t.Fatalf("expected block 8, got %#v", block)
			}
		case err := <-errs:
			t.Fatalf("unexpected error: %v", err)
		case <-ctx.Done():
			t.Fatalf("timeout waiting for block")
		}
	})

	t.Run("StreamOperations", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		ops, errs := c.StreamOperations(ctx, 8, Irreversible, []string{"transfer"})

		select {
		case op := <-ops:
			if op == nil || op.TrxID != "tx-123" {
				t.Fatalf("expected op trx_id tx-123, got %#v", op)
			}
			if len(op.Op) == 0 || op.Op[0] != "transfer" {
				t.Fatalf("expected transfer op, got %#v", op.Op)
			}
		case err := <-errs:
			t.Fatalf("unexpected error: %v", err)
		case <-ctx.Done():
			t.Fatalf("timeout waiting for operation")
		}
	})
}

func TestClientStickyFailover(t *testing.T) {
	c := NewClient([]string{"http://node1", "http://node2"}, 30)

	// Initially, it should return the first node as current (index 0)
	node1 := c.GetCurrentNode()
	if node1 != "http://node1" {
		t.Fatalf("expected http://node1, got %s", node1)
	}

	// Repeated calls to GetCurrentNode should remain sticky (still node 1)
	node2 := c.GetCurrentNode()
	if node2 != "http://node1" {
		t.Fatalf("expected http://node1, got %s", node2)
	}

	// Rotating should advance to the next node (node 2)
	next := c.RotateNode()
	if next != "http://node2" {
		t.Fatalf("expected http://node2, got %s", next)
	}

	// Now GetCurrentNode should return node 2
	curr := c.GetCurrentNode()
	if curr != "http://node2" {
		t.Fatalf("expected http://node2, got %s", curr)
	}

	// Rotating again should cycle back to node 1
	next2 := c.RotateNode()
	if next2 != "http://node1" {
		t.Fatalf("expected http://node1, got %s", next2)
	}
}

func TestCallStickyBehavior(t *testing.T) {
	var callCount1, callCount2 atomic.Int64

	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount1.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  map[string]any{"ok": true},
		})
	}))
	defer server1.Close()

	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount2.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  map[string]any{"ok": true},
		})
	}))
	defer server2.Close()

	c := NewClient([]string{server1.URL, server2.URL}, 30)

	// First call should hit server1
	_, err := c.Call("test", "method", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Second call should ALSO hit server1 because of sticky logic
	_, err = c.Call("test", "method", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if callCount1.Load() != 2 || callCount2.Load() != 0 {
		t.Fatalf("expected 2 calls to server1 and 0 to server2, got %d and %d", callCount1.Load(), callCount2.Load())
	}
}

func TestCallStickyFailover(t *testing.T) {
	var callCount1, callCount2 atomic.Int64

	// Server1 will fail (return 500 error / connection closed / transport error)
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount1.Add(1)
		// Close connection immediately to simulate transport error
		hj, ok := w.(http.Hijacker)
		if ok {
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		http.Error(w, "error", http.StatusInternalServerError)
	}))
	defer server1.Close()

	// Server2 will succeed
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount2.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  map[string]any{"ok": true},
		})
	}))
	defer server2.Close()

	c := NewClient([]string{server1.URL, server2.URL}, 30)

	// Call should first try server1, fail, rotate to server2, and succeed.
	_, err := c.Call("test", "method", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if callCount1.Load() != 1 || callCount2.Load() != 1 {
		t.Fatalf("expected 1 call to server1 and 1 to server2, got %d and %d", callCount1.Load(), callCount2.Load())
	}

	// Subsequent call should immediately hit server2 (since it is sticky now)
	_, err = c.Call("test", "method", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if callCount1.Load() != 1 || callCount2.Load() != 2 {
		t.Fatalf("expected server2 to be sticky, got call counts: server1=%d, server2=%d", callCount1.Load(), callCount2.Load())
	}
}

func TestGetBlockRange(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		method := payload["method"].(string)
		response := map[string]any{"jsonrpc": "2.0", "id": payload["id"]}

		if method == "block_api.get_block_range" {
			params := payload["params"].(map[string]any)
			start := params["starting_block_num"].(float64)
			count := params["count"].(float64)

			blocks := []any{}
			for i := 0; i < int(count); i++ {
				blocks = append(blocks, map[string]any{
					"block_id":  fmt.Sprintf("block-id-%d", int(start)+i),
					"previous":  "prev-hash",
					"timestamp": "2026-05-24T12:00:00",
					"witness":   "initminer",
				})
			}
			response["result"] = map[string]any{
				"blocks": blocks,
			}
		} else {
			response["error"] = map[string]any{"message": "unknown method"}
		}

		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	c := NewClient([]string{server.URL}, 30)

	blocks, err := c.GetBlockRange(100, 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(blocks) != 3 {
		t.Fatalf("expected 3 blocks, got %d", len(blocks))
	}

	if blocks[0].BlockID != "block-id-100" || blocks[1].BlockID != "block-id-101" || blocks[2].BlockID != "block-id-102" {
		t.Fatalf("unexpected block range response content")
	}

	// Test count = 0 validation
	if _, err := c.GetBlockRange(100, 0); err == nil || err.Error() != "block range count must be greater than 0" {
		t.Fatalf("expected error for count = 0, got: %v", err)
	}

	// Test count > 1000 validation
	if _, err := c.GetBlockRange(100, 1001); err == nil || err.Error() != "block range count cannot exceed 1000" {
		t.Fatalf("expected error for count > 1000, got: %v", err)
	}
}

func TestGetOpsInBlockRange(t *testing.T) {
	var concurrentCalls, maxConcurrentCalls int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt64(&concurrentCalls, 1)
		defer atomic.AddInt64(&concurrentCalls, -1)
		for {
			maxSoFar := atomic.LoadInt64(&maxConcurrentCalls)
			if cur <= maxSoFar || atomic.CompareAndSwapInt64(&maxConcurrentCalls, maxSoFar, cur) {
				break
			}
		}

		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		method := payload["method"].(string)
		response := map[string]any{"jsonrpc": "2.0", "id": payload["id"]}

		if method == "condenser_api.get_ops_in_block" {
			params := payload["params"].([]any)
			blockNum := int(params[0].(float64))
			response["result"] = []any{
				map[string]any{
					"trx_id":       fmt.Sprintf("trx-%d", blockNum),
					"block":        blockNum,
					"trx_in_block": 0,
					"op_in_trx":    0,
					"virtual_op":   false,
					"op":           []any{"vote", map[string]any{"voter": "alice"}},
				},
			}
		} else {
			response["error"] = map[string]any{"message": "unknown method"}
		}

		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	c := NewClient([]string{server.URL}, 30)

	ops, err := c.GetOpsInBlockRange(100, 50)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ops) != 50 {
		t.Fatalf("expected 50 ops, got %d", len(ops))
	}
	for i, op := range ops {
		expectedBlock := uint32(100 + i)
		if op.Block != expectedBlock {
			t.Fatalf("expected ops in block order, got op[%d].Block = %d, want %d", i, op.Block, expectedBlock)
		}
	}

	if atomic.LoadInt64(&maxConcurrentCalls) <= 1 {
		t.Fatalf("expected concurrent calls, max observed concurrency was %d", maxConcurrentCalls)
	}
	if atomic.LoadInt64(&maxConcurrentCalls) > opsInBlockRangeConcurrency {
		t.Fatalf("exceeded concurrency cap: max observed concurrency was %d", maxConcurrentCalls)
	}

	// Test count = 0 validation
	if _, err := c.GetOpsInBlockRange(100, 0); err == nil || err.Error() != "block range count must be greater than 0" {
		t.Fatalf("expected error for count = 0, got: %v", err)
	}

	// Test count > 1000 validation
	if _, err := c.GetOpsInBlockRange(100, 1001); err == nil || err.Error() != "block range count cannot exceed 1000" {
		t.Fatalf("expected error for count > 1000, got: %v", err)
	}
}

func TestClientFailoverHttpStatusAndJsonRpcCode(t *testing.T) {
	var callCount1, callCount2 atomic.Int64

	// Server 1 returns 502 Bad Gateway
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount1.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("502 Bad Gateway"))
	}))
	defer server1.Close()

	// Server 2 returns JSON-RPC -32603 Internal Error first time, succeeds second time
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callCount2.Add(1) == 1 {
			response := map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"error": map[string]any{
					"code":    -32603,
					"message": "Internal error",
				},
			}
			_ = json.NewEncoder(w).Encode(response)
			return
		}

		response := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  "success",
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server2.Close()

	c := NewClient([]string{server1.URL, server2.URL}, 30)

	res, err := c.Call("test", "method", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res != "success" {
		t.Fatalf("expected result 'success', got %v", res)
	}

	if callCount1.Load() != 2 {
		t.Fatalf("expected 2 calls to server1, got %d", callCount1.Load())
	}

	if callCount2.Load() != 2 {
		t.Fatalf("expected 2 calls to server2, got %d", callCount2.Load())
	}
}

func TestCallDoesNotFollowRedirects(t *testing.T) {
	var targetHits int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&targetHits, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  "redirected",
		})
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	c := NewClient([]string{redirector.URL}, 2)
	if _, err := c.Call("condenser_api", "get_config", nil); err == nil {
		t.Fatalf("expected error on redirect response")
	}
	if atomic.LoadInt64(&targetHits) != 0 {
		t.Fatalf("redirect target was contacted %d time(s)", targetHits)
	}
}

func TestCallRejectsOversizedResponse(t *testing.T) {
	big := make([]byte, 4096)
	for i := range big {
		big[i] = 'x'
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  string(big),
		})
	}))
	defer server.Close()

	c := NewClient([]string{server.URL}, 2)
	c.MaxResponseBytes = 512
	_, err := c.Call("condenser_api", "get_config", nil)
	if err == nil {
		t.Fatalf("expected error for oversized response")
	}
	if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("expected cap error, got: %v", err)
	}
}

func TestValidateNodeURLsAndOptions(t *testing.T) {
	if err := ValidateNodeURLs([]string{"https://api.hive.blog"}, false); err != nil {
		t.Fatalf("expected https ok: %v", err)
	}
	if err := ValidateNodeURLs([]string{"http://127.0.0.1:8091", "http://localhost", "http://[::1]:8091"}, false); err != nil {
		t.Fatalf("expected loopback http ok: %v", err)
	}
	if err := ValidateNodeURLs([]string{"http://api.hive.blog"}, false); err == nil {
		t.Fatalf("expected remote plain-http to fail when allowInsecure=false")
	}
	if err := ValidateNodeURLs([]string{"http://api.hive.blog"}, true); err != nil {
		t.Fatalf("expected remote plain-http ok when allowInsecure=true: %v", err)
	}
	if err := ValidateNodeURLs([]string{"ftp://api.hive.blog"}, true); err == nil {
		t.Fatalf("expected ftp scheme to fail")
	}
	if err := ValidateNodeURLs([]string{"not a url"}, true); err == nil {
		t.Fatalf("expected unparseable URL to fail")
	}

	if _, err := NewClientWithOptions([]string{"http://api.example.com"}, ClientOptions{RequireHTTPS: true}); err == nil {
		t.Fatalf("expected RequireHTTPS to reject remote http")
	}
	if _, err := NewClientWithOptions([]string{"http://127.0.0.1:8091"}, ClientOptions{RequireHTTPS: true}); err != nil {
		t.Fatalf("expected RequireHTTPS to allow loopback http: %v", err)
	}
}

func signedTestTx(t *testing.T) *transaction.Transaction {
	t.Helper()
	tx := transaction.NewTransaction(nil)
	tx.RefBlockNum = 1
	tx.RefBlockPrefix = 2
	tx.Expiration = time.Unix(1_800_000_000, 0).UTC()
	tx.AppendOp(&transaction.Transfer{
		From:   "alice",
		To:     "bob",
		Amount: "1.000 HIVE",
		Memo:   "",
	})
	if err := tx.Sign("5J3mBbAH58CpQ3Y5RNJpUKPE62SQ5tfcvU2JpbnkeyhfsYB1Jcn"); err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	return tx
}

func TestBroadcastTransactionSynchronous(t *testing.T) {
	tx := signedTestTx(t)
	txID, err := tx.ID()
	if err != nil {
		t.Fatalf("tx.ID failed: %v", err)
	}

	t.Run("not sent when empty nodes or unsigned", func(t *testing.T) {
		c := NewClient(nil, 2)
		if _, err := c.BroadcastTransactionSynchronous(tx); !errors.Is(err, ErrBroadcastNotSent) {
			t.Fatalf("expected ErrBroadcastNotSent, got %v", err)
		}
		unsigned := transaction.NewTransaction(nil)
		c2 := NewClient([]string{"http://127.0.0.1:1"}, 2)
		if _, err := c2.BroadcastTransactionSynchronous(unsigned); !errors.Is(err, ErrBroadcastNotSent) {
			t.Fatalf("expected ErrBroadcastNotSent, got %v", err)
		}
	})

	t.Run("failover and confirm", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer bad.Close()

		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"id":        txID,
					"block_num": 77,
					"trx_num":   3,
					"expired":   false,
				},
			})
		}))
		defer good.Close()

		c := NewClient([]string{bad.URL, good.URL}, 2)
		receipt, err := c.BroadcastTransactionSynchronous(tx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if receipt.TxID != txID || receipt.BlockNum == nil || *receipt.BlockNum != 77 || receipt.TrxNum == nil || *receipt.TrxNum != 3 {
			t.Fatalf("unexpected receipt: %+v", receipt)
		}
	})

	t.Run("single pass outcome unknown", func(t *testing.T) {
		var hitsA, hitsB int64
		a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt64(&hitsA, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result":  map[string]any{"id": strings.Repeat("00", 20), "expired": false},
			})
		}))
		defer a.Close()
		b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt64(&hitsB, 1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer b.Close()

		c := NewClient([]string{a.URL, b.URL}, 2)
		if _, err := c.BroadcastTransactionSynchronous(tx); !errors.Is(err, ErrBroadcastOutcomeUnknown) {
			t.Fatalf("expected ErrBroadcastOutcomeUnknown, got %v", err)
		}
		if atomic.LoadInt64(&hitsA) != 1 || atomic.LoadInt64(&hitsB) != 1 {
			t.Fatalf("expected single pass (1 hit each), got a=%d b=%d", hitsA, hitsB)
		}
	})

	t.Run("duplicate on first node or after connect refused is not success", func(t *testing.T) {
		dup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"error":   map[string]any{"code": -32000, "message": "Duplicate transaction"},
			})
		}))
		defer dup.Close()

		c := NewClient([]string{dup.URL}, 2)
		if _, err := c.BroadcastTransactionSynchronous(tx); !errors.Is(err, ErrBroadcastOutcomeUnknown) {
			t.Fatalf("expected ErrBroadcastOutcomeUnknown on first-node duplicate, got %v", err)
		}

		// Closed port refuses TCP connection; duplicate on second node must still not be trusted.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen failed: %v", err)
		}
		deadURL := "http://" + ln.Addr().String()
		_ = ln.Close()

		c2 := NewClient([]string{deadURL, dup.URL}, 2)
		if _, err := c2.BroadcastTransactionSynchronous(tx); !errors.Is(err, ErrBroadcastOutcomeUnknown) {
			t.Fatalf("expected ErrBroadcastOutcomeUnknown after connect-refused, got %v", err)
		}
	})

	// duplicateNode refuses every broadcast as a duplicate, and holds the transaction in
	// block 77 if included is set.
	duplicateNode := func(included bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			response := map[string]any{"jsonrpc": "2.0", "id": 1}
			switch {
			case request.Method != "account_history_api.get_transaction":
				response["error"] = map[string]any{"code": -32000, "message": "Duplicate transaction check failed"}
			case included:
				response["result"] = map[string]any{"transaction_id": txID, "block_num": 77, "transaction_num": 3}
			default:
				response["error"] = map[string]any{"code": -32003, "message": "Assert Exception: Unknown Transaction " + txID}
			}
			_ = json.NewEncoder(w).Encode(response)
		}))
	}
	badGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer badGateway.Close()

	t.Run("duplicate of a pending transaction is not success", func(t *testing.T) {
		pending := duplicateNode(false)
		defer pending.Close()

		c := NewClient([]string{badGateway.URL, pending.URL}, 2)
		receipt, err := c.BroadcastTransactionSynchronous(tx)
		if receipt != nil || !errors.Is(err, ErrBroadcastOutcomeUnknown) {
			t.Fatalf("expected ErrBroadcastOutcomeUnknown, got %+v, %v", receipt, err)
		}
		// Not ErrTransactionNotFound, which could be taken to mean it is safe to send anew.
		if errors.Is(err, ErrTransactionNotFound) || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("duplicate of an included transaction is confirmed", func(t *testing.T) {
		included := duplicateNode(true)
		defer included.Close()

		for _, nodes := range [][]string{{included.URL}, {badGateway.URL, included.URL}} {
			receipt, err := NewClient(nodes, 2).BroadcastTransactionSynchronous(tx)
			if err != nil {
				t.Fatalf("expected the located transaction to confirm, got: %v", err)
			}
			if receipt.TxID != txID || receipt.BlockNum == nil || *receipt.BlockNum != 77 || receipt.TrxNum == nil || *receipt.TrxNum != 3 {
				t.Fatalf("unexpected receipt: %+v", receipt)
			}
		}
	})
}

func TestGetWithdrawRoutesAndSavingsWithdrawFrom(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		method := payload["method"].(string)
		resp := map[string]any{"jsonrpc": "2.0", "id": 1}
		switch method {
		case "condenser_api.get_withdraw_routes":
			resp["result"] = []any{
				map[string]any{
					"id":           42,
					"from_account": "coldvault",
					"to_account":   "hotwallet",
					"percent":      10000,
					"auto_vest":    false,
				},
			}
		case "condenser_api.get_savings_withdraw_from":
			resp["result"] = []any{
				map[string]any{
					"id":         99,
					"from":       "coldvault",
					"to":         "hotwallet",
					"memo":       "tranche-1",
					"request_id": 7,
					"amount":     "250.000 HBD",
					"complete":   "2026-06-18T12:00:00",
				},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	c := NewClient([]string{server.URL}, 2)
	routes, err := c.GetWithdrawRoutes("coldvault", "outgoing")
	if err != nil {
		t.Fatalf("GetWithdrawRoutes failed: %v", err)
	}
	if len(routes) != 1 || routes[0].ID != 42 || routes[0].Percent != 10000 || routes[0].AutoVest {
		t.Fatalf("unexpected routes: %+v", routes)
	}

	withdrawals, err := c.GetSavingsWithdrawFrom("coldvault")
	if err != nil {
		t.Fatalf("GetSavingsWithdrawFrom failed: %v", err)
	}
	if len(withdrawals) != 1 || withdrawals[0].ID != 99 || withdrawals[0].RequestID != 7 || withdrawals[0].Amount != "250.000 HBD" {
		t.Fatalf("unexpected withdrawals: %+v", withdrawals)
	}
}
