package transaction

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	cryptoutil "github.com/srbde/hive-anther/crypto"
)

// The private key 2, which like key 1 is public knowledge and holds nothing.
func secondTestWIF(t *testing.T) string {
	t.Helper()
	key, err := cryptoutil.DecodeWIF(publicTestWIF)
	if err != nil {
		t.Fatal(err)
	}
	key[31] = 2
	return encodeWIF(key)
}

// chainNode is a stub whose head is now and whose last irreversible block is lib.
func chainNode(lib uint32) *stubNode {
	id := make([]byte, 20)
	binary.BigEndian.PutUint32(id, lib)
	copy(id[4:], []byte{0x44, 0x33, 0x22, 0x11})
	return &stubNode{
		props: map[string]any{
			"head_block_number":           float64(lib + 15),
			"last_irreversible_block_num": float64(lib),
			"time":                        time.Now().UTC().Format(timeFormat),
		},
		block: map[string]any{"block": map[string]any{"block_id": hex.EncodeToString(id)}},
	}
}

func TestTwoPartySigning(t *testing.T) {
	// A multiple of 65536, so that ref_block_num is zero.
	const lib = 65536 * 1500
	node := chainNode(lib)
	first := heldTx(node)
	if err := first.Prepare(time.Hour); err != nil {
		t.Fatal(err)
	}
	if first.RefBlockNum != 0 || first.RefBlockPrefix != 0x11223344 {
		t.Fatalf("reference block %d %x", first.RefBlockNum, first.RefBlockPrefix)
	}
	calls := node.calls
	if err := first.AddSignature(publicTestWIF, cryptoutil.HiveChainID); err != nil {
		t.Fatal(err)
	}
	saved, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}

	var second Transaction
	if err := json.Unmarshal(saved, &second); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustBytes(t, first), mustBytes(t, &second)) {
		t.Fatal("bytes changed in transit")
	}
	if err := second.AddSignature(secondTestWIF(t), cryptoutil.HiveChainID); err != nil {
		t.Fatal(err)
	}
	if node.calls != calls {
		t.Error("signing called the node")
	}

	var want []string
	for _, wif := range []string{publicTestWIF, secondTestWIF(t)} {
		public, err := cryptoutil.WIFToPublicKey(wif)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, public)
	}
	signers, err := second.Signers(cryptoutil.HiveChainID)
	if err != nil || !slices.Equal(signers, want) {
		t.Errorf("signers %v, %v; want %v", signers, err, want)
	}
	if err := second.AddSignature(publicTestWIF, cryptoutil.HiveChainID); err == nil {
		t.Error("the same key signed twice")
	}
	if err := second.Prepare(time.Hour); err == nil {
		t.Error("prepared a signed transaction")
	}
	// Sign also leaves a prepared transaction alone, zero ref_block_num and all.
	if err := second.Sign(secondTestWIF(t)); err != nil || node.calls != calls || second.RefBlockPrefix != 0x11223344 {
		t.Errorf("Sign rebuilt the transaction: %v", err)
	}
}

func TestPrepareLimits(t *testing.T) {
	for _, expireIn := range []time.Duration{-time.Hour, 0, time.Millisecond, MaxExpireIn + time.Second, 24 * time.Hour} {
		node := chainNode(100)
		if err := heldTx(node).Prepare(expireIn); err == nil || node.calls != 0 {
			t.Errorf("%s: %v", expireIn, err)
		}
	}
	for _, expireIn := range []time.Duration{time.Second, MaxExpireIn} {
		node := chainNode(100)
		tx := heldTx(node)
		if err := tx.Prepare(expireIn); err != nil {
			t.Fatal(err)
		}
		head, _ := time.Parse(timeFormat, node.props["time"].(string))
		if !tx.Expiration.Equal(head.Add(expireIn)) {
			t.Errorf("%s: expiration %v, head %v", expireIn, tx.Expiration, head)
		}
	}
}

func TestPrepareBadResponses(t *testing.T) {
	for name, spoil := range map[string]func(*stubNode){
		"no properties":   func(n *stubNode) { n.props = nil },
		"no time":         func(n *stubNode) { delete(n.props, "time") },
		"null block":      func(n *stubNode) { n.block = nil },
		"no block id":     func(n *stubNode) { n.block = map[string]any{"block": map[string]any{}} },
		"another block":   func(n *stubNode) { n.block = chainNode(101).block },
		"no irreversible": func(n *stubNode) { delete(n.props, "last_irreversible_block_num") },
	} {
		node := chainNode(100)
		spoil(node)
		tx := heldTx(node)
		if err := tx.Prepare(time.Hour); err == nil || tx.RefBlockPrefix != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAddSignatureRefuses(t *testing.T) {
	prepared := func(expiration time.Time) *Transaction {
		tx := heldTx(nil)
		tx.RefBlockPrefix, tx.Expiration = 1, expiration
		return tx
	}
	noOps := prepared(time.Now().Add(time.Hour))
	noOps.Operations = nil
	for name, tx := range map[string]*Transaction{
		"unprepared":    heldTx(goodNode()),
		"no operations": noOps,
		"expired":       prepared(time.Now().Add(-time.Second)),
		"too far ahead": prepared(time.Now().Add(25 * time.Hour)),
	} {
		if err := tx.AddSignature(publicTestWIF, cryptoutil.HiveChainID); err == nil || len(tx.Signatures) != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	good := prepared(time.Now().Add(24 * time.Hour))
	for _, chainID := range []string{"", "beef", strings.Repeat("zz", 32)} {
		if err := good.AddSignature(publicTestWIF, chainID); err == nil {
			t.Errorf("chain id %q accepted", chainID)
		}
	}
	if err := good.AddSignature(publicTestWIF, cryptoutil.HiveChainID); err != nil {
		t.Error(err)
	}
}

func encodeWIF(key []byte) string {
	payload := append([]byte{0x80}, key...)
	first := sha256.Sum256(payload)
	second := sha256.Sum256(first[:])
	return cryptoutil.Base58Encode(append(payload, second[:4]...))
}
