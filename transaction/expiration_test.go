package transaction

import (
	"testing"
	"time"
)

// The broadcast JSON must name the same instant as the signed bytes, whatever zone the
// process or the caller's time is in.
func TestExpirationIsUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("test", -5*60*60)
	t.Cleanup(func() { time.Local = local })

	const want = "2025-01-01T00:00:00"
	tx := NewTransaction(nil)
	tx.Expiration = time.Unix(1735689600, 0).In(time.Local)
	if got := tx.ToDict()["expiration"]; got != want {
		t.Errorf("local expiration formatted as %v, want %s", got, want)
	}

	data, err := tx.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := TransactionFromBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Expiration.Location() != time.UTC || decoded.ToDict()["expiration"] != want {
		t.Errorf("decoded expiration is %v", decoded.Expiration)
	}
}
