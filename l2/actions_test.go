package l2

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func packer(t *testing.T) *Client {
	t.Helper()
	c, err := New([]string{"https://node.example"}, "test-chain", Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPackOneActionIsAnObject(t *testing.T) {
	ops, err := packer(t).Pack("game", TransferTokens("null", "ABC", "1.5", "burn:<x>&"))
	if err != nil || len(ops) != 1 {
		t.Fatal(ops, err)
	}
	cj := ops[0].CustomJSON
	const want = `{"contractName":"tokens","contractAction":"transfer","contractPayload":{"memo":"burn:<x>&","quantity":"1.5","symbol":"ABC","to":"null"}}`
	if cj.ID != "ssc-test-chain" || cj.JSON != want || cj.RequiredAuths[0] != "game" || cj.RequiredPostingAuths != nil {
		t.Errorf("got %+v", cj)
	}
}

func TestBurnTokens(t *testing.T) {
	a, err := BurnTokens("ABC", "1.0", "spent")
	if err != nil {
		t.Fatal(err)
	}
	ops, err := packer(t).Pack("game", a)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"contractName":"tokens","contractAction":"transfer","contractPayload":{"memo":"spent","quantity":"1.0","symbol":"ABC","to":"null"}}`
	if got := ops[0].CustomJSON.JSON; got != want {
		t.Errorf("got %s", got)
	}
	for _, q := range []string{"", "0", "0x1", "1e0", "-1"} {
		if _, err := BurnTokens("ABC", q, ""); err == nil {
			t.Errorf("%q accepted", q)
		}
	}
}

func TestNFTsAreNotIssuedToNull(t *testing.T) {
	for _, to := range []string{"null", "NULL", " Null ", "\ufeffnull", "null\ufeff"} {
		instances := make([]NFTInstance, MaxIssue+1)
		for i := range instances {
			instances[i] = NFTInstance{Symbol: "CARD", To: "alice", FeeSymbol: "BEE"}
		}
		instances[MaxIssue].To = to
		if _, err := IssueNFTs(instances[MaxIssue:], nil); err == nil {
			t.Errorf("IssueNFTs to %q", to)
		}
		// Nothing is built, even when an earlier chunk was fine.
		if actions, err := MintNFTs(instances, nil); err == nil || actions != nil {
			t.Errorf("MintNFTs to %q: %v", to, actions)
		}
	}
}

func TestLockTokenQuantitiesAreChecked(t *testing.T) {
	card := func(q string) []NFTInstance {
		return []NFTInstance{{Symbol: "CARD", To: "alice", FeeSymbol: "BEE", LockTokens: map[string]string{"ABC": q}}}
	}
	if _, err := IssueNFTs(card("1.0"), nil); err != nil {
		t.Error(err)
	}
	for _, q := range []string{"", "0", "0x10", "1e1", " 1"} {
		if _, err := MintNFTs(card(q), nil); err == nil {
			t.Errorf("%q accepted", q)
		}
	}
}

func TestPackSplitsAtTheByteLimit(t *testing.T) {
	actions := make([]Action, 300)
	for i := range actions {
		actions[i] = IssueTokens(fmt.Sprintf("player%d", i), "PROPOLIS", "1234.56789012")
	}
	ops, err := packer(t).Pack("game", actions...)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, op := range ops {
		var got []Action
		if err := json.Unmarshal([]byte(op.CustomJSON.JSON), &got); err != nil {
			t.Fatal(err)
		}
		size := len(op.CustomJSON.JSON)
		// Every operation but the last is full: one more action would not have fit.
		if size > MaxJSONBytes || (i < len(ops)-1 && size < MaxJSONBytes-150) {
			t.Errorf("op %d is %d bytes", i, size)
		}
		if len(got) != op.Actions {
			t.Errorf("op %d says %d actions, has %d", i, op.Actions, len(got))
		}
		total += op.Actions
	}
	ids := ActionIDs("ab", ops)
	if total != 300 || len(ids) != 300 || ids[0] != "ab-0-0" {
		t.Errorf("%d actions, %d ids, first %s", total, len(ids), ids[0])
	}
}

func TestPackExactFit(t *testing.T) {
	c := packer(t)
	base, err := c.Pack("game", TransferTokens("a", "ABC", "1", "x"))
	if err != nil {
		t.Fatal(err)
	}
	one := len(base[0].CustomJSON.JSON) - 1 // without the memo
	// Two actions filling the limit exactly: two bodies, two brackets, one comma.
	memo := func(n int) Action { return TransferTokens("a", "ABC", "1", strings.Repeat("x", n)) }
	first := 4000
	second := MaxJSONBytes - 3 - 2*one - first
	for extra, want := range []int{1, 2} {
		ops, err := c.Pack("game", memo(first), memo(second+extra))
		if err != nil || len(ops) != want {
			t.Errorf("extra %d: %d ops, %v", extra, len(ops), err)
		}
	}
}

func TestPackRejects(t *testing.T) {
	c := packer(t)
	for name, a := range map[string]Action{
		"too big":        TransferTokens("a", "ABC", "1", strings.Repeat("x", MaxJSONBytes)),
		"no payload":     {"tokens", "transfer", nil},
		"not an object":  {"tokens", "transfer", []int{1}},
		"no action name": {"tokens", "", map[string]any{}},
	} {
		if _, err := c.Pack("game", a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestMoved(t *testing.T) {
	var logs Logs
	// A resource fee ahead of the real movement, and a padded issue.
	raw := `{"events":[
		{"contract":"tokens","event":"transfer","data":{"from":"game","to":"fees","symbol":"BEE","quantity":"0.001"}},
		{"contract":"tokens","event":"transferFromContract","data":{"from":"tokens","to":"alice","symbol":"PROPOLIS","quantity":"5.00000000"}}]}`
	if err := json.Unmarshal([]byte(raw), &logs); err != nil {
		t.Fatal(err)
	}
	if !logs.Moved("tokens", "alice", "PROPOLIS", "5") {
		t.Error("padded issue not matched")
	}
	if logs.Moved("game", "alice", "BEE", "0.001") || logs.Moved("tokens", "alice", "PROPOLIS", "5.00000001") {
		t.Error("matched the wrong movement")
	}
}

func TestIssue(t *testing.T) {
	if _, err := IssueNFTs(make([]NFTInstance, MaxIssue+1), nil); err == nil {
		t.Error("accepted 11 instances")
	}
	a, err := IssueNFTs([]NFTInstance{{Symbol: "CARD", To: "alice", FeeSymbol: "BEE"}}, map[string]any{"order": "ab", "instances": "no"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := encode(a.ContractPayload); string(got) != `{"instances":[{"symbol":"CARD","to":"alice","feeSymbol":"BEE"}],"order":"ab"}` {
		t.Errorf("payload %s", got)
	}
	logs := Logs{Events: []Event{{"nft", "issue", json.RawMessage(`{"id":7,"symbol":"CARD","to":"alice","properties":{"name":"n"}}`)}}}
	issued, err := logs.IssuedNFTs()
	if err != nil || len(issued) != 1 || issued[0].ID != 7 {
		t.Errorf("got %+v, %v", issued, err)
	}
}

func TestLockTokens(t *testing.T) {
	a, err := IssueNFTs([]NFTInstance{{Symbol: "BEE", To: "alice", FeeSymbol: "BEE", LockTokens: map[string]string{"PROPOLIS": "10"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"instances":[{"symbol":"BEE","to":"alice","feeSymbol":"BEE","lockTokens":{"PROPOLIS":"10"}}]}`
	if got, _ := encode(a.ContractPayload); string(got) != want {
		t.Errorf("payload %s", got)
	}
	logs := Logs{Events: []Event{{"nft", "issue", json.RawMessage(`{"id":7,"lockedTokens":{"PROPOLIS":"10.00000000"}}`)}}}
	issued, err := logs.IssuedNFTs()
	if err != nil || len(issued) != 1 || issued[0].LockedTokens["PROPOLIS"] != "10.00000000" {
		t.Errorf("got %+v, %v", issued, err)
	}
}

func TestBurnNFTs(t *testing.T) {
	if got := len(BurnNFTs("CARD", make([]uint64, 101))); got != 3 {
		t.Errorf("%d actions", got)
	}
	a := BurnNFTs("CARD", []uint64{7, 8})[0]
	got, _ := encode(a.ContractPayload)
	if a.ContractName != "nft" || a.ContractAction != "burn" || string(got) != `{"nfts":[{"ids":["7","8"],"symbol":"CARD"}]}` {
		t.Errorf("%s.%s %s", a.ContractName, a.ContractAction, got)
	}
}

func TestSetNFTProperties(t *testing.T) {
	if got := len(SetNFTProperties("CARD", make([]NFTEdit, 51))); got != 2 {
		t.Errorf("%d actions", got)
	}
	a := SetNFTProperties("CARD", []NFTEdit{{ID: 7, Properties: map[string]any{"type": "doctor"}}})[0]
	got, _ := encode(a.ContractPayload)
	if a.ContractName != "nft" || a.ContractAction != "setProperties" ||
		string(got) != `{"nfts":[{"id":"7","properties":{"type":"doctor"}}],"symbol":"CARD"}` {
		t.Errorf("%s.%s %s", a.ContractName, a.ContractAction, got)
	}
}
