package l2

import (
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Quantities are decimal strings throughout. The contracts reject numbers. Builders that
// return no error pass them on unchecked; see ValidateQuantity.

// TransferTokens sends tokens. A transfer to "null" burns them.
func TransferTokens(to, symbol, quantity, memo string) Action {
	p := map[string]any{"symbol": symbol, "to": to, "quantity": quantity}
	if memo != "" {
		p["memo"] = memo
	}
	return Action{"tokens", "transfer", p}
}

// BurnTokens destroys tokens of the sender's, lowering the supply. The tokens contract has
// no burn action: this is a transfer to "null". It cannot be undone.
func BurnTokens(symbol, quantity, memo string) (Action, error) {
	if err := ValidateQuantity(quantity); err != nil {
		return Action{}, err
	}
	return TransferTokens("null", symbol, quantity, memo), nil
}

// IssueTokens creates tokens; only the token's issuer can.
func IssueTokens(to, symbol, quantity string) Action {
	return Action{"tokens", "issue", map[string]any{"symbol": symbol, "to": to, "quantity": quantity}}
}

// NFTInstance describes one NFT to issue.
type NFTInstance struct {
	Symbol    string `json:"symbol"`
	To        string `json:"to"`
	FeeSymbol string `json:"feeSymbol"`
	// LockTokens are taken from the issuer and held inside the NFT until it is burned,
	// which pays them to whoever owns it then. Symbol to quantity, at most 10 symbols.
	// Tokens can only be locked at issue.
	LockTokens map[string]string `json:"lockTokens,omitempty"`
	Properties map[string]any    `json:"properties,omitempty"`
}

// MaxIssue is the most instances one issueMultiple action can create.
const MaxIssue = 10

// IssueNFTs creates up to MaxIssue instances. It can partly succeed: count the NFTs in
// Logs.IssuedNFTs, not the request. An instance to "null" is refused: before Hive block
// 113200000 the chain accepts one, and whatever is locked in it is lost. Also refused is a
// LockTokens quantity that fails ValidateQuantity: the contract reads "0x10" as 16.
// extra adds payload keys, which the contract ignores and the chain keeps, such as an
// order id.
func IssueNFTs(instances []NFTInstance, extra map[string]any) (Action, error) {
	if len(instances) == 0 || len(instances) > MaxIssue {
		return Action{}, fmt.Errorf("l2: issueMultiple takes 1 to %d instances", MaxIssue)
	}
	for i, in := range instances {
		// The contract trims and lowercases the name before using it.
		if strings.EqualFold(strings.TrimSpace(in.To), "null") {
			return Action{}, fmt.Errorf("l2: instance %d: cannot issue an NFT to null", i)
		}
		for symbol, quantity := range in.LockTokens {
			if err := ValidateQuantity(quantity); err != nil {
				return Action{}, fmt.Errorf("l2: instance %d: lock %s: %w", i, symbol, err)
			}
		}
	}
	p := map[string]any{}
	for k, v := range extra {
		p[k] = v
	}
	p["instances"] = instances
	return Action{"nft", "issueMultiple", p}, nil
}

// MintNFTs splits any number of instances into issueMultiple actions, each carrying extra.
// Pack puts them together: 50 small instances fit in one operation.
func MintNFTs(instances []NFTInstance, extra map[string]any) ([]Action, error) {
	var actions []Action
	for chunk := range slices.Chunk(instances, MaxIssue) {
		a, err := IssueNFTs(chunk, extra)
		if err != nil {
			return nil, err
		}
		actions = append(actions, a)
	}
	return actions, nil
}

// MaxTransfer is the most NFT instances one transfer action can move.
const MaxTransfer = 50

// TransferNFTs moves instances of one NFT, MaxTransfer to an action.
//
// No errors does not mean an instance moved. Without an error or an event the contract
// skips ids that do not exist or that the sender does not own (burned ones included),
// and delegated or soulbound instances. Compare Logs.TransferredNFTs with the ids sent.
func TransferNFTs(to, symbol string, ids []uint64) []Action {
	var actions []Action
	for chunk := range slices.Chunk(ids, MaxTransfer) {
		actions = append(actions, Action{"nft", "transfer", map[string]any{
			"to":   to,
			"nfts": idList(symbol, chunk),
		}})
	}
	return actions
}

// MaxBurn is the most NFT instances one burn action can destroy.
const MaxBurn = 50

// BurnNFTs destroys instances of one NFT, MaxBurn to an action, releasing what is locked
// in them to the sender. Each burn emits "nft" "burn", and a "tokens"
// "transferFromContract" for each locked token.
//
// No errors does not mean an instance was burned. Without an error or an event the
// contract skips ids that do not exist or that the sender does not own (burned and listed
// ones included), and delegated instances, even while an undelegation is pending. Compare
// Logs.BurnedNFTs with the ids sent.
func BurnNFTs(symbol string, ids []uint64) []Action {
	var actions []Action
	for chunk := range slices.Chunk(ids, MaxBurn) {
		actions = append(actions, Action{"nft", "burn", map[string]any{"nfts": idList(symbol, chunk)}})
	}
	return actions
}

func idList(symbol string, ids []uint64) []any {
	text := make([]string, len(ids)) // the contract rejects numeric ids
	for i, id := range ids {
		text[i] = strconv.FormatUint(id, 10)
	}
	return []any{map[string]any{"symbol": symbol, "ids": text}}
}

// NFTEdit sets data properties on one instance. Properties not named keep their values.
type NFTEdit struct {
	ID         uint64         `json:"id,string"` // the contract rejects numeric ids
	Properties map[string]any `json:"properties"`
}

// MaxEdit is the most instances one setProperties action can change.
const MaxEdit = 50

// SetNFTProperties edits instances of one NFT, MaxEdit to an action. The sender must be
// an authorized editor of every property named, and a read-only property can be set only
// once. One wrong property name, type or permission rejects the whole action; a missing id
// is reported in Logs.Errors and the rest are edited. Ownership is not checked, so listed
// instances can be edited too. So can burned ones before Hive block 113200000; from then
// they are refused with an error. Like transfers and burns, it needs the active key, which
// Pack asks for; before Hive block 113039500 the posting key was accepted.
//
// The contract emits no events: Logs are empty on success. Read the nft contract's
// <symbol>instances table to confirm, and the action's payload to follow edits.
func SetNFTProperties(symbol string, edits []NFTEdit) []Action {
	var actions []Action
	for chunk := range slices.Chunk(edits, MaxEdit) {
		actions = append(actions, Action{"nft", "setProperties", map[string]any{"symbol": symbol, "nfts": chunk}})
	}
	return actions
}

// Moved reports whether the logs show this token movement, by transfer or by issue (which
// comes from "tokens"). An action's logs can also hold a fee transfer, so match the whole
// movement.
func (l Logs) Moved(from, to, symbol, quantity string) bool {
	want, ok := new(big.Rat).SetString(quantity)
	if !ok {
		return false
	}
	for _, e := range l.Events {
		if e.Contract != "tokens" || (e.Event != "transfer" && e.Event != "transferFromContract") {
			continue
		}
		var d struct{ From, To, Symbol, Quantity string }
		if json.Unmarshal(e.Data, &d) != nil || d.From != from || d.To != to || d.Symbol != symbol {
			continue
		}
		// Compared as numbers: a transfer echoes the quantity as sent, an issue pads it.
		if got, ok := new(big.Rat).SetString(d.Quantity); ok && got.Cmp(want) == 0 {
			return true
		}
	}
	return false
}

// IssuedNFT is a new instance reported by an nft issue event.
type IssuedNFT struct {
	ID           uint64            `json:"id"`
	Symbol       string            `json:"symbol"`
	To           string            `json:"to"`
	LockedTokens map[string]string `json:"lockedTokens"`
	Properties   map[string]any    `json:"properties"`
}

// IssuedNFTs lists the instances these logs show as created.
func (l Logs) IssuedNFTs() ([]IssuedNFT, error) {
	return nftEvents[IssuedNFT](l, "issue")
}

// TransferredNFT is one instance moved, as reported by an nft transfer event.
type TransferredNFT struct {
	ID       uint64 `json:"id"`
	Symbol   string `json:"symbol"`
	From     string `json:"from"`
	FromType string `json:"fromType"` // "u" for a user, "c" for a contract
	To       string `json:"to"`
	ToType   string `json:"toType"`
}

// UnmarshalJSON decodes the event's data.
func (n *TransferredNFT) UnmarshalJSON(data []byte) error {
	type plain TransferredNFT
	v := struct {
		*plain
		ID nftID `json:"id"`
	}{plain: (*plain)(n)}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n.ID = uint64(v.ID)
	return nil
}

// TransferredNFTs lists the instances these logs show as moved, including moves made by
// contracts, such as a market listing or the release of NFTs locked in a burned one.
func (l Logs) TransferredNFTs() ([]TransferredNFT, error) {
	return nftEvents[TransferredNFT](l, "transfer")
}

// NFTSet names instances of one NFT.
type NFTSet struct {
	Symbol string   `json:"symbol"`
	IDs    []uint64 `json:"ids"`
}

// UnmarshalJSON decodes a set as events carry it.
func (n *NFTSet) UnmarshalJSON(data []byte) error {
	var v struct {
		Symbol string  `json:"symbol"`
		IDs    []nftID `json:"ids"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n.Symbol, n.IDs = v.Symbol, make([]uint64, len(v.IDs))
	for i, id := range v.IDs {
		n.IDs[i] = uint64(id)
	}
	return nil
}

// BurnedNFT is one instance destroyed, as reported by an nft burn event.
type BurnedNFT struct {
	ID             uint64            `json:"id"`
	Symbol         string            `json:"symbol"`
	Account        string            `json:"account"` // who burned it and received what was locked
	OwnedBy        string            `json:"ownedBy"` // "u" for a user, "c" for a contract
	UnlockedTokens map[string]string `json:"unlockedTokens"`
	UnlockedNFTs   []NFTSet          `json:"unlockedNfts"`
}

// UnmarshalJSON decodes the event's data.
func (n *BurnedNFT) UnmarshalJSON(data []byte) error {
	type plain BurnedNFT
	v := struct {
		*plain
		ID nftID `json:"id"`
	}{plain: (*plain)(n)}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n.ID = uint64(v.ID)
	return nil
}

// BurnedNFTs lists the instances these logs show as destroyed.
func (l Logs) BurnedNFTs() ([]BurnedNFT, error) {
	return nftEvents[BurnedNFT](l, "burn")
}

// nftID reads an id from a number or a string. Transfer and burn events carry it as the
// text the sender wrote, which the contract reads with bignumber.js: white space around it
// and other ways of writing a number, such as "7.0" or "0x7", are accepted. The value must
// be exactly whole: one that only rounding to a float would make whole, such as
// "7.0000000000000000001", is an error.
type nftID uint64

func (id *nftID) UnmarshalJSON(data []byte) error {
	text := string(data)
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
	}
	n, ok := new(big.Rat).SetString(jsTrim(text))
	if !ok || !n.IsInt() || !n.Num().IsUint64() {
		return fmt.Errorf("l2: bad NFT id %s", data)
	}
	*id = nftID(n.Num().Uint64())
	return nil
}

// jsTrim is JavaScript's String.prototype.trim, which is strings.TrimSpace except that it
// strips U+FEFF and keeps U+0085.
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r)
	})
}

func nftEvents[T any](l Logs, event string) ([]T, error) {
	var found []T
	for _, e := range l.Events {
		if e.Contract != "nft" || e.Event != event {
			continue
		}
		var v T
		if err := json.Unmarshal(e.Data, &v); err != nil {
			return nil, fmt.Errorf("l2: nft %s event: %w", event, err)
		}
		found = append(found, v)
	}
	return found, nil
}
