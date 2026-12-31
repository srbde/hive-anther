package l2

import (
	"fmt"
	"strings"
	"testing"
)

type fakeHive struct{}

func (fakeHive) GetDynamicGlobalProperties() (map[string]any, error) {
	return map[string]any{"head_block_number": float64(1000), "time": "2026-01-01T00:00:00"}, nil
}

func (fakeHive) Call(string, string, any) (any, error) {
	return map[string]any{"block": map[string]any{"previous": strings.Repeat("ab", 20)}}, nil
}

// The private key 1, which is public knowledge and holds nothing.
const testWIF = "5HpHagT65TZzG1PH3CSu63k8DbpvD8s5ip4nEB3kEsreAnchuDf"

func mint(t *testing.T, n int) []Action {
	t.Helper()
	cards := make([]NFTInstance, n)
	for i := range cards {
		cards[i] = NFTInstance{
			Symbol: "BEECITY", To: "abcdefghijklmnop", FeeSymbol: "BEE",
			Properties: map[string]any{"name": strings.Repeat("n", 40), "edition": 1},
		}
	}
	actions, err := MintNFTs(cards, map[string]any{"order": strings.Repeat("f", 40) + "-0-0"})
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

func TestFiftyCardsFitOneOperation(t *testing.T) {
	actions := mint(t, 50)
	ops, err := packer(t).Pack("abcdefghijklmnop", actions...)
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 5 || len(ops) != 1 {
		t.Fatalf("%d actions in %d operations", len(actions), len(ops))
	}
	t.Logf("%d bytes", len(ops[0].CustomJSON.JSON))
}

func TestTransferNFTsChunks(t *testing.T) {
	ids := make([]uint64, 120)
	if got := len(TransferNFTs("alice", "CARD", ids)); got != 3 {
		t.Errorf("%d actions", got)
	}
}

func TestSign(t *testing.T) {
	c := packer(t)
	var ops []Operation
	for i := range 2 {
		packed, err := c.Pack("game", IssueTokens(fmt.Sprintf("p%d", i), "ABC", "1"), IssueTokens("q", "ABC", "1"))
		if err != nil {
			t.Fatal(err)
		}
		ops = append(ops, packed...)
	}
	signed, err := Sign(fakeHive{}, "", testWIF, ops)
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.Transaction.Signatures) != 1 || len(signed.HiveTxID) != 40 || len(signed.ActionIDs) != 4 ||
		signed.ActionIDs[3] != signed.HiveTxID+"-1-1" {
		t.Errorf("got %+v", signed)
	}
	if _, err := Sign(fakeHive{}, "", testWIF, make([]Operation, MaxOpsPerBlock+1)); err == nil {
		t.Error("accepted six operations")
	}
}
