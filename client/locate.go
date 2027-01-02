package client

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// ErrTransactionNotFound means the node asked knows of no block holding the transaction.
// On its own this is not final: the transaction may still be pending, or be sent again,
// until it expires. It shows that the transaction will never be included only if that node
// has the full account history and its last irreversible block is later than the
// transaction's expiration, which this package does not check. Confirm on a second node
// before acting on it in a way that would be costly to get wrong, such as paying again.
var ErrTransactionNotFound = errors.New("transaction not found in any block")

// TransactionLocation is where in the chain a transaction is.
type TransactionLocation struct {
	BlockNum uint64
	TrxNum   uint64 // index within the block
}

// LocateTransaction finds the block holding a transaction, reversible blocks included, so
// the block can still be forked out until it is irreversible. It returns an error matching
// ErrTransactionNotFound if there is none. The node must serve account_history_api.
//
// This is the way to learn what became of a broadcast whose outcome is unknown: a
// "duplicate transaction" error does not show that a transaction reached a block.
func (c *Client) LocateTransaction(txID string) (*TransactionLocation, error) {
	if id, err := hex.DecodeString(txID); err != nil || len(id) != 20 {
		return nil, errors.New("transaction id must be 40 hex characters")
	}
	response, err := c.Call("account_history_api", "get_transaction", map[string]any{"id": txID, "include_reversible": true})
	if err != nil {
		if strings.Contains(err.Error(), "Unknown Transaction") {
			return nil, ErrTransactionNotFound
		}
		return nil, fmt.Errorf("get_transaction: %w", err)
	}
	result, _ := response.(map[string]any)
	id, _ := result["transaction_id"].(string)
	block, ok := jsonUint64(result["block_num"])
	index, indexOK := jsonUint64(result["transaction_num"])
	if !strings.EqualFold(id, txID) || !ok || block == 0 || !indexOK {
		return nil, fmt.Errorf("invalid get_transaction response for %s", txID)
	}
	return &TransactionLocation{BlockNum: block, TrxNum: index}, nil
}
