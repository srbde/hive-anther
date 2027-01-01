package transaction

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func heldTx(node RPCClient) *Transaction {
	tx := NewTransaction(node)
	tx.AppendOp(&CustomJSON{ID: "ssc-test", JSON: `{"a":"<&>` + "\u2028" + `😀"}`, RequiredAuths: []string{"alice", "bob"}})
	tx.AppendOp(&Transfer{From: "alice", To: "bob", Amount: "1.000 HIVE", Memo: "hi \"there\"\\\n"})
	return tx
}

func mustBytes(t *testing.T, tx *Transaction) []byte {
	t.Helper()
	data, err := tx.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const goldenSignature = "1f0000000000000000000000000000000000000000000000000000000000000000" +
	"0000000000000000000000000000000000000000000000000000000000000000"

// Saved transactions must read and write back byte for byte.
func TestGoldenJSON(t *testing.T) {
	for _, golden := range []string{
		`{"ref_block_num":0,"ref_block_prefix":287454020,"expiration":"2026-03-04T05:06:07",` +
			`"operations":[["custom_json",{"required_auths":["alice","bob"],"required_posting_auths":[],"id":"ssc-test","json":"{\"memo\":\"é 😀\"}"}]],` +
			`"extensions":[],"signatures":[]}`,
		`{"ref_block_num":65535,"ref_block_prefix":4294967295,"expiration":"2026-03-04T05:06:07",` +
			`"operations":[["transfer",{"from":"alice","to":"bob","amount":"0.001 HBD","memo":""}],` +
			`["custom_json",{"required_auths":[],"required_posting_auths":["alice"],"id":"x","json":"[]"}]],` +
			`"extensions":[],"signatures":["` + goldenSignature + `"]}`,
	} {
		var tx Transaction
		if err := json.Unmarshal([]byte(golden), &tx); err != nil {
			t.Fatal(err)
		}
		saved, err := json.Marshal(&tx)
		if err != nil || string(saved) != golden {
			t.Errorf("got %s, %v\nwant %s", saved, err, golden)
		}
		// A value marshals the same way as a pointer.
		if byValue, err := json.Marshal(tx); err != nil || !bytes.Equal(byValue, saved) {
			t.Errorf("by value: %s, %v", byValue, err)
		}
	}
}

// HTML characters are escaped by encoding/json; the value and the bytes are unchanged.
func TestJSONRoundTripKeepsBytes(t *testing.T) {
	tx := heldTx(nil)
	tx.AppendOp(&Follow{Follower: "alice", Following: "bob", What: []string{"blog"}})
	tx.AppendOp(&CustomJSON{ID: "x", JSON: `{"a":"\ud800 \\ud800 �"}`})
	tx.RefBlockPrefix, tx.Expiration = 1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("test", 3600))
	first, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded Transaction
	if err := json.Unmarshal(first, &reloaded); err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(&reloaded)
	if err != nil || !bytes.Equal(first, second) || !bytes.Equal(mustBytes(t, tx), mustBytes(t, &reloaded)) {
		t.Errorf("%s\n%s\n%v", first, second, err)
	}
}

func TestUnmarshalIsStrict(t *testing.T) {
	const good = `{"ref_block_num":1,"ref_block_prefix":2,"expiration":"2026-03-04T05:06:07",` +
		`"operations":[["transfer",{"from":"alice","to":"bob","amount":"1.000 HIVE","memo":"m"}],` +
		`["custom_json",{"required_auths":["alice","bob"],"required_posting_auths":[],"id":"x","json":"{}"}]],` +
		`"extensions":[],"signatures":[]}`
	var tx Transaction
	if err := tx.UnmarshalJSON([]byte(good)); err != nil {
		t.Fatal(err)
	}
	before := mustBytes(t, &tx)

	for name, change := range map[string][2]string{
		"unknown field":       {`{"ref_block_num"`, `{"block_num":1,"ref_block_num"`},
		"unknown op field":    {`"memo":"m"`, `"memo":"m","fee":"1.000 HIVE"`},
		"repeated field":      {`"to":"bob"`, `"to":"bob","to":"mallory"`},
		"other case":          {`"to":"bob"`, `"to":"bob","To":"mallory"`},
		"only other case":     {`"to":"bob"`, `"To":"bob"`},
		"missing field":       {`,"memo":"m"`, ``},
		"null field":          {`"memo":"m"`, `"memo":null`},
		"null auth":           {`["alice","bob"]`, `["alice",null]`},
		"null auths":          {`"required_posting_auths":[]`, `"required_posting_auths":null`},
		"unknown operation":   {`["transfer",`, `["vote",`},
		"long pair":           {`"memo":"m"}]`, `"memo":"m"},{}]`},
		"extension":           {`"extensions":[]`, `"extensions":[[0,{}]]`},
		"invalid UTF-8":       {`"memo":"m"`, "\"memo\":\"\xff\""},
		"lone high surrogate": {`"memo":"m"`, `"memo":"\ud800"`},
		"lone low surrogate":  {`"memo":"m"`, `"memo":"\udc00x"`},
		"unsorted auths":      {`["alice","bob"]`, `["bob","alice"]`},
		"repeated auths":      {`["alice","bob"]`, `["alice","alice"]`},
		"short amount":        {`1.000 HIVE`, `1 HIVE`},
		"STEEM":               {`1.000 HIVE`, `1.000 STEEM`},
		"SBD":                 {`1.000 HIVE`, `1.000 SBD`},
		"spaced amount":       {`1.000 HIVE`, `1.000  HIVE`},
		"asset object":        {`"1.000 HIVE"`, `{"amount":"1000","precision":3,"nai":"@@000000021"}`},
		"fraction of second":  {`05:06:07`, `05:06:07.5`},
		"zone":                {`05:06:07`, `05:06:07Z`},
		"block num too big":   {`"ref_block_num":1`, `"ref_block_num":65536`},
		"number as string":    {`"ref_block_num":1`, `"ref_block_num":"1"`},
		"short signature":     {`"signatures":[]`, `"signatures":["1f00"]`},
		"trailing data":       {`"signatures":[]}`, `"signatures":[]}{}`},
	} {
		bad := strings.Replace(good, change[0], change[1], 1)
		if bad == good {
			t.Fatalf("%s: nothing replaced", name)
		}
		if err := tx.UnmarshalJSON([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if !bytes.Equal(before, mustBytes(t, &tx)) {
		t.Error("a refused load changed the transaction")
	}
}

func TestMarshalRefuses(t *testing.T) {
	expiration := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, tx := range map[string]*Transaction{
		"no expiration": {Operations: []Operation{&Transfer{Amount: "1.000 HIVE"}}},
		"vote":          {Expiration: expiration, Operations: []Operation{&Vote{}}},
		"nil operation": {Expiration: expiration, Operations: []Operation{nil}},
		"invalid UTF-8": {Expiration: expiration, Operations: []Operation{&CustomJSON{JSON: "\xff"}}},
		"STEEM":         {Expiration: expiration, Operations: []Operation{&Transfer{Amount: "1.000 STEEM"}}},
		"short amount":  {Expiration: expiration, Operations: []Operation{&Transfer{Amount: "1 HIVE"}}},
		"unsorted":      {Expiration: expiration, Operations: []Operation{&CustomJSON{RequiredAuths: []string{"b", "a"}}}},
		"bad signature": {Expiration: expiration, Signatures: []string{"x"}},
	} {
		if data, err := json.Marshal(tx); err == nil {
			t.Errorf("%s: saved %s", name, data)
		}
	}
}

func TestBroadcastLoadedTransaction(t *testing.T) {
	var tx Transaction
	const saved = `{"ref_block_num":1,"ref_block_prefix":2,"expiration":"2026-03-04T05:06:07",` +
		`"operations":[],"extensions":[],"signatures":["%s"]}`
	if err := json.Unmarshal(fmt.Appendf(nil, saved, strings.Repeat("1f", 65)), &tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Broadcast(); err == nil {
		t.Error("broadcast without an API succeeded")
	}
}
