package l2

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// fixtures are actions read from testnet007 with getTransactionInfo, by action id.
func fixtures(t *testing.T) map[string]Transaction {
	t.Helper()
	data, err := os.ReadFile("testdata/nft_events.json")
	if err != nil {
		t.Fatal(err)
	}
	var found map[string]Transaction
	if err := json.Unmarshal(data, &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func fixtureLogs(t *testing.T, id string) Logs {
	t.Helper()
	tx, ok := fixtures(t)[id]
	if !ok {
		t.Fatalf("no fixture %s", id)
	}
	logs, err := tx.Logs()
	if err != nil {
		t.Fatal(err)
	}
	return logs
}

func TestTransferredNFTs(t *testing.T) {
	got, err := fixtureLogs(t, "f128051370a21d930c79d163cb0f6022eec2327e").TransferredNFTs()
	want := []TransferredNFT{
		{ID: 1, Symbol: "CWNFTA", From: "agent.smith01", FromType: "u", To: "agent.smith02", ToType: "u"},
		{ID: 2, Symbol: "CWNFTA", From: "agent.smith01", FromType: "u", To: "agent.smith02", ToType: "u"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestBurnedNFTs(t *testing.T) {
	// The logs also hold the "tokens" event that paid out what was locked.
	got, err := fixtureLogs(t, "de5935482eeaa030e405d710b215ec38817eb596").BurnedNFTs()
	want := []BurnedNFT{{
		ID: 14, Symbol: "CWNFTA", Account: "agent.smith01", OwnedBy: "u",
		UnlockedTokens: map[string]string{"CWTOKA": "2.500"}, UnlockedNFTs: []NFTSet{},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// The node answered each of these without an error and without doing anything.
func TestSilentNoOps(t *testing.T) {
	for name, id := range map[string]string{
		"transfer of a moved instance":  "444fd40da301632c11934a3ab8f28544da638f68-1",
		"transfer of a burned instance": "f8c6894ae61a4494ae61449680daa881322029b3-1",
		"burn of a moved instance":      "6a8a5ae5b6bb22795f00df4235fe84036fde02e2-1",
		"burn of a missing id":          "48e0c9b8235c38c92178d2865ec0996c88c8a37d",
		"burn while delegated":          "26465f435893b766d8a2907b85a11e7d8777134a-1",
		"transfer while delegated":      "26465f435893b766d8a2907b85a11e7d8777134a-2",
		"burn while undelegating":       "1939b4be205051379c189a3a9d9c196a92718586-1",
		"setProperties on a burned one": "6801d1c0d01ece3cda4551fc9fadbd00d3433f66-1",
	} {
		logs := fixtureLogs(t, id)
		moved, err := logs.TransferredNFTs()
		burned, burnErr := logs.BurnedNFTs()
		if err != nil || burnErr != nil || len(logs.Errors)+len(logs.Events)+len(moved)+len(burned) != 0 {
			t.Errorf("%s: %+v, %v, %v", name, logs, err, burnErr)
		}
	}
}

func TestPartialIssue(t *testing.T) {
	tx := fixtures(t)["8247168cad9a8fb38a0b97b057941e0450dc0050"]
	var asked struct{ Instances []NFTInstance }
	if err := tx.Payload(&asked); err != nil {
		t.Fatal(err)
	}
	logs := fixtureLogs(t, tx.TransactionID)
	issued, err := logs.IssuedNFTs()
	if err != nil || len(asked.Instances) != 10 || len(issued) != 3 || issued[0].ID != 11 || issued[2].ID != 13 {
		t.Fatalf("asked %d, got %+v, %v", len(asked.Instances), issued, err)
	}
	if len(logs.Errors) != 7 {
		t.Errorf("errors %q", logs.Errors)
	}
}

// Both requests also named 9999, which does not exist. The node moved or burned the rest
// and reported no error.
func TestMissingIDs(t *testing.T) {
	moved, err := fixtureLogs(t, "f128051370a21d930c79d163cb0f6022eec2327e").TransferredNFTs()
	if err != nil {
		t.Fatal(err)
	}
	burned, err := fixtureLogs(t, "28dbc86a575399f709cb3b316a2305f3af71fc99").BurnedNFTs()
	if err != nil {
		t.Fatal(err)
	}
	var movedIDs, burnedIDs []uint64
	for _, n := range moved {
		movedIDs = append(movedIDs, n.ID)
	}
	for _, n := range burned {
		burnedIDs = append(burnedIDs, n.ID)
	}
	for name, c := range map[string]struct {
		id   string
		done []uint64
	}{"transfer": {"f128051370a21d930c79d163cb0f6022eec2327e", movedIDs}, "burn": {"28dbc86a575399f709cb3b316a2305f3af71fc99", burnedIDs}} {
		var asked struct {
			NFTs []struct {
				IDs []string `json:"ids"`
			} `json:"nfts"`
		}
		if err := fixtures(t)[c.id].Payload(&asked); err != nil || len(asked.NFTs) != 1 {
			t.Fatalf("%s: payload %+v, %v", name, asked, err)
		}
		var missing []string
		for _, id := range asked.NFTs[0].IDs {
			if !slices.ContainsFunc(c.done, func(n uint64) bool { return strconv.FormatUint(n, 10) == id }) {
				missing = append(missing, id)
			}
		}
		if len(c.done) != 2 || !reflect.DeepEqual(missing, []string{"9999"}) {
			t.Errorf("%s: done %v, missing %v", name, c.done, missing)
		}
	}
}

// Constructed: the contract takes an id in any numeric form and echoes it.
func TestEventIDForms(t *testing.T) {
	for text, want := range map[string]uint64{`"7"`: 7, `"7.0"`: 7, `"0x10"`: 16, `"010"`: 10, `7`: 7} {
		logs := Logs{Events: []Event{{"nft", "transfer", json.RawMessage(`{"id":` + text + `}`)}}}
		got, err := logs.TransferredNFTs()
		if err != nil || len(got) != 1 || got[0].ID != want {
			t.Errorf("%s: got %+v, %v", text, got, err)
		}
	}
	for _, text := range []string{`"7.5"`, `"-1"`, `""`, `"x"`} {
		logs := Logs{Events: []Event{{"nft", "burn", json.RawMessage(`{"id":` + text + `}`)}}}
		if _, err := logs.BurnedNFTs(); err == nil {
			t.Errorf("%s accepted", text)
		}
	}
}

// The contract emits ids as they were written, white space and all.
func TestNFTIDsWithWhiteSpace(t *testing.T) {
	var logs Logs
	for _, id := range []string{` 7`, `7\n`, `\t+7\r `, `\ufeff7\u00a0\u2028`} {
		logs.Events = []Event{{Contract: "nft", Event: "transfer", Data: json.RawMessage(`{"id":"` + id + `"}`)}}
		if moved, err := logs.TransferredNFTs(); err != nil || len(moved) != 1 || moved[0].ID != 7 {
			t.Errorf("%s: %+v, %v", id, moved, err)
		}
	}
	// JavaScript does not count U+0085 as white space.
	for _, id := range []string{`\u00857`, `7 7`, `7.0000000000000000001`, ` `} {
		logs.Events = []Event{{Contract: "nft", Event: "transfer", Data: json.RawMessage(`{"id":"` + id + `"}`)}}
		if moved, err := logs.TransferredNFTs(); err == nil {
			t.Errorf("%s: %+v", id, moved)
		}
	}
}
