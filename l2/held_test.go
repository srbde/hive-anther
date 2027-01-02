package l2

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	cryptoutil "github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/transaction"
)

// liveHive answers what Prepare asks, with a head block of now.
type liveHive struct{}

const liveBlock = 100_000_000

func (liveHive) GetDynamicGlobalProperties() (map[string]any, error) {
	return map[string]any{
		"last_irreversible_block_num": float64(liveBlock),
		"time":                        time.Now().UTC().Format("2006-01-02T15:04:05"),
	}, nil
}

func (liveHive) Call(string, string, any) (any, error) {
	id := make([]byte, 20)
	binary.BigEndian.PutUint32(id, liveBlock)
	id[4] = 1
	return map[string]any{"block": map[string]any{"block_id": hex.EncodeToString(id)}}, nil
}

func TestHeldTwoAccounts(t *testing.T) {
	aliceWIF, _, alice := newKey(t)
	bobWIF, _, bob := newKey(t)
	ops := append(packed(t, "alice", 1), packed(t, "bob", 1)...)

	tx, err := Prepare(liveHive{}, 6*time.Hour, ops)
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.Signatures) != 0 {
		t.Fatal("Prepare signed")
	}
	if err := tx.AddSignature(aliceWIF, cryptoutil.HiveChainID); err != nil {
		t.Fatal(err)
	}
	saved, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}

	var received transaction.Transaction
	if err := json.Unmarshal(saved, &received); err != nil {
		t.Fatal(err)
	}
	loaded, err := Operations(&received, "test-chain")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 || loaded[1].Actions != 1 || loaded[1].CustomJSON.JSON != ops[1].CustomJSON.JSON {
		t.Fatalf("loaded %+v", loaded)
	}
	if err := received.AddSignature(bobWIF, cryptoutil.HiveChainID); err != nil {
		t.Fatal(err)
	}
	signers, err := received.Signers(cryptoutil.HiveChainID)
	if err != nil || !slices.Equal(signers, []string{alice, bob}) {
		t.Errorf("signers %v, %v", signers, err)
	}
	before, err := tx.ID()
	if err != nil {
		t.Fatal(err)
	}
	after, err := received.ID()
	if err != nil || after != before {
		t.Errorf("id changed from %s to %s, %v", before, after, err)
	}
}

func TestPrepareChecksOperations(t *testing.T) {
	for name, ops := range map[string][]Operation{
		"none":     nil,
		"nil":      {{}},
		"six":      packed(t, "alice", MaxOpsPerBlock+1),
		"unsorted": {{CustomJSON: &transaction.CustomJSON{RequiredAuths: []string{"b", "a"}}}},
	} {
		if _, err := Prepare(liveHive{}, time.Hour, ops); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Prepare(liveHive{}, 25*time.Hour, packed(t, "alice", 1)); err == nil {
		t.Error("accepted 25 hours")
	}
	if _, err := Prepare(nil, time.Hour, packed(t, "alice", 1)); err == nil {
		t.Error("accepted no API")
	}
}

func TestOperationsInspection(t *testing.T) {
	const action = `{"contractName":"tokens","contractAction":"transfer","contractPayload":{"to":"bob"}}`
	loaded := func(ops ...transaction.Operation) *transaction.Transaction {
		return &transaction.Transaction{Operations: ops}
	}
	custom := func(id, body string) *transaction.CustomJSON {
		return &transaction.CustomJSON{ID: id, JSON: body, RequiredAuths: []string{"alice"}}
	}

	ops, err := Operations(loaded(custom("ssc-c", "["+action+","+action+"]"), custom("ssc-c", action)), "c")
	if err != nil || ops[0].Actions != 2 || ops[1].Actions != 1 {
		t.Fatalf("%+v, %v", ops, err)
	}

	for name, op := range map[string]transaction.Operation{
		"transfer":       &transaction.Transfer{From: "alice", To: "bob", Amount: "1.000 HIVE"},
		"other chain":    custom("ssc-d", action),
		"other id":       custom("follow", action),
		"not JSON":       custom("ssc-c", "{"),
		"two values":     custom("ssc-c", action+action),
		"no actions":     custom("ssc-c", "[]"),
		"not an object":  custom("ssc-c", "["+action+",1]"),
		"extra field":    custom("ssc-c", strings.Replace(action, `{"contractName"`, `{"x":1,"contractName"`, 1)),
		"other case":     custom("ssc-c", strings.Replace(action, "contractName", "ContractName", 1)),
		"repeated key":   custom("ssc-c", strings.Replace(action, `"to":"bob"`, `"to":"bob","to":"eve"`, 1)),
		"list payload":   custom("ssc-c", strings.Replace(action, `{"to":"bob"}`, `[]`, 1)),
		"empty contract": custom("ssc-c", strings.Replace(action, `"tokens"`, `""`, 1)),
		"too long":       custom("ssc-c", strings.Repeat(" ", MaxJSONBytes)+action),
	} {
		if _, err := Operations(loaded(op), "c"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Operations(loaded(), "c"); err == nil {
		t.Error("no operations accepted")
	}
}
