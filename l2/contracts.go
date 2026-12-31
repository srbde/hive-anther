package l2

import (
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
)

// Quantities are decimal strings throughout. The contracts reject numbers.

// TransferTokens sends tokens. A transfer to "null" burns them.
func TransferTokens(to, symbol, quantity, memo string) Action {
	p := map[string]any{"symbol": symbol, "to": to, "quantity": quantity}
	if memo != "" {
		p["memo"] = memo
	}
	return Action{"tokens", "transfer", p}
}

// IssueTokens creates tokens; only the token's issuer can.
func IssueTokens(to, symbol, quantity string) Action {
	return Action{"tokens", "issue", map[string]any{"symbol": symbol, "to": to, "quantity": quantity}}
}

// NFTInstance describes one NFT to issue.
type NFTInstance struct {
	Symbol     string         `json:"symbol"`
	To         string         `json:"to"`
	FeeSymbol  string         `json:"feeSymbol"`
	Properties map[string]any `json:"properties,omitempty"`
}

// MaxIssue is the most instances one issueMultiple action can create.
const MaxIssue = 10

// IssueNFTs creates up to MaxIssue instances. It can partly succeed: count the NFTs in
// Logs.IssuedNFTs, not the request. extra adds payload keys, which the contract ignores
// and the chain keeps, such as an order id.
func IssueNFTs(instances []NFTInstance, extra map[string]any) (Action, error) {
	if len(instances) == 0 || len(instances) > MaxIssue {
		return Action{}, fmt.Errorf("l2: issueMultiple takes 1 to %d instances", MaxIssue)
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

// TransferNFTs moves instances of one NFT, MaxTransfer to an action. Ids the sender does
// not own are skipped without an error, so check the events.
func TransferNFTs(to, symbol string, ids []uint64) []Action {
	var actions []Action
	for chunk := range slices.Chunk(ids, MaxTransfer) {
		text := make([]string, len(chunk)) // the contract rejects numeric ids
		for i, id := range chunk {
			text[i] = strconv.FormatUint(id, 10)
		}
		actions = append(actions, Action{"nft", "transfer", map[string]any{
			"to":   to,
			"nfts": []any{map[string]any{"symbol": symbol, "ids": text}},
		}})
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
	ID         uint64         `json:"id"`
	Symbol     string         `json:"symbol"`
	To         string         `json:"to"`
	Properties map[string]any `json:"properties"`
}

// IssuedNFTs lists the instances these logs show as created.
func (l Logs) IssuedNFTs() ([]IssuedNFT, error) {
	var issued []IssuedNFT
	for _, e := range l.Events {
		if e.Contract != "nft" || e.Event != "issue" {
			continue
		}
		var n IssuedNFT
		if err := json.Unmarshal(e.Data, &n); err != nil {
			return nil, fmt.Errorf("l2: nft issue event: %w", err)
		}
		issued = append(issued, n)
	}
	return issued, nil
}
