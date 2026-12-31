package l2

import (
	"errors"
	"fmt"

	cryptoutil "github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/transaction"
)

// MaxOpsPerBlock is Hive's limit on custom_json operations from one account in one block,
// across all of its transactions.
const MaxOpsPerBlock = 5

// Signed is a signed Hive transaction and the ids it will have on both layers. Store it
// before broadcasting: resending the same transaction cannot apply it twice.
type Signed struct {
	Transaction *transaction.Transaction
	HiveTxID    string
	ActionIDs   []string
}

// Sign puts up to MaxOpsPerBlock operations into one Hive transaction and signs it with
// an active key. api supplies the reference block, and an empty hiveChainID means Hive
// mainnet. Broadcasting is left to client.BroadcastTransactionSynchronous.
func Sign(api transaction.RPCClient, hiveChainID, wif string, ops []Operation) (*Signed, error) {
	if len(ops) == 0 || len(ops) > MaxOpsPerBlock {
		return nil, fmt.Errorf("l2: a transaction takes 1 to %d operations", MaxOpsPerBlock)
	}
	if api == nil {
		return nil, errors.New("l2: a Hive API client is required")
	}
	if hiveChainID == "" {
		hiveChainID = cryptoutil.HiveChainID
	}
	tx := transaction.NewTransaction(api)
	for i, op := range ops {
		if op.CustomJSON == nil {
			return nil, fmt.Errorf("l2: operation %d has nil CustomJSON", i)
		}
		tx.AppendOp(op.CustomJSON)
	}
	if err := tx.SignWithChainID(wif, hiveChainID); err != nil {
		return nil, fmt.Errorf("l2: sign: %w", err)
	}
	id, err := tx.ID()
	if err != nil {
		return nil, fmt.Errorf("l2: transaction id: %w", err)
	}
	return &Signed{Transaction: tx, HiveTxID: id, ActionIDs: ActionIDs(id, ops)}, nil
}
