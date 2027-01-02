package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/srbde/hive-anther/transaction"
)

// hived misreads \u escapes, so what can be sent literally must be.
func TestRequestsAvoidUnicodeEscapes(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	t.Cleanup(server.Close)
	c := NewClient([]string{server.URL}, 5)

	tx := transaction.NewTransaction(c)
	tx.RefBlockPrefix, tx.Expiration = 1, time.Unix(1735689600, 0)
	tx.AppendOp(&transaction.Transfer{From: "a", To: "b", Amount: "0.001 HIVE", Memo: "<&>\u2028\u2029 \\u2028 é"})
	tx.Signatures = []string{"00"}
	const want = `"memo":"<&>` + "\u2028\u2029" + ` \\u2028 é"`

	if _, err := tx.Broadcast(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, want) {
		t.Errorf("Call sent %s", body)
	}
	body = ""
	// The empty result is not a confirmation; only what was sent matters here.
	_, _ = c.BroadcastTransactionSynchronous(tx)
	if !strings.Contains(body, want) {
		t.Errorf("synchronous broadcast sent %s", body)
	}
}

// A Marshaler writes its own escapes, which SetEscapeHTML does not reach.
func TestRequestsUnescapeMarshaledTransaction(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	t.Cleanup(server.Close)

	tx := transaction.NewTransaction(nil)
	tx.RefBlockPrefix, tx.Expiration = 1, time.Unix(1735689600, 0)
	tx.AppendOp(&transaction.Transfer{From: "a", To: "b", Amount: "0.001 HIVE", Memo: "<&>\u2028 \\u003c"})
	if _, err := NewClient([]string{server.URL}, 5).Call("condenser_api", "broadcast_transaction", []any{tx}); err != nil {
		t.Fatal(err)
	}
	if want := `"memo":"<&>` + "\u2028" + ` \\u003c"`; !strings.Contains(body, want) {
		t.Errorf("sent %s", body)
	}
}

func TestRequestsRefuseWhatHivedWouldMisread(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request was sent")
	}))
	t.Cleanup(server.Close)
	c := NewClient([]string{server.URL}, 5)

	for _, memo := range []string{"a\x00", "\x01", "\b", "\f", "\x1f", "\\\x1b", "\xff"} {
		tx := transaction.NewTransaction(c)
		tx.RefBlockPrefix, tx.Expiration = 1, time.Unix(1735689600, 0)
		tx.AppendOp(&transaction.Transfer{From: "a", To: "b", Amount: "0.001 HIVE", Memo: memo})
		tx.Signatures = []string{"00"}

		if _, err := tx.Broadcast(); err == nil || !strings.Contains(err.Error(), "hived would misread") {
			t.Errorf("%q: Call: %v", memo, err)
		}
		_, err := c.BroadcastTransactionSynchronous(tx)
		if !errors.Is(err, ErrBroadcastNotSent) || !strings.Contains(err.Error(), "hived would misread") {
			t.Errorf("%q: synchronous broadcast: %v", memo, err)
		}
	}
	// Text that only looks like an escape, and what has a short escape hived knows.
	if _, err := encodeRequest("\\u0001 \\b \t\r\n \x7f \ufffd"); err != nil {
		t.Error(err)
	}
}
