package l2

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/srbde/hive-anther/transaction"
)

// Prepare puts the operations into one unsigned Hive transaction that will be held while
// it is signed, with SignMany's checks on the operations. It lives for expireIn, up to
// transaction.MaxExpireIn. Each party then calls AddSignature on it with their own key
// and Hive chain id, passing it on as JSON (json.Marshal and json.Unmarshal), and anyone
// broadcasts it once it has enough signatures. Where it is kept meanwhile is up to the
// caller.
//
// Hive takes at most 65280 bytes, signatures included. Prepare cannot know how many keys
// will sign, and leaves room for one per account named: each further one, as for an
// account whose authority needs several keys, adds 65 bytes. Near the limit, signatures
// can therefore make a transaction too large to broadcast, so leave that much spare.
//
// Who receives one should check it with Operations, then review every operation and the
// raw L2 JSON in it before signing, taking both chain ids from their own configuration: a
// signature approves all of it together.
//
// A signed copy cannot be cancelled except by changing the signing key, so treat it as a
// secret. A node keeps it pending for at most an hour, so it may need sending again, and a
// "duplicate" error does not prove it is in a block: see transaction.Transaction.Prepare.
func Prepare(api transaction.RPCClient, expireIn time.Duration, ops []Operation) (*transaction.Transaction, error) {
	accounts, err := checkOps(ops)
	if err != nil {
		return nil, err
	}
	if api == nil {
		return nil, errors.New("l2: a Hive API client is required")
	}
	tx := transaction.NewTransaction(api)
	for _, op := range ops {
		tx.AppendOp(op.CustomJSON)
	}
	if err := tx.Prepare(expireIn); err != nil {
		return nil, fmt.Errorf("l2: prepare: %w", err)
	}
	// A signature per account is the usual number; see above for when it is more.
	if err := checkSize(tx, accounts); err != nil {
		return nil, err
	}
	return tx, nil
}

// Operations returns the L2 operations of a transaction, such as one loaded from JSON, for
// inspection before signing. It is an error unless every operation is a custom_json for the
// chain l2ChainID holding well-formed actions, so nothing else rides along unnoticed.
// ActionIDs(id, ops) gives the ids the actions will have, id being tx.ID().
//
// It checks the form only. What the actions do is in each CustomJSON.JSON, which the
// signer has to read; the node runs each one as the first account in RequiredAuths, or in
// RequiredPostingAuths if that is empty.
func Operations(tx *transaction.Transaction, l2ChainID string) ([]Operation, error) {
	if tx == nil {
		return nil, errors.New("l2: no transaction")
	}
	if l2ChainID == "" {
		return nil, errors.New("l2: chain id is required")
	}
	ops := make([]Operation, len(tx.Operations))
	for i, op := range tx.Operations {
		cj, ok := op.(*transaction.CustomJSON)
		if !ok || cj == nil {
			return nil, fmt.Errorf("l2: operation %d is not a custom_json", i)
		}
		if cj.ID != "ssc-"+l2ChainID {
			return nil, fmt.Errorf("l2: operation %d has id %q, not for chain %s", i, cj.ID, l2ChainID)
		}
		actions, err := countActions(cj.JSON)
		if err != nil {
			return nil, fmt.Errorf("l2: operation %d: %w", i, err)
		}
		ops[i] = Operation{CustomJSON: cj, Actions: actions}
	}
	if _, err := checkOps(ops); err != nil {
		return nil, err
	}
	return ops, nil
}

// countActions checks that body is one action or a list of them, and counts them.
func countActions(body string) (int, error) {
	if len(body) > MaxJSONBytes {
		return 0, fmt.Errorf("JSON is %d bytes; the limit is %d", len(body), MaxJSONBytes)
	}
	if !utf8.ValidString(body) || !json.Valid([]byte(body)) {
		return 0, errors.New("invalid JSON")
	}
	// A node takes the last of two equal keys, which a reader may well miss.
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if err := uniqueKeys(decoder); err != nil {
		return 0, err
	}

	actions := []json.RawMessage{json.RawMessage(body)}
	if strings.HasPrefix(strings.TrimLeft(body, " \t\r\n"), "[") {
		if err := json.Unmarshal([]byte(body), &actions); err != nil {
			return 0, err
		}
	}
	if len(actions) == 0 {
		return 0, errors.New("no actions")
	}
	for i, raw := range actions {
		// A map, unlike a struct, matches keys exactly, as the node does.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 3 {
			return 0, fmt.Errorf("action %d must have contractName, contractAction and contractPayload only", i)
		}
		for _, key := range []string{"contractName", "contractAction"} {
			var name string
			if err := json.Unmarshal(fields[key], &name); err != nil || name == "" {
				return 0, fmt.Errorf("action %d has no %s", i, key)
			}
		}
		if !bytes.HasPrefix(fields["contractPayload"], []byte("{")) {
			return 0, fmt.Errorf("action %d: contractPayload must be a JSON object", i)
		}
	}
	return len(actions), nil
}

// uniqueKeys reads one JSON value and fails if any object in it repeats a key.
func uniqueKeys(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			if seen[name] {
				return fmt.Errorf("key %q is repeated", name)
			}
			seen[name] = true
			if err := uniqueKeys(decoder); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := uniqueKeys(decoder); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = decoder.Token()
	return err
}
