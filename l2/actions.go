package l2

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/srbde/hive-anther/transaction"
)

// Action is one contract call.
type Action struct {
	ContractName    string `json:"contractName"`
	ContractAction  string `json:"contractAction"`
	ContractPayload any    `json:"contractPayload"` // must encode as a JSON object
}

// MaxJSONBytes is the most JSON one custom_json operation can carry.
const MaxJSONBytes = 8192

// Operation is a custom_json ready to be added to a Hive transaction, and the number of
// actions in it.
type Operation struct {
	CustomJSON *transaction.CustomJSON
	Actions    int
}

// Pack puts the actions, in order, into as few custom_json operations as fit, each
// signed for account with its active key. Signing and broadcasting are left to the
// transaction package, as are Hive's per-block limits.
func (c *Client) Pack(account string, actions ...Action) ([]Operation, error) {
	if account == "" {
		return nil, errors.New("l2: account is required")
	}
	var ops []Operation
	var batch [][]byte
	size := 0

	flush := func() {
		if len(batch) == 0 {
			return
		}
		body := string(batch[0])
		if len(batch) > 1 {
			body = "[" + string(bytes.Join(batch, []byte(","))) + "]"
		}
		ops = append(ops, Operation{
			CustomJSON: &transaction.CustomJSON{ID: "ssc-" + c.chainID, JSON: body, RequiredAuths: []string{account}},
			Actions:    len(batch),
		})
		batch, size = nil, 0
	}

	for i, a := range actions {
		encoded, err := encodeAction(a)
		if err != nil {
			return nil, fmt.Errorf("l2: action %d: %w", i, err)
		}
		if len(encoded) > MaxJSONBytes {
			return nil, fmt.Errorf("l2: action %d is %d bytes; the limit is %d", i, len(encoded), MaxJSONBytes)
		}
		// Brackets and commas cost len(batch)+2 once there is more than one action.
		if len(batch) > 0 && size+len(encoded)+len(batch)+2 > MaxJSONBytes {
			flush()
		}
		batch = append(batch, encoded)
		size += len(encoded)
	}
	flush()
	return ops, nil
}

func encodeAction(a Action) ([]byte, error) {
	if a.ContractName == "" || a.ContractAction == "" {
		return nil, errors.New("contract name and action are required")
	}
	payload, err := encode(a.ContractPayload)
	if err != nil {
		return nil, err
	}
	// A node drops anything else without a trace.
	if !strings.HasPrefix(string(payload), "{") {
		return nil, errors.New("payload must be a JSON object")
	}
	a.ContractPayload = json.RawMessage(payload)
	return encode(a)
}

// encode is json.Marshal without HTML escaping, which would waste operation bytes.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// ActionIDs lists the ids of every action in a sent Hive transaction, in order. ops must
// be all of the transaction's operations.
func ActionIDs(hiveTxID string, ops []Operation) []string {
	var ids []string
	for opIndex, op := range ops {
		for i := range op.Actions {
			ids = append(ids, ActionID(hiveTxID, opIndex, len(ops), i, op.Actions))
		}
	}
	return ids
}
