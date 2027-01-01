package transaction

import "testing"

// A node may answer with a null or short result; that is an error, not a panic.
func TestSignBadBlockResponse(t *testing.T) {
	for name, block := range map[string]any{
		"null result":    nil,
		"string result":  "nope",
		"null block":     map[string]any{"block": nil},
		"short previous": map[string]any{"block": map[string]any{"previous": "abcd"}},
	} {
		t.Run(name, func(t *testing.T) {
			node := goodNode()
			node.block = block
			tx := NewTransaction(node)
			if err := tx.Sign(publicTestWIF); err == nil {
				t.Error("signed")
			}
		})
	}
}
