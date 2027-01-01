package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNullGlobalPropertiesIsAnError(t *testing.T) {
	for _, result := range []string{"null", `"nope"`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":`+result+`}`)
		}))
		t.Cleanup(server.Close)
		if props, err := NewClient([]string{server.URL}, 5).GetDynamicGlobalProperties(); err == nil {
			t.Errorf("%s: got %v", result, props)
		}
	}
}
