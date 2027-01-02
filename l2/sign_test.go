package l2

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	cryptoutil "github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/transaction"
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

// newKey makes a throwaway key and returns its WIF, compressed or not, and public key.
func newKey(t *testing.T) (wif, compressedWIF, public string) {
	t.Helper()
	private := make([]byte, 32)
	if _, err := rand.Read(private); err != nil {
		t.Fatal(err)
	}
	encode := func(payload []byte) string {
		first := sha256.Sum256(payload)
		second := sha256.Sum256(first[:])
		return cryptoutil.Base58Encode(append(payload, second[:4]...))
	}
	wif = encode(append([]byte{0x80}, private...))
	compressedWIF = encode(append(append([]byte{0x80}, private...), 1))
	public, err := cryptoutil.PublicKeyFromBytes(private)
	if err != nil {
		t.Fatal(err)
	}
	return wif, compressedWIF, public
}

// signers lists the public keys that the transaction's signatures recover to.
func signers(t *testing.T, signed *Signed) []string {
	t.Helper()
	digest, err := signed.Transaction.Digest(cryptoutil.HiveChainID)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, sig := range signed.Transaction.Signatures {
		key, err := cryptoutil.RecoverKeyFromSignature(sig, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	return keys
}

// packed is n operations for one account, each holding one action.
func packed(t *testing.T, account string, n int) []Operation {
	t.Helper()
	var ops []Operation
	for range n {
		one, err := packer(t).Pack(account, IssueTokens("p", "ABC", "1"))
		if err != nil {
			t.Fatal(err)
		}
		ops = append(ops, one...)
	}
	return ops
}

func TestSignManyTwoAccounts(t *testing.T) {
	accountantWIF, _, accountant := newKey(t)
	minterWIF, _, minter := newKey(t)
	issue, err := packer(t).Pack("accountant", IssueTokens("minter", "ABC", "2"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := packer(t).Pack("minter", mint(t, 20)...)
	if err != nil {
		t.Fatal(err)
	}
	ops := append(issue, lock...)
	signed, err := SignMany(fakeHive{}, "", []string{accountantWIF, minterWIF}, ops)
	if err != nil {
		t.Fatal(err)
	}
	if got := signers(t, signed); !slices.Equal(got, []string{accountant, minter}) {
		t.Errorf("signed by %v", got)
	}
	id := signed.HiveTxID
	// One action in the first operation, two in the second.
	want := []string{id + "-0", id + "-1-0", id + "-1-1"}
	if !slices.Equal(signed.ActionIDs, want) {
		t.Errorf("action ids %v, want %v", signed.ActionIDs, want)
	}
	for i, op := range signed.Transaction.Operations {
		if op != ops[i].CustomJSON {
			t.Errorf("operation %d out of order", i)
		}
	}
}

func TestSignManySharedKey(t *testing.T) {
	wif, compressed, public := newKey(t)
	ops := append(packed(t, "accountant", 1), packed(t, "minter", 1)...)
	for _, wifs := range [][]string{{wif}, {wif, wif}, {wif, compressed}} {
		signed, err := SignMany(fakeHive{}, "", wifs, ops)
		if err != nil {
			t.Fatal(err)
		}
		if got := signers(t, signed); !slices.Equal(got, []string{public}) {
			t.Errorf("%d keys given: signed by %v", len(wifs), got)
		}
	}
}

func TestSignManyLimitPerAccount(t *testing.T) {
	wif, _, _ := newKey(t)
	both := append(packed(t, "accountant", MaxOpsPerBlock), packed(t, "minter", MaxOpsPerBlock)...)
	signed, err := SignMany(fakeHive{}, "", []string{wif}, both)
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.ActionIDs) != 10 || signed.ActionIDs[9] != signed.HiveTxID+"-9" {
		t.Errorf("action ids %v", signed.ActionIDs)
	}
	if _, err := SignMany(fakeHive{}, "", []string{wif}, append(both, packed(t, "minter", 1)...)); err == nil {
		t.Error("accepted six operations from one account")
	}

	// An operation naming two accounts counts against both, and an account counts
	// once for an operation that names it under both authorities.
	shared := Operation{Actions: 1, CustomJSON: &transaction.CustomJSON{
		ID: "x", JSON: "{}", RequiredAuths: []string{"accountant", "minter"}, RequiredPostingAuths: []string{"minter"},
	}}
	ops := append([]Operation{shared}, packed(t, "minter", MaxOpsPerBlock-1)...)
	if _, err := SignMany(fakeHive{}, "", []string{wif}, ops); err != nil {
		t.Error(err)
	}
	if _, err := SignMany(fakeHive{}, "", []string{wif}, append(ops, packed(t, "minter", 1)...)); err == nil {
		t.Error("did not count the shared operation for minter")
	}
	ops = append([]Operation{shared}, packed(t, "accountant", MaxOpsPerBlock)...)
	if _, err := SignMany(fakeHive{}, "", []string{wif}, ops); err == nil {
		t.Error("did not count the shared operation for accountant")
	}
}

func TestSignManyPostingAndActive(t *testing.T) {
	activeWIF, _, active := newKey(t)
	postingWIF, _, posting := newKey(t)
	post := Operation{Actions: 1, CustomJSON: &transaction.CustomJSON{
		ID: "x", JSON: "{}", RequiredPostingAuths: []string{"minter"},
	}}
	signed, err := SignMany(fakeHive{}, "", []string{activeWIF, postingWIF}, append(packed(t, "accountant", 1), post))
	if err != nil {
		t.Fatal(err)
	}
	if got := signers(t, signed); !slices.Equal(got, []string{active, posting}) {
		t.Errorf("signed by %v", got)
	}
}

func TestSignManyRejects(t *testing.T) {
	wif, _, _ := newKey(t)
	named := func(accounts ...string) []Operation {
		return []Operation{{Actions: 1, CustomJSON: &transaction.CustomJSON{ID: "x", JSON: "{}", RequiredAuths: accounts}}}
	}
	big := named("a")
	big[0].CustomJSON.JSON = strings.Repeat("x", MaxJSONBytes)
	var tooBig []Operation
	for _, account := range []string{"a", "b"} {
		for range MaxOpsPerBlock {
			op := *big[0].CustomJSON
			op.RequiredAuths = []string{account}
			tooBig = append(tooBig, Operation{CustomJSON: &op, Actions: 1})
		}
	}
	for name, c := range map[string]struct {
		wifs []string
		ops  []Operation
	}{
		"no operations":   {[]string{wif}, nil},
		"nil CustomJSON":  {[]string{wif}, []Operation{{}}},
		"no account":      {[]string{wif}, named()},
		"unsorted auths":  {[]string{wif}, named("b", "a")},
		"repeated auth":   {[]string{wif}, named("a", "a")},
		"no keys":         {nil, named("a")},
		"bad key":         {[]string{wif, "nonsense"}, named("a")},
		"over block size": {[]string{wif}, tooBig},
	} {
		if _, err := SignMany(fakeHive{}, "", c.wifs, c.ops); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
