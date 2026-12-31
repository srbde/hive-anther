package l2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Status is a node's blockchain.getStatus answer.
type Status struct {
	LastBlockNumber             uint64 `json:"lastBlockNumber"`
	LastBlockRefHiveBlockNumber uint64 `json:"lastBlockRefHiveBlockNumber"`
	LastParsedHiveBlockNumber   uint64 `json:"lastParsedHiveBlockNumber"`
	LastHash                    string `json:"lastHash"`
	ChainID                     string `json:"chainId"`
	NodeVersion                 string `json:"SSCnodeVersion"`
	LightNode                   bool   `json:"lightNode"`
	DisabledMethods             struct {
		Blockchain []string `json:"blockchain"`
		Contracts  []string `json:"contracts"`
	} `json:"disabledMethods"`
}

// Block is an L2 block. L2 and Hive block numbers differ: a Hive block with nothing
// in it for this chain produces no L2 block.
type Block struct {
	BlockNumber         uint64          `json:"blockNumber"`
	RefHiveBlockNumber  uint64          `json:"refHiveBlockNumber"`
	RefHiveBlockID      string          `json:"refHiveBlockId"`
	Timestamp           string          `json:"timestamp"` // UTC, without a zone suffix
	Hash                string          `json:"hash"`
	PreviousHash        string          `json:"previousHash"`
	Transactions        []Transaction   `json:"transactions"`
	VirtualTransactions []Transaction   `json:"virtualTransactions"`
	Raw                 json.RawMessage `json:"-"` // the block as the node sent it, for archiving
}

// UnmarshalJSON decodes the block and keeps the original bytes in Raw.
func (b *Block) UnmarshalJSON(data []byte) error {
	type plain Block
	if err := json.Unmarshal(data, (*plain)(b)); err != nil {
		return err
	}
	b.Raw = append(json.RawMessage(nil), data...)
	return nil
}

// Transaction is one contract action and its outcome.
type Transaction struct {
	BlockNumber        uint64 `json:"blockNumber"` // set only by Client.Transaction
	RefHiveBlockNumber uint64 `json:"refHiveBlockNumber"`
	TransactionID      string `json:"transactionId"`
	Sender             string `json:"sender"`
	Contract           string `json:"contract"`
	Action             string `json:"action"`
	RawPayload         string `json:"payload"` // JSON text, as the chain stores it
	RawLogs            string `json:"logs"`    // JSON text
}

// Payload decodes the action's payload into out.
func (t Transaction) Payload(out any) error {
	return json.Unmarshal([]byte(t.RawPayload), out)
}

// Event is emitted by a contract.
type Event struct {
	Contract string          `json:"contract"`
	Event    string          `json:"event"`
	Data     json.RawMessage `json:"data"`
}

// Logs holds what an action did. One action can have both events and errors: a failed
// action is not rolled back as a whole.
type Logs struct {
	Events []Event  `json:"events"`
	Errors []string `json:"errors"`
}

// Logs decodes the transaction's logs.
func (t Transaction) Logs() (Logs, error) {
	var logs Logs
	if t.RawLogs == "" {
		return logs, nil
	}
	if err := json.Unmarshal([]byte(t.RawLogs), &logs); err != nil {
		return logs, fmt.Errorf("l2: logs of %s: %w", t.TransactionID, err)
	}
	return logs, nil
}

// Status returns the node's status.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	var s Status
	if err := c.call(ctx, "blockchain", "getStatus", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// CheckChain fails if the node serves a different chain than the Client was built for.
// Call it once at startup.
func (c *Client) CheckChain(ctx context.Context) error {
	s, err := c.Status(ctx)
	if err != nil {
		return err
	}
	if s.ChainID != c.chainID {
		return fmt.Errorf("l2: node serves chain %q, want %q", s.ChainID, c.chainID)
	}
	return nil
}

// Block returns the block, or nil if the node does not have it yet.
func (c *Client) Block(ctx context.Context, number uint64) (*Block, error) {
	var b *Block
	err := c.call(ctx, "blockchain", "getBlockInfo", map[string]uint64{"blockNumber": number}, &b)
	return b, err
}

// MaxBlockRange is the most blocks one BlockRange call can return.
const MaxBlockRange = 1000

// BlockRange returns up to count blocks from start, stopping at the head. Many nodes
// disable the range method; it then fetches one block at a time.
func (c *Client) BlockRange(ctx context.Context, start uint64, count int) ([]Block, error) {
	if count <= 0 || count > MaxBlockRange {
		return nil, fmt.Errorf("l2: block count must be 1 to %d", MaxBlockRange)
	}
	var blocks []Block
	params := map[string]any{"startBlockNumber": start, "count": count}
	err := c.call(ctx, "blockchain", "getBlockRangeInfo", params, &blocks)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || !strings.Contains(rpcErr.Message, "disabled") {
		return blocks, err
	}
	for n := start; n < start+uint64(count); n++ {
		b, err := c.Block(ctx, n)
		if err != nil {
			return nil, err
		}
		if b == nil {
			break
		}
		blocks = append(blocks, *b)
	}
	return blocks, nil
}

// Transaction returns the actions stored under id: none if unknown, one for a full
// action id, and several for the bare id of a batch.
func (c *Client) Transaction(ctx context.Context, id string) ([]Transaction, error) {
	var raw json.RawMessage
	if err := c.call(ctx, "blockchain", "getTransactionInfo", map[string]string{"txid": id}, &raw); err != nil {
		return nil, err
	}
	var many []Transaction
	if len(raw) > 0 && raw[0] == '[' {
		err := json.Unmarshal(raw, &many)
		return many, err
	}
	var one *Transaction
	if err := json.Unmarshal(raw, &one); err != nil || one == nil {
		return nil, err
	}
	return []Transaction{*one}, nil
}
