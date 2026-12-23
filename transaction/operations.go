package transaction

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/types"
)

// Authority represents a cryptographic voting or transaction threshold authority.
// It is an alias for types.Authority, which also handles Hive's JSON wire format for the
// read side (e.g. types.AccountData's owner/active/posting fields).
type Authority = types.Authority

// Helper function to serialize an Authority
func serializeAuthority(buf *bytes.Buffer, auth *Authority) error {
	if err := binary.Write(buf, binary.LittleEndian, auth.WeightThreshold); err != nil {
		return err
	}

	// 1. Serialize AccountAuths (sorted alphabetically by account name)
	accNames := make([]string, 0, len(auth.AccountAuths))
	for name := range auth.AccountAuths {
		accNames = append(accNames, name)
	}
	sort.Strings(accNames)

	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, uint64(len(accNames)))
	buf.Write(varintBuf[:n])

	for _, name := range accNames {
		if err := serializeString(buf, name); err != nil {
			return err
		}
		weight := auth.AccountAuths[name]
		if err := binary.Write(buf, binary.LittleEndian, weight); err != nil {
			return err
		}
	}

	// 2. Serialize KeyAuths (sorted by 33-byte compressed public key bytes, matching Hive flat_map order)
	type keyAuthEntry struct {
		keyBytes []byte
		weight   uint16
	}
	keyEntries := make([]keyAuthEntry, 0, len(auth.KeyAuths))
	for key, weight := range auth.KeyAuths {
		var keyBuf bytes.Buffer
		if err := serializePublicKey(&keyBuf, key); err != nil {
			return err
		}
		keyEntries = append(keyEntries, keyAuthEntry{
			keyBytes: keyBuf.Bytes(),
			weight:   weight,
		})
	}
	sort.Slice(keyEntries, func(i, j int) bool {
		return bytes.Compare(keyEntries[i].keyBytes, keyEntries[j].keyBytes) < 0
	})

	n = binary.PutUvarint(varintBuf, uint64(len(keyEntries)))
	buf.Write(varintBuf[:n])

	for _, entry := range keyEntries {
		buf.Write(entry.keyBytes)
		if err := binary.Write(buf, binary.LittleEndian, entry.weight); err != nil {
			return err
		}
	}

	return nil
}

// Helper function to serialize a public key (STM... or raw 33 bytes)
func serializePublicKey(buf *bytes.Buffer, pubKeyStr string) error {
	if pubKeyStr == "" {
		buf.Write(make([]byte, 33))
		return nil
	}
	trimmed := pubKeyStr
	if len(pubKeyStr) > 3 && (pubKeyStr[:3] == "STM" || pubKeyStr[:3] == "TST") {
		trimmed = pubKeyStr[3:]
	}
	decoded := crypto.Base58Decode(trimmed)
	if len(decoded) < 33 {
		return fmt.Errorf("invalid public key length: %d", len(decoded))
	}
	buf.Write(decoded[:33])
	return nil
}

// CommentOptions represents a comment_options operation.
type CommentOptions struct {
	Author               string             `json:"author"`
	Permlink             string             `json:"permlink"`
	MaxAcceptedPayout    string             `json:"max_accepted_payout"`
	PercentHBD           uint16             `json:"percent_hbd"`
	AllowVotes           bool               `json:"allow_votes"`
	AllowCurationRewards bool               `json:"allow_curation_rewards"`
	Extensions           []CommentExtension `json:"extensions"`
}

// CommentExtension is an interface for comment extensions.
type CommentExtension interface {
	VariantID() uint64
	Bytes() ([]byte, error)
}

// BeneficiaryRoute represents a single beneficiary and their reward share.
type BeneficiaryRoute struct {
	Account string `json:"account"`
	Weight  uint16 `json:"weight"`
}

// CommentPayoutBeneficiaries represents the beneficiaries comment extension.
type CommentPayoutBeneficiaries struct {
	Beneficiaries []BeneficiaryRoute `json:"beneficiaries"`
}

func (c *CommentPayoutBeneficiaries) VariantID() uint64 {
	return 0
}

func (c *CommentPayoutBeneficiaries) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	length := uint64(len(c.Beneficiaries))
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, length)
	buf.Write(varintBuf[:n])

	for _, b := range c.Beneficiaries {
		if err := serializeString(&buf, b.Account); err != nil {
			return nil, err
		}
		if err := binary.Write(&buf, binary.LittleEndian, b.Weight); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (co *CommentOptions) ToDict() (string, map[string]any) {
	exts := []any{}
	for _, ext := range co.Extensions {
		if bExt, ok := ext.(*CommentPayoutBeneficiaries); ok {
			exts = append(exts, []any{0, map[string]any{"beneficiaries": bExt.Beneficiaries}})
		}
	}

	return "comment_options", map[string]any{
		"author":                 co.Author,
		"permlink":               co.Permlink,
		"max_accepted_payout":    co.MaxAcceptedPayout,
		"percent_hbd":            co.PercentHBD,
		"allow_votes":            co.AllowVotes,
		"allow_curation_rewards": co.AllowCurationRewards,
		"extensions":             exts,
	}
}

func (co *CommentOptions) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 19) // ID 19
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, co.Author); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, co.Permlink); err != nil {
		return nil, err
	}

	amt, err := types.ParseAmount(co.MaxAcceptedPayout)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)

	if err := binary.Write(&buf, binary.LittleEndian, co.PercentHBD); err != nil {
		return nil, err
	}

	if co.AllowVotes {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}

	if co.AllowCurationRewards {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}

	extLen := uint64(len(co.Extensions))
	n = binary.PutUvarint(varintBuf, extLen)
	buf.Write(varintBuf[:n])

	for _, ext := range co.Extensions {
		n = binary.PutUvarint(varintBuf, ext.VariantID())
		buf.Write(varintBuf[:n])

		extBytes, err := ext.Bytes()
		if err != nil {
			return nil, err
		}
		buf.Write(extBytes)
	}

	return buf.Bytes(), nil
}

// FromBytes deserializes CommentOptions from binary bytes.
func (co *CommentOptions) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("CommentOptions deserialization not implemented")
}

// DeleteComment represents a delete_comment operation.
type DeleteComment struct {
	Author   string `json:"author"`
	Permlink string `json:"permlink"`
}

func (dc *DeleteComment) ToDict() (string, map[string]any) {
	return "delete_comment", map[string]any{
		"author":   dc.Author,
		"permlink": dc.Permlink,
	}
}

func (dc *DeleteComment) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 17) // ID 17
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, dc.Author); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, dc.Permlink); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FromBytes deserializes DeleteComment from binary bytes.
func (dc *DeleteComment) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("DeleteComment deserialization not implemented")
}

// TransferToVesting represents a transfer_to_vesting operation.
type TransferToVesting struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Amount string `json:"amount"`
}

func (tv *TransferToVesting) ToDict() (string, map[string]any) {
	return "transfer_to_vesting", map[string]any{
		"from":   tv.From,
		"to":     tv.To,
		"amount": tv.Amount,
	}
}

func (tv *TransferToVesting) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 3) // ID 3
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, tv.From); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, tv.To); err != nil {
		return nil, err
	}

	amt, err := types.ParseAmount(tv.Amount)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)

	return buf.Bytes(), nil
}

// FromBytes deserializes TransferToVesting from binary bytes (after op ID has been read).
func (tv *TransferToVesting) FromBytes(r *bytes.Reader) error {
	var err error
	if tv.From, err = deserializeString(r); err != nil {
		return err
	}
	if tv.To, err = deserializeString(r); err != nil {
		return err
	}
	amt, err := types.AmountFromBytes(r)
	if err != nil {
		return err
	}
	tv.Amount = amt.String()
	return nil
}

// WithdrawVesting represents a withdraw_vesting operation.
type WithdrawVesting struct {
	Account       string `json:"account"`
	VestingShares string `json:"vesting_shares"`
}

func (wv *WithdrawVesting) ToDict() (string, map[string]any) {
	return "withdraw_vesting", map[string]any{
		"account":        wv.Account,
		"vesting_shares": wv.VestingShares,
	}
}

func (wv *WithdrawVesting) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 4) // ID 4
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, wv.Account); err != nil {
		return nil, err
	}

	amt, err := types.ParseAmount(wv.VestingShares)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)

	return buf.Bytes(), nil
}

// FromBytes deserializes WithdrawVesting from binary bytes (after op ID has been read).
func (wv *WithdrawVesting) FromBytes(r *bytes.Reader) error {
	var err error
	if wv.Account, err = deserializeString(r); err != nil {
		return err
	}
	amt, err := types.AmountFromBytes(r)
	if err != nil {
		return err
	}
	wv.VestingShares = amt.String()
	return nil
}

// SetWithdrawVestingRoute represents a set_withdraw_vesting_route operation (op id 20).
type SetWithdrawVestingRoute struct {
	FromAccount string `json:"from_account"`
	ToAccount   string `json:"to_account"`
	Percent     uint16 `json:"percent"`
	AutoVest    bool   `json:"auto_vest"`
}

func (sr *SetWithdrawVestingRoute) ToDict() (string, map[string]any) {
	return "set_withdraw_vesting_route", map[string]any{
		"from_account": sr.FromAccount,
		"to_account":   sr.ToAccount,
		"percent":      sr.Percent,
		"auto_vest":    sr.AutoVest,
	}
}

func (sr *SetWithdrawVestingRoute) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	var varintBuf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(varintBuf[:], 20) // ID 20
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, sr.FromAccount); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, sr.ToAccount); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, sr.Percent); err != nil {
		return nil, err
	}
	if sr.AutoVest {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}
	return buf.Bytes(), nil
}

// FromBytes deserializes SetWithdrawVestingRoute from binary bytes (after op ID has been read).
func (sr *SetWithdrawVestingRoute) FromBytes(r *bytes.Reader) error {
	var err error
	if sr.FromAccount, err = deserializeString(r); err != nil {
		return err
	}
	if sr.ToAccount, err = deserializeString(r); err != nil {
		return err
	}
	if err = binary.Read(r, binary.LittleEndian, &sr.Percent); err != nil {
		return fmt.Errorf("reading percent: %w", err)
	}
	b, err := r.ReadByte()
	if err != nil {
		return fmt.Errorf("reading auto_vest: %w", err)
	}
	switch b {
	case 0:
		sr.AutoVest = false
	case 1:
		sr.AutoVest = true
	default:
		return fmt.Errorf("invalid auto_vest boolean byte: %d", b)
	}
	return nil
}

// TransferToSavings represents a transfer_to_savings operation (op id 32).
type TransferToSavings struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Amount string `json:"amount"`
	Memo   string `json:"memo"`
}

func (ts *TransferToSavings) ToDict() (string, map[string]any) {
	return "transfer_to_savings", map[string]any{
		"from":   ts.From,
		"to":     ts.To,
		"amount": ts.Amount,
		"memo":   ts.Memo,
	}
}

func (ts *TransferToSavings) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	var varintBuf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(varintBuf[:], 32) // ID 32
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, ts.From); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, ts.To); err != nil {
		return nil, err
	}
	amt, err := types.ParseAmount(ts.Amount)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)
	if err := serializeString(&buf, ts.Memo); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FromBytes deserializes TransferToSavings from binary bytes (after op ID has been read).
func (ts *TransferToSavings) FromBytes(r *bytes.Reader) error {
	var err error
	if ts.From, err = deserializeString(r); err != nil {
		return err
	}
	if ts.To, err = deserializeString(r); err != nil {
		return err
	}
	amt, err := types.AmountFromBytes(r)
	if err != nil {
		return err
	}
	ts.Amount = amt.String()
	if ts.Memo, err = deserializeString(r); err != nil {
		return err
	}
	return nil
}

// TransferFromSavings represents a transfer_from_savings operation (op id 33).
type TransferFromSavings struct {
	From      string `json:"from"`
	RequestID uint32 `json:"request_id"`
	To        string `json:"to"`
	Amount    string `json:"amount"`
	Memo      string `json:"memo"`
}

func (tfs *TransferFromSavings) ToDict() (string, map[string]any) {
	return "transfer_from_savings", map[string]any{
		"from":       tfs.From,
		"request_id": tfs.RequestID,
		"to":         tfs.To,
		"amount":     tfs.Amount,
		"memo":       tfs.Memo,
	}
}

func (tfs *TransferFromSavings) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	var varintBuf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(varintBuf[:], 33) // ID 33
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, tfs.From); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, tfs.RequestID); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, tfs.To); err != nil {
		return nil, err
	}
	amt, err := types.ParseAmount(tfs.Amount)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)
	if err := serializeString(&buf, tfs.Memo); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FromBytes deserializes TransferFromSavings from binary bytes (after op ID has been read).
func (tfs *TransferFromSavings) FromBytes(r *bytes.Reader) error {
	var err error
	if tfs.From, err = deserializeString(r); err != nil {
		return err
	}
	if err = binary.Read(r, binary.LittleEndian, &tfs.RequestID); err != nil {
		return fmt.Errorf("reading request_id: %w", err)
	}
	if tfs.To, err = deserializeString(r); err != nil {
		return err
	}
	amt, err := types.AmountFromBytes(r)
	if err != nil {
		return err
	}
	tfs.Amount = amt.String()
	if tfs.Memo, err = deserializeString(r); err != nil {
		return err
	}
	return nil
}

// CancelTransferFromSavings represents a cancel_transfer_from_savings operation (op id 34).
type CancelTransferFromSavings struct {
	From      string `json:"from"`
	RequestID uint32 `json:"request_id"`
}

func (cfs *CancelTransferFromSavings) ToDict() (string, map[string]any) {
	return "cancel_transfer_from_savings", map[string]any{
		"from":       cfs.From,
		"request_id": cfs.RequestID,
	}
}

func (cfs *CancelTransferFromSavings) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	var varintBuf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(varintBuf[:], 34) // ID 34
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, cfs.From); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, cfs.RequestID); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FromBytes deserializes CancelTransferFromSavings from binary bytes (after op ID has been read).
func (cfs *CancelTransferFromSavings) FromBytes(r *bytes.Reader) error {
	var err error
	if cfs.From, err = deserializeString(r); err != nil {
		return err
	}
	if err = binary.Read(r, binary.LittleEndian, &cfs.RequestID); err != nil {
		return fmt.Errorf("reading request_id: %w", err)
	}
	return nil
}

// DelegateVestingShares represents a delegate_vesting_shares operation.
type DelegateVestingShares struct {
	Delegator     string `json:"delegator"`
	Delegatee     string `json:"delegatee"`
	VestingShares string `json:"vesting_shares"`
}

func (dvs *DelegateVestingShares) ToDict() (string, map[string]any) {
	return "delegate_vesting_shares", map[string]any{
		"delegator":      dvs.Delegator,
		"delegatee":      dvs.Delegatee,
		"vesting_shares": dvs.VestingShares,
	}
}

func (dvs *DelegateVestingShares) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 40) // ID 40
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, dvs.Delegator); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, dvs.Delegatee); err != nil {
		return nil, err
	}

	amt, err := types.ParseAmount(dvs.VestingShares)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)

	return buf.Bytes(), nil
}

// FromBytes deserializes DelegateVestingShares from binary bytes.
func (dvs *DelegateVestingShares) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("DelegateVestingShares deserialization not implemented")
}

// ClaimRewardBalance represents a claim_reward_balance operation.
type ClaimRewardBalance struct {
	Account     string `json:"account"`
	RewardHive  string `json:"reward_hive"`
	RewardHBD   string `json:"reward_hbd"`
	RewardVests string `json:"reward_vests"`
}

func (crb *ClaimRewardBalance) ToDict() (string, map[string]any) {
	return "claim_reward_balance", map[string]any{
		"account":      crb.Account,
		"reward_hive":  crb.RewardHive,
		"reward_hbd":   crb.RewardHBD,
		"reward_vests": crb.RewardVests,
	}
}

func (crb *ClaimRewardBalance) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 39) // ID 39
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, crb.Account); err != nil {
		return nil, err
	}

	amtHive, err := types.ParseAmount(crb.RewardHive)
	if err != nil {
		return nil, err
	}
	amtHiveBytes, err := amtHive.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtHiveBytes)

	amtHbd, err := types.ParseAmount(crb.RewardHBD)
	if err != nil {
		return nil, err
	}
	amtHbdBytes, err := amtHbd.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtHbdBytes)

	amtVests, err := types.ParseAmount(crb.RewardVests)
	if err != nil {
		return nil, err
	}
	amtVestsBytes, err := amtVests.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtVestsBytes)

	return buf.Bytes(), nil
}

// FromBytes deserializes ClaimRewardBalance from binary bytes.
func (crb *ClaimRewardBalance) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("ClaimRewardBalance deserialization not implemented")
}

// RecurrentTransfer represents a recurrent_transfer operation.
type RecurrentTransfer struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Amount     string `json:"amount"`
	Memo       string `json:"memo"`
	Recurrence uint16 `json:"recurrence"`
	Executions uint16 `json:"executions"`
}

func (rt *RecurrentTransfer) ToDict() (string, map[string]any) {
	return "recurrent_transfer", map[string]any{
		"from":       rt.From,
		"to":         rt.To,
		"amount":     rt.Amount,
		"memo":       rt.Memo,
		"recurrence": rt.Recurrence,
		"executions": rt.Executions,
		"extensions": []any{},
	}
}

func (rt *RecurrentTransfer) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 49) // ID 49
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, rt.From); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, rt.To); err != nil {
		return nil, err
	}

	amt, err := types.ParseAmount(rt.Amount)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)

	if err := serializeString(&buf, rt.Memo); err != nil {
		return nil, err
	}

	if err := binary.Write(&buf, binary.LittleEndian, rt.Recurrence); err != nil {
		return nil, err
	}

	if err := binary.Write(&buf, binary.LittleEndian, rt.Executions); err != nil {
		return nil, err
	}

	// Extensions: empty array -> 0
	buf.WriteByte(0)

	return buf.Bytes(), nil
}

// FromBytes deserializes RecurrentTransfer from binary bytes.
func (rt *RecurrentTransfer) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("RecurrentTransfer deserialization not implemented")
}

// ClaimAccount represents a claim_account operation.
type ClaimAccount struct {
	Creator string `json:"creator"`
	Fee     string `json:"fee"`
}

func (ca *ClaimAccount) ToDict() (string, map[string]any) {
	return "claim_account", map[string]any{
		"creator":    ca.Creator,
		"fee":        ca.Fee,
		"extensions": []any{},
	}
}

func (ca *ClaimAccount) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 22) // ID 22
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, ca.Creator); err != nil {
		return nil, err
	}

	amt, err := types.ParseAmount(ca.Fee)
	if err != nil {
		return nil, err
	}
	amtBytes, err := amt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(amtBytes)

	// Extensions: empty array -> 0
	buf.WriteByte(0)

	return buf.Bytes(), nil
}

// FromBytes deserializes ClaimAccount from binary bytes.
func (ca *ClaimAccount) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("ClaimAccount deserialization not implemented")
}

// CreateClaimedAccount represents a create_claimed_account operation.
type CreateClaimedAccount struct {
	Creator        string     `json:"creator"`
	NewAccountName string     `json:"new_account_name"`
	Owner          *Authority `json:"owner"`
	Active         *Authority `json:"active"`
	Posting        *Authority `json:"posting"`
	MemoKey        string     `json:"memo_key"`
	JSONMetadata   string     `json:"json_metadata"`
}

func (cca *CreateClaimedAccount) ToDict() (string, map[string]any) {
	return "create_claimed_account", map[string]any{
		"creator":          cca.Creator,
		"new_account_name": cca.NewAccountName,
		"owner":            cca.Owner,
		"active":           cca.Active,
		"posting":          cca.Posting,
		"memo_key":         cca.MemoKey,
		"json_metadata":    cca.JSONMetadata,
		"extensions":       []any{},
	}
}

func (cca *CreateClaimedAccount) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 23) // ID 23
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, cca.Creator); err != nil {
		return nil, err
	}
	if err := serializeString(&buf, cca.NewAccountName); err != nil {
		return nil, err
	}

	if err := serializeAuthority(&buf, cca.Owner); err != nil {
		return nil, err
	}
	if err := serializeAuthority(&buf, cca.Active); err != nil {
		return nil, err
	}
	if err := serializeAuthority(&buf, cca.Posting); err != nil {
		return nil, err
	}

	if err := serializePublicKey(&buf, cca.MemoKey); err != nil {
		return nil, err
	}

	if err := serializeString(&buf, cca.JSONMetadata); err != nil {
		return nil, err
	}

	// Extensions: empty array -> 0
	buf.WriteByte(0)

	return buf.Bytes(), nil
}

// FromBytes deserializes CreateClaimedAccount from binary bytes.
func (cca *CreateClaimedAccount) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("CreateClaimedAccount deserialization not implemented")
}

// AccountUpdate represents an account_update operation.
type AccountUpdate struct {
	Account      string     `json:"account"`
	Owner        *Authority `json:"owner,omitempty"`
	Active       *Authority `json:"active,omitempty"`
	Posting      *Authority `json:"posting,omitempty"`
	MemoKey      string     `json:"memo_key"`
	JSONMetadata string     `json:"json_metadata"`
}

func (au *AccountUpdate) ToDict() (string, map[string]any) {
	dict := map[string]any{
		"account":       au.Account,
		"memo_key":      au.MemoKey,
		"json_metadata": au.JSONMetadata,
	}
	if au.Owner != nil {
		dict["owner"] = au.Owner
	}
	if au.Active != nil {
		dict["active"] = au.Active
	}
	if au.Posting != nil {
		dict["posting"] = au.Posting
	}
	return "account_update", dict
}

func (au *AccountUpdate) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	varintBuf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(varintBuf, 10) // ID 10
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, au.Account); err != nil {
		return nil, err
	}

	// Owner (optional)
	if au.Owner != nil {
		buf.WriteByte(1)
		if err := serializeAuthority(&buf, au.Owner); err != nil {
			return nil, err
		}
	} else {
		buf.WriteByte(0)
	}

	// Active (optional)
	if au.Active != nil {
		buf.WriteByte(1)
		if err := serializeAuthority(&buf, au.Active); err != nil {
			return nil, err
		}
	} else {
		buf.WriteByte(0)
	}

	// Posting (optional)
	if au.Posting != nil {
		buf.WriteByte(1)
		if err := serializeAuthority(&buf, au.Posting); err != nil {
			return nil, err
		}
	} else {
		buf.WriteByte(0)
	}

	if err := serializePublicKey(&buf, au.MemoKey); err != nil {
		return nil, err
	}

	if err := serializeString(&buf, au.JSONMetadata); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// FromBytes deserializes AccountUpdate from binary bytes.
func (au *AccountUpdate) FromBytes(r *bytes.Reader) error {
	return fmt.Errorf("AccountUpdate deserialization not implemented")
}

// LimitOrderCreate represents a limit_order_create operation on the internal HIVE/HBD market (op id 5).
type LimitOrderCreate struct {
	Owner        string    `json:"owner"`
	OrderID      uint32    `json:"orderid"`
	AmountToSell string    `json:"amount_to_sell"` // e.g. "1.000 HIVE"
	MinToReceive string    `json:"min_to_receive"` // e.g. "0.250 HBD"
	FillOrKill   bool      `json:"fill_or_kill"`
	Expiration   time.Time `json:"expiration"`
}

// ToDict returns the JSON representation of LimitOrderCreate.
func (lo *LimitOrderCreate) ToDict() (string, map[string]any) {
	return "limit_order_create", map[string]any{
		"owner":          lo.Owner,
		"orderid":        lo.OrderID,
		"amount_to_sell": lo.AmountToSell,
		"min_to_receive": lo.MinToReceive,
		"fill_or_kill":   lo.FillOrKill,
		"expiration":     lo.Expiration.UTC().Format("2006-01-02T15:04:05"),
	}
}

// Bytes returns the binary wire serialization of LimitOrderCreate.
func (lo *LimitOrderCreate) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	var varintBuf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(varintBuf[:], 5) // ID 5
	buf.Write(varintBuf[:n])

	if err := serializeString(&buf, lo.Owner); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, lo.OrderID); err != nil {
		return nil, err
	}

	sellAmt, err := types.ParseAmount(lo.AmountToSell)
	if err != nil {
		return nil, err
	}
	sellBytes, err := sellAmt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(sellBytes)

	recvAmt, err := types.ParseAmount(lo.MinToReceive)
	if err != nil {
		return nil, err
	}
	recvBytes, err := recvAmt.Bytes()
	if err != nil {
		return nil, err
	}
	buf.Write(recvBytes)

	if lo.FillOrKill {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}

	expUnix := lo.Expiration.Unix()
	if expUnix < 0 || expUnix > math.MaxUint32 {
		return nil, fmt.Errorf("order expiration outside uint32 range: %d", expUnix)
	}
	if err := binary.Write(&buf, binary.LittleEndian, uint32(expUnix)); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// FromBytes deserializes LimitOrderCreate from binary bytes (after op ID has been read).
func (lo *LimitOrderCreate) FromBytes(r *bytes.Reader) error {
	var err error
	if lo.Owner, err = deserializeString(r); err != nil {
		return err
	}
	if err = binary.Read(r, binary.LittleEndian, &lo.OrderID); err != nil {
		return fmt.Errorf("reading orderid: %w", err)
	}
	sellAmt, err := types.AmountFromBytes(r)
	if err != nil {
		return fmt.Errorf("reading amount_to_sell: %w", err)
	}
	lo.AmountToSell = sellAmt.String()

	recvAmt, err := types.AmountFromBytes(r)
	if err != nil {
		return fmt.Errorf("reading min_to_receive: %w", err)
	}
	lo.MinToReceive = recvAmt.String()

	fok, err := r.ReadByte()
	if err != nil {
		return fmt.Errorf("reading fill_or_kill: %w", err)
	}
	switch fok {
	case 0:
		lo.FillOrKill = false
	case 1:
		lo.FillOrKill = true
	default:
		return fmt.Errorf("invalid fill_or_kill boolean byte: %d", fok)
	}

	var exp uint32
	if err = binary.Read(r, binary.LittleEndian, &exp); err != nil {
		return fmt.Errorf("reading expiration: %w", err)
	}
	lo.Expiration = time.Unix(int64(exp), 0).UTC()
	return nil
}
