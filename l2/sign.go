package l2

import (
	"errors"
	"fmt"
	"slices"

	cryptoutil "github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/transaction"
)

// MaxOpsPerBlock is Hive's limit on custom_json operations from one account in one block,
// across all of its transactions.
const MaxOpsPerBlock = 5

// maxTransactionBytes is the largest signed transaction Hive takes: the block size the
// witnesses have voted, 64 KiB, less 256.
const maxTransactionBytes = 65536 - 256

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
	return sign(api, hiveChainID, []string{wif}, ops)
}

// SignMany is Sign for a transaction that several accounts take part in, such as one
// account issuing a token and another locking it into NFTs. Pack each account's actions
// separately and pass the operations in the order they are to run. They succeed or fail
// together on Hive, but the L2 node runs each action on its own: one can fail and the
// rest still apply.
//
// MaxOpsPerBlock applies to each account named by the operations, not to the
// transaction, which must still fit in a Hive block.
//
// wifs holds the keys for every authority the operations name: the active key for
// RequiredAuths and the posting key for RequiredPostingAuths, which an active key does not
// replace. A key given twice, as when accounts share one, signs once: Hive rejects a
// repeated signature. Which keys an account needs is not looked up, so a missing key is
// reported by Hive at broadcast, and an extra one is signed with too (Hive accepts it).
func SignMany(api transaction.RPCClient, hiveChainID string, wifs []string, ops []Operation) (*Signed, error) {
	if _, err := checkOps(ops); err != nil {
		return nil, err
	}

	var keys []string
	seen := map[string]bool{}
	for i, wif := range wifs {
		public, err := cryptoutil.WIFToPublicKey(wif)
		if err != nil {
			return nil, fmt.Errorf("l2: key %d: %w", i, err)
		}
		if !seen[public] {
			seen[public] = true
			keys = append(keys, wif)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("l2: at least one key is required")
	}

	signed, err := sign(api, hiveChainID, keys, ops)
	if err != nil {
		return nil, err
	}
	if err := checkSize(signed.Transaction, len(keys)); err != nil {
		return nil, err
	}
	return signed, nil
}

// checkOps applies Hive's rules to the operations of one transaction and returns the
// number of accounts they name.
func checkOps(ops []Operation) (int, error) {
	if len(ops) == 0 {
		return 0, errors.New("l2: at least one operation is required")
	}
	count := map[string]int{}
	for i, op := range ops {
		if op.CustomJSON == nil {
			return 0, fmt.Errorf("l2: operation %d has nil CustomJSON", i)
		}
		active, posting := op.CustomJSON.RequiredAuths, op.CustomJSON.RequiredPostingAuths
		// Hive reads each list as a sorted set, so any other order would not match the
		// signature.
		if !sortedSet(active) || !sortedSet(posting) {
			return 0, fmt.Errorf("l2: operation %d: required auths must be sorted, without repeats", i)
		}
		accounts := slices.Concat(active, posting)
		if len(accounts) == 0 {
			return 0, fmt.Errorf("l2: operation %d names no account", i)
		}
		slices.Sort(accounts)
		// An operation counts once against every account it names.
		for _, account := range slices.Compact(accounts) {
			if count[account]++; count[account] > MaxOpsPerBlock {
				return 0, fmt.Errorf("l2: more than %d operations for %s", MaxOpsPerBlock, account)
			}
		}
	}
	return len(count), nil
}

// checkSize checks that tx still fits in a Hive block once it carries this many signatures.
func checkSize(tx *transaction.Transaction, signatures int) error {
	unsigned, err := tx.Bytes()
	if err != nil {
		return fmt.Errorf("l2: transaction size: %w", err)
	}
	// The signatures follow as a count and 65 bytes each.
	if size := len(unsigned) + 1 + 65*signatures; size > maxTransactionBytes {
		return fmt.Errorf("l2: transaction is %d bytes; the limit is %d", size, maxTransactionBytes)
	}
	return nil
}

func sortedSet(names []string) bool {
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			return false
		}
	}
	return true
}

func sign(api transaction.RPCClient, hiveChainID string, wifs []string, ops []Operation) (*Signed, error) {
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
	if err := tx.SignManyWithChainID(wifs, hiveChainID); err != nil {
		return nil, fmt.Errorf("l2: sign: %w", err)
	}
	id, err := tx.ID()
	if err != nil {
		return nil, fmt.Errorf("l2: transaction id: %w", err)
	}
	return &Signed{Transaction: tx, HiveTxID: id, ActionIDs: ActionIDs(id, ops)}, nil
}
