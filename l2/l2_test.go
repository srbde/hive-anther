package l2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

var ctx = context.Background()

type request struct {
	Path   string
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

// node serves handler's answers: a result, or an *RPCError.
func node(t *testing.T, handler func(request) any) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil {
			t.Error(err)
		}
		req.Path = r.URL.Path
		out := map[string]any{"jsonrpc": "2.0", "id": 1}
		switch v := handler(req).(type) {
		case *RPCError:
			out["error"] = v
		default:
			out["result"] = v
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(server.Close)
	c, err := New([]string{server.URL}, "test-chain", Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewRequiresNodesAndChain(t *testing.T) {
	for _, tc := range []struct {
		nodes []string
		chain string
	}{{nil, "x"}, {[]string{"https://a.example"}, ""}, {[]string{"http://a.example"}, "x"}} {
		if _, err := New(tc.nodes, tc.chain, Options{}); err == nil {
			t.Errorf("New(%v, %q) accepted", tc.nodes, tc.chain)
		}
	}
}

func TestActionID(t *testing.T) {
	for want, got := range map[string]string{
		"ab":     ActionID("ab", 0, 1, 0, 1),
		"ab-0":   ActionID("ab", 0, 1, 0, 2),
		"ab-1":   ActionID("ab", 1, 2, 0, 1),
		"ab-1-2": ActionID("ab", 1, 2, 2, 3),
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestOutcome(t *testing.T) {
	const logsBoth = `{"events":[{"contract":"nft","event":"issue","data":{"id":"1"}}],"errors":["no fee"]}`
	for _, tc := range []struct {
		name  string
		tx    any
		refAt uint64
		want  Outcome
	}{
		{"no-op", map[string]any{"logs": "{}"}, 100, Succeeded},
		{"partial", map[string]any{"logs": logsBoth}, 100, Failed},
		{"not yet", nil, 100, Pending},
		{"dropped", nil, 101, Missing},
	} {
		c := node(t, func(r request) any {
			if r.Method == "getStatus" {
				return map[string]any{"lastBlockRefHiveBlockNumber": tc.refAt, "lastParsedHiveBlockNumber": 999}
			}
			return tc.tx
		})
		got, logs, err := c.Outcome(ctx, "ab", 100)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v", tc.name, got, err, tc.want)
		}
		if tc.name == "partial" && (len(logs.Events) != 1 || len(logs.Errors) != 1) {
			t.Errorf("partial: logs %+v", logs)
		}
	}
}

func TestTransactionBatchIsAnArray(t *testing.T) {
	c := node(t, func(request) any {
		return []any{map[string]any{"transactionId": "ab-0"}, map[string]any{"transactionId": "ab-1"}}
	})
	got, err := c.Transaction(ctx, "ab")
	if err != nil || len(got) != 2 || got[1].TransactionID != "ab-1" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, _, err := c.Outcome(ctx, "ab", 1); err == nil {
		t.Error("Outcome accepted a batch id")
	}
}

func TestBlockRangeFallsBackWhenDisabled(t *testing.T) {
	c := node(t, func(r request) any {
		if r.Method == "getBlockRangeInfo" {
			return &RPCError{400, "method blockchain.getBlockRangeInfo is disabled"}
		}
		n := r.Params["blockNumber"].(float64)
		if n > 6 {
			return nil
		}
		return map[string]any{"blockNumber": n}
	})
	got, err := c.BlockRange(ctx, 5, 10)
	if err != nil || len(got) != 2 || got[1].BlockNumber != 6 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestFindAllPagesByID(t *testing.T) {
	calls := 0
	c := node(t, func(r request) any {
		if r.Path != "/contracts" {
			t.Errorf("path %s", r.Path)
		}
		calls++
		size := MaxLimit
		if calls == 2 {
			if q := fmt.Sprint(r.Params["query"]); q != "map[_id:map[$gt:1000] symbol:BEE]" {
				t.Errorf("second page query %s", q)
			}
			size = 3
		}
		rows := make([]map[string]int, size)
		for i := range rows {
			rows[i] = map[string]int{"_id": (calls-1)*MaxLimit + i + 1}
		}
		return rows
	})
	q := Query{"symbol": "BEE"}
	rows, err := c.FindAll(ctx, Table{"tokens", "balances"}, q)
	if err != nil || len(rows) != MaxLimit+3 {
		t.Fatalf("got %d rows, %v", len(rows), err)
	}
	if len(q) != 1 {
		t.Errorf("caller's query was changed: %v", q)
	}
}

func TestMissingTable(t *testing.T) {
	c := node(t, func(request) any { return nil })
	if _, err := c.Find(ctx, Table{"tokens", "nothere"}, nil, FindOptions{}); !errors.Is(err, ErrNoTable) {
		t.Errorf("got %v", err)
	}
}

func TestFailover(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer down.Close()
	up := node(t, func(request) any { return map[string]any{"chainId": "test-chain"} })
	c, err := New([]string{down.URL, up.nodes[0]}, "test-chain", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CheckChain(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestLive reads from a real node when L2_RPC and L2_CHAIN_ID are set.
func TestLive(t *testing.T) {
	url, chain := os.Getenv("L2_RPC"), os.Getenv("L2_CHAIN_ID")
	if url == "" || chain == "" {
		t.Skip("set L2_RPC and L2_CHAIN_ID")
	}
	c, err := New(strings.Split(url, ","), chain, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CheckChain(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := c.BlockRange(ctx, status.LastBlockNumber-19, 20)
	if err != nil || len(blocks) != 20 {
		t.Fatalf("%d blocks, %v", len(blocks), err)
	}
	checked := 0
	for _, b := range blocks {
		if b.RefHiveBlockID == "" {
			t.Errorf("block %d has no Hive block id", b.BlockNumber)
		}
		for _, tx := range b.Transactions {
			if _, err := tx.Logs(); err != nil {
				t.Error(err)
			}
			if checked < 3 {
				checked++
				outcome, _, err := c.Outcome(ctx, tx.TransactionID, tx.RefHiveBlockNumber)
				if err != nil || (outcome != Succeeded && outcome != Failed) {
					t.Errorf("%s: %v, %v", tx.TransactionID, outcome, err)
				}
			}
		}
	}
	var bee struct{ Symbol, Supply string }
	found, err := c.FindOne(ctx, Table{"tokens", "tokens"}, Query{"symbol": "BEE"}, &bee)
	if err != nil || !found || bee.Supply == "" {
		t.Fatalf("BEE: %v %+v %v", found, bee, err)
	}
	rows, err := c.FindAll(ctx, Table{"tokens", "balances"}, Query{"symbol": "BEE"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("head %d, %d BEE balance rows, %d outcomes checked", status.LastBlockNumber, len(rows), checked)
}
