package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocateTransaction(t *testing.T) {
	id := strings.Repeat("ab", 20)
	locate := func(txID, answer string) (*TransactionLocation, error) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			const want = `"method":"account_history_api.get_transaction","params":{"id":"`
			if !strings.Contains(string(body), want) || !strings.Contains(string(body), `"include_reversible":true`) {
				t.Errorf("request %s", body)
			}
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,`+answer+`}`)
		}))
		t.Cleanup(server.Close)
		return NewClient([]string{server.URL}, 5).LocateTransaction(txID)
	}

	found, err := locate(id, `"result":{"transaction_id":"`+id+`","block_num":113041793,"transaction_num":0}`)
	if err != nil || *found != (TransactionLocation{BlockNum: 113041793}) {
		t.Errorf("%+v, %v", found, err)
	}
	// As a mainnet node words it.
	_, err = locate(id, `"error":{"code":-32003,"message":"Assert Exception:false: Unknown Transaction `+id+`"}`)
	if !errors.Is(err, ErrTransactionNotFound) {
		t.Errorf("not found: %v", err)
	}
	for name, answer := range map[string]string{
		"other error": `"error":{"code":-32003,"message":"nope"}`,
		"null":        `"result":null`,
		"other id":    `"result":{"transaction_id":"` + strings.Repeat("cd", 20) + `","block_num":1,"transaction_num":0}`,
		"no block":    `"result":{"transaction_id":"` + id + `","transaction_num":0}`,
	} {
		if found, err := locate(id, answer); err == nil || errors.Is(err, ErrTransactionNotFound) {
			t.Errorf("%s: %+v, %v", name, found, err)
		}
	}
	if _, err := NewClient(nil, 5).LocateTransaction("abc"); err == nil {
		t.Error("accepted a short id")
	}
}
