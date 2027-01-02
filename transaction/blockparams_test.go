package transaction

import (
	"strings"
	"testing"
	"time"
)

// The private key 1, which is public knowledge and holds nothing.
const publicTestWIF = "5HpHagT65TZzG1PH3CSu63k8DbpvD8s5ip4nEB3kEsreAnchuDf"

// stubNode answers the two calls that setBlockParams makes and counts them.
type stubNode struct {
	props map[string]any
	block any
	calls int
}

func (s *stubNode) GetDynamicGlobalProperties() (map[string]any, error) {
	s.calls++
	return s.props, nil
}

func (s *stubNode) Call(string, string, any) (any, error) {
	s.calls++
	return s.block, nil
}

func goodNode() *stubNode {
	return &stubNode{
		props: map[string]any{"head_block_number": float64(1000), "time": "2026-01-01T00:00:00"},
		block: map[string]any{"block": map[string]any{"previous": strings.Repeat("ab", 20)}},
	}
}

// Block numbers that are multiples of 65536 give a ref_block_num of zero.
func TestSignKeepsZeroRefBlockNum(t *testing.T) {
	node := goodNode()
	tx := NewTransaction(node)
	tx.AppendOp(&Transfer{From: "alice", To: "bob", Amount: "0.001 HIVE"})
	expiration := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	tx.RefBlockNum, tx.RefBlockPrefix, tx.Expiration = 0, 0x11223344, expiration
	for range 2 {
		if err := tx.Sign(publicTestWIF); err != nil {
			t.Fatal(err)
		}
	}
	if node.calls != 0 || tx.RefBlockPrefix != 0x11223344 || !tx.Expiration.Equal(expiration) {
		t.Errorf("rebuilt: calls=%d prefix=%x expiration=%v", node.calls, tx.RefBlockPrefix, tx.Expiration)
	}
}

func TestSignKeepsPresetExpiration(t *testing.T) {
	tx := NewTransaction(goodNode())
	tx.AppendOp(&Transfer{From: "alice", To: "bob", Amount: "0.001 HIVE"})
	expiration := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	tx.Expiration = expiration
	if err := tx.Sign(publicTestWIF); err != nil {
		t.Fatal(err)
	}
	if tx.RefBlockPrefix == 0 || !tx.Expiration.Equal(expiration) {
		t.Errorf("prefix=%x expiration=%v", tx.RefBlockPrefix, tx.Expiration)
	}
}
