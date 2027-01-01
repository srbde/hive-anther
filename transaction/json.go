package transaction

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/srbde/hive-anther/types"
)

// timeFormat is how Hive writes a time, which is always UTC.
const timeFormat = "2006-01-02T15:04:05"

type jsonTransaction struct {
	RefBlockNum    uint16   `json:"ref_block_num"`
	RefBlockPrefix uint32   `json:"ref_block_prefix"`
	Expiration     string   `json:"expiration"`
	Operations     []any    `json:"operations"`
	Extensions     []any    `json:"extensions"`
	Signatures     []string `json:"signatures"`
}

type jsonTransfer struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Amount string `json:"amount"`
	Memo   string `json:"memo"`
}

type jsonCustomJSON struct {
	RequiredAuths        []string `json:"required_auths"`
	RequiredPostingAuths []string `json:"required_posting_auths"`
	ID                   string   `json:"id"`
	JSON                 string   `json:"json"`
}

// MarshalJSON writes the transaction as Hive's own (condenser) JSON, signed or not. The
// output is a secret if it carries signatures: see Prepare.
//
// Only transfer and custom_json operations can be saved so far, and only a transaction
// that UnmarshalJSON would read back to the same bytes: strings must be valid UTF-8,
// amounts written as Hive writes them ("1.000 HIVE"), and required auths sorted without
// repeats.
//
// The text is for saving and passing on, not for posting to a node as it is: encoding/json
// writes <, >, & and the line and paragraph separators as \u escapes, which hived misreads,
// so that it would see other bytes than were signed. Send a transaction with this module's
// client, which undoes those escapes.
func (tx Transaction) MarshalJSON() ([]byte, error) {
	if s := tx.Expiration.Unix(); s <= 0 || s > math.MaxUint32 {
		return nil, errors.New("transaction has no valid expiration")
	}
	out := jsonTransaction{
		RefBlockNum:    tx.RefBlockNum,
		RefBlockPrefix: tx.RefBlockPrefix,
		Expiration:     tx.Expiration.UTC().Format(timeFormat),
		Operations:     []any{},
		Extensions:     []any{},
		Signatures:     append([]string{}, tx.Signatures...),
	}
	for i, op := range tx.Operations {
		if op == nil {
			return nil, fmt.Errorf("operation %d is nil", i)
		}
		name, params := op.ToDict()
		var body any
		switch name {
		case "transfer":
			t := jsonTransfer{}
			t.From, _ = params["from"].(string)
			t.To, _ = params["to"].(string)
			t.Amount, _ = params["amount"].(string)
			t.Memo, _ = params["memo"].(string)
			body = t
		case "custom_json":
			c := jsonCustomJSON{}
			c.RequiredAuths, _ = params["required_auths"].([]string)
			c.RequiredPostingAuths, _ = params["required_posting_auths"].([]string)
			c.ID, _ = params["id"].(string)
			c.JSON, _ = params["json"].(string)
			body = c
		default:
			return nil, fmt.Errorf("operation %d: saving %s is not supported", i, name)
		}
		out.Operations = append(out.Operations, []any{name, body})
	}

	data, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	var reloaded Transaction
	if err := reloaded.UnmarshalJSON(data); err != nil {
		return nil, fmt.Errorf("transaction cannot be saved: %w", err)
	}
	want, err := tx.Bytes()
	if err != nil {
		return nil, err
	}
	got, err := reloaded.Bytes()
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(want, got) {
		return nil, errors.New("transaction cannot be saved: it would not read back to the same bytes (is a string not valid UTF-8?)")
	}
	return data, nil
}

// UnmarshalJSON reads Hive (condenser) transaction JSON, strictly, because its result may
// be signed: every field must be present exactly once and spelled exactly, and unknown
// fields or operations, extensions, nulls, invalid UTF-8 and unsorted required auths are
// errors. Only transfer and custom_json operations are read so far. API is left as it is,
// and nothing is changed on error.
//
// The contents of a custom_json's json string are not looked at. Signatures are not
// verified: see Signers.
func (tx *Transaction) UnmarshalJSON(data []byte) error {
	if !utf8.Valid(data) || !pairedSurrogates(data) {
		return errors.New("transaction JSON is not valid UTF-8")
	}
	fields, err := jsonObject(data, "ref_block_num", "ref_block_prefix", "expiration", "operations", "extensions", "signatures")
	if err != nil {
		return err
	}

	num, err := strconv.ParseUint(string(fields["ref_block_num"]), 10, 16)
	if err != nil {
		return fmt.Errorf("ref_block_num: %w", err)
	}
	prefix, err := strconv.ParseUint(string(fields["ref_block_prefix"]), 10, 32)
	if err != nil {
		return fmt.Errorf("ref_block_prefix: %w", err)
	}

	text, err := jsonString(fields["expiration"])
	if err != nil {
		return fmt.Errorf("expiration: %w", err)
	}
	expiration, err := time.Parse(timeFormat, text)
	// Parse also accepts fractions of a second, which Hive has no room for.
	if err != nil || expiration.Format(timeFormat) != text || expiration.Unix() <= 0 || expiration.Unix() > math.MaxUint32 {
		return fmt.Errorf("invalid expiration %q", text)
	}

	extensions, err := jsonArray(fields["extensions"])
	if err != nil || len(extensions) != 0 {
		return errors.New("extensions must be an empty array")
	}

	signatures, err := jsonStrings(fields["signatures"])
	if err != nil {
		return fmt.Errorf("signatures: %w", err)
	}
	for i, signature := range signatures {
		if raw, err := hex.DecodeString(signature); err != nil || len(raw) != 65 {
			return fmt.Errorf("signature %d is not 65 bytes of hex", i)
		}
	}

	entries, err := jsonArray(fields["operations"])
	if err != nil {
		return fmt.Errorf("operations: %w", err)
	}
	operations := make([]Operation, len(entries))
	for i, entry := range entries {
		if operations[i], err = operationFromJSON(entry); err != nil {
			return fmt.Errorf("operation %d: %w", i, err)
		}
	}

	tx.RefBlockNum = uint16(num)
	tx.RefBlockPrefix = uint32(prefix)
	tx.Expiration = expiration
	tx.Operations = operations
	tx.Signatures = signatures
	return nil
}

func operationFromJSON(data json.RawMessage) (Operation, error) {
	pair, err := jsonArray(data)
	if err != nil || len(pair) != 2 {
		return nil, errors.New("an operation is a [name, body] pair")
	}
	name, err := jsonString(pair[0])
	if err != nil {
		return nil, fmt.Errorf("name: %w", err)
	}

	switch name {
	case "transfer":
		fields, err := jsonObject(pair[1], "from", "to", "amount", "memo")
		if err != nil {
			return nil, err
		}
		op := &Transfer{}
		for key, into := range map[string]*string{"from": &op.From, "to": &op.To, "amount": &op.Amount, "memo": &op.Memo} {
			if *into, err = jsonString(fields[key]); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
		}
		// Another spelling could mean another precision to Hive than to this package.
		amount, err := types.ParseAmount(op.Amount)
		// STEEM and SBD are left out: they sign the same bytes as HIVE and HBD, so a
		// reader could take a transfer to move something else than it does.
		if err != nil || amount.String() != op.Amount || !slices.Contains([]string{"HIVE", "HBD", "VESTS"}, amount.Symbol) {
			return nil, fmt.Errorf("invalid amount %q", op.Amount)
		}
		return op, nil

	case "custom_json":
		fields, err := jsonObject(pair[1], "required_auths", "required_posting_auths", "id", "json")
		if err != nil {
			return nil, err
		}
		op := &CustomJSON{}
		for key, into := range map[string]*[]string{"required_auths": &op.RequiredAuths, "required_posting_auths": &op.RequiredPostingAuths} {
			if *into, err = jsonStrings(fields[key]); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			// Hive reads these as sorted sets, so any other order would change the bytes.
			if !slices.IsSorted(*into) || len(slices.Compact(slices.Clone(*into))) != len(*into) {
				return nil, fmt.Errorf("%s must be sorted, without repeats", key)
			}
		}
		for key, into := range map[string]*string{"id": &op.ID, "json": &op.JSON} {
			if *into, err = jsonString(fields[key]); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
		}
		return op, nil
	}
	return nil, fmt.Errorf("unsupported operation %q", name)
}

// jsonObject splits an object that has exactly these keys, each once and none null.
// encoding/json alone would ignore case and let a later duplicate win, so that a reader of
// the text could see something other than what is signed.
func jsonObject(data []byte, keys ...string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		if !slices.Contains(keys, key) {
			return nil, fmt.Errorf("unknown field %q", key)
		}
		if _, repeated := fields[key]; repeated {
			return nil, fmt.Errorf("field %q is repeated", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if string(value) == "null" {
			return nil, fmt.Errorf("field %q is null", key)
		}
		fields[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the object")
	}
	for _, key := range keys {
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("missing field %q", key)
		}
	}
	return fields, nil
}

func jsonArray(data json.RawMessage) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if len(data) == 0 || data[0] != '[' {
		return nil, errors.New("expected a JSON array")
	}
	err := json.Unmarshal(data, &items)
	return items, err
}

func jsonString(data json.RawMessage) (string, error) {
	var s string
	if len(data) == 0 || data[0] != '"' {
		return "", errors.New("expected a JSON string")
	}
	err := json.Unmarshal(data, &s)
	return s, err
}

func jsonStrings(data json.RawMessage) ([]string, error) {
	items, err := jsonArray(data)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(items))
	for i, item := range items {
		if out[i], err = jsonString(item); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// pairedSurrogates reports whether every \u escape for half of a surrogate pair has its
// other half. encoding/json silently replaces a lone one with U+FFFD.
func pairedSurrogates(data []byte) bool {
	escape := func(i int) rune {
		if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
			return -1
		}
		n, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
		if err != nil {
			return -1
		}
		return rune(n)
	}
	// Backslashes only occur inside strings.
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		switch r := escape(i); {
		case r >= 0xd800 && r < 0xdc00:
			if low := escape(i + 6); low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 11
		case r >= 0xdc00 && r <= 0xdfff:
			return false
		default:
			i++ // skip the escaped character, which may be a backslash
		}
	}
	return true
}
