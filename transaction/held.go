package transaction

// A held transaction is one that is prepared now and broadcast later, typically so that
// several parties can sign it in turn: Prepare, then AddSignature and json.Marshal by the
// first signer, then json.Unmarshal, review and AddSignature by the next, then broadcast.

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	cryptoutil "github.com/srbde/hive-anther/crypto"
)

const (
	// hiveMaxExpireIn is HIVE_MAX_TIME_UNTIL_SIGNATURE_EXPIRATION, the furthest ahead of
	// its head block that Hive accepts an expiration, since hardfork 28.
	hiveMaxExpireIn = 24 * time.Hour
	// MaxExpireIn is the longest lifetime Prepare gives a transaction: Hive's limit of 24
	// hours, less a margin for a node whose head block is a little behind.
	MaxExpireIn = hiveMaxExpireIn - time.Minute
	// clockSkew is how far the local clock may trail the chain's before AddSignature takes
	// a fresh transaction for one that expires too far ahead.
	clockSkew = 5 * time.Minute
)

// Prepare sets the reference block and the expiration of an unsigned transaction that will
// be held before it is broadcast. The reference block is the last irreversible one, so the
// transaction does not depend on a block that could be forked out, and the expiration is
// expireIn after the head block's time. expireIn runs from one second to MaxExpireIn; Sign
// alone gives 60 seconds, and a longer life only comes from calling Prepare.
//
// Once a signed copy has left your hands:
//
//   - It cannot be cancelled. Anyone holding it with enough signatures can broadcast it
//     until it expires. Only changing the signing key stops it.
//   - Treat it as a secret, including while signatures are still missing.
//   - A node keeps it pending for at most an hour, whatever its expiration, so it may
//     need sending again.
//   - A "duplicate transaction" error does not prove it is in a block: a node also
//     answers that for one that is only pending. Client.LocateTransaction looks it up.
func (tx *Transaction) Prepare(expireIn time.Duration) error {
	if len(tx.Signatures) > 0 {
		return errors.New("transaction is already signed")
	}
	if expireIn < time.Second || expireIn > MaxExpireIn {
		return fmt.Errorf("expiration must be between 1s and %s ahead, not %s", MaxExpireIn, expireIn)
	}
	if tx.API == nil {
		return errors.New("API not configured to get block params")
	}

	props, err := tx.API.GetDynamicGlobalProperties()
	if err != nil {
		return err
	}
	irreversible, ok := props["last_irreversible_block_num"].(float64)
	if !ok || irreversible < 1 {
		return errors.New("invalid last_irreversible_block_num")
	}
	headTime, ok := props["time"].(string)
	if !ok {
		return errors.New("invalid time")
	}
	head, err := time.Parse(timeFormat, headTime)
	if err != nil {
		return err
	}

	blockNum := uint32(irreversible)
	response, err := tx.API.Call("block_api", "get_block", map[string]any{"block_num": blockNum})
	if err != nil {
		return err
	}
	result, _ := response.(map[string]any)
	block, _ := result["block"].(map[string]any)
	blockID, _ := block["block_id"].(string)
	id, err := hex.DecodeString(blockID)
	// A block id starts with the block's number.
	if err != nil || len(id) != 20 || binary.BigEndian.Uint32(id) != blockNum {
		return fmt.Errorf("invalid response for block %d", blockNum)
	}

	tx.RefBlockNum = uint16(blockNum)
	tx.RefBlockPrefix = binary.LittleEndian.Uint32(id[4:8])
	tx.Expiration = head.Add(expireIn).Truncate(time.Second)
	return nil
}

// AddSignature signs a prepared transaction, keeping the signatures it already has. It
// never fetches or changes anything else, so what was reviewed is what gets signed.
// chainID is the signer's own configured Hive chain id, not one taken from whoever sent
// the transaction.
//
// It refuses a transaction that is not prepared, one that has expired or expires more than
// 24 hours from now by the local clock (a node would take it later, when you no longer
// expect it), and a key that has already signed.
//
// Review every operation before signing, including the raw JSON of any custom_json: a
// signature approves all of them together, and it cannot be withdrawn (see Prepare).
func (tx *Transaction) AddSignature(wif, chainID string) error {
	if tx.RefBlockPrefix == 0 || tx.Expiration.IsZero() {
		return errors.New("transaction is not prepared")
	}
	if len(tx.Operations) == 0 {
		return errors.New("transaction has no operations")
	}
	now := time.Now()
	if !now.Before(tx.Expiration) {
		return fmt.Errorf("transaction expired at %s", tx.Expiration.UTC().Format(timeFormat))
	}
	if tx.Expiration.Sub(now) > hiveMaxExpireIn+clockSkew {
		return fmt.Errorf("transaction expires more than %s from now", hiveMaxExpireIn)
	}

	public, err := cryptoutil.WIFToPublicKey(wif)
	if err != nil {
		return err
	}
	signers, err := tx.Signers(chainID)
	if err != nil {
		return err
	}
	if slices.Contains(signers, public) {
		return fmt.Errorf("key %s has already signed", public)
	}

	data, err := tx.Bytes()
	if err != nil {
		return fmt.Errorf("error serializing transaction: %w", err)
	}
	signature, err := cryptoutil.SignTransactionBytesWithChainID(data, wif, chainID)
	if err != nil {
		return fmt.Errorf("error signing transaction: %w", err)
	}
	tx.Signatures = append(tx.Signatures, signature)
	return nil
}

// Signers returns the public key behind each signature, in order.
//
// A signature made for another chain id or another transaction still yields a key, only
// an unrelated one. So a listed key means something only when it is one you expect, and
// whether the keys are enough for the operations is for Hive to decide.
func (tx *Transaction) Signers(chainID string) ([]string, error) {
	if id, err := hex.DecodeString(chainID); err != nil || len(id) != 32 {
		return nil, errors.New("chain ID must be 64 hex characters")
	}
	digest, err := tx.Digest(chainID)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(tx.Signatures))
	for i, signature := range tx.Signatures {
		key, err := cryptoutil.RecoverKeyFromSignature(signature, digest[:])
		if err != nil {
			return nil, fmt.Errorf("signature %d: %w", i, err)
		}
		keys = append(keys, key)
	}
	return keys, nil
}
