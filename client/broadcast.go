package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/srbde/hive-anther/transaction"
)

var (
	// ErrBroadcastNotSent indicates the transaction never left this process and is safe to retry.
	ErrBroadcastNotSent = errors.New("broadcast not sent")
	// ErrBroadcastOutcomeUnknown indicates the signed transaction may have been sent to at least
	// one node, so the caller must treat it as potentially included until it expires.
	ErrBroadcastOutcomeUnknown = errors.New("broadcast outcome unknown")
)

// BroadcastReceipt is returned when a node confirms a synchronous broadcast.
type BroadcastReceipt struct {
	// TxID is the local transaction id (first 20 bytes of SHA-256 of unsigned bytes, hex).
	TxID string
	// BlockNum is the block that included the transaction, when reported by the node.
	BlockNum *uint64
	// TrxNum is the index of the transaction inside that block, when reported by the node.
	TrxNum *uint64
}

// BroadcastError distinguishes pre-send failures (ErrBroadcastNotSent) from post-send
// uncertainty (ErrBroadcastOutcomeUnknown).
type BroadcastError struct {
	Kind   error
	Detail string
	Cause  error
}

func (e *BroadcastError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Kind.Error(), e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Kind.Error(), e.Detail)
}

func (e *BroadcastError) Unwrap() error {
	if e.Cause != nil {
		return e.Cause
	}
	return e.Kind
}

func (e *BroadcastError) Is(target error) bool {
	return target == e.Kind
}

// isDuplicate reports whether a node refused the transaction as one it already knows.
func isDuplicate(body map[string]any) bool {
	errJSON, _ := json.Marshal(body["error"])
	return strings.Contains(strings.ToLower(string(errJSON)), "duplicate transaction")
}

func interpretBroadcastResponse(body map[string]any, txID string) (*BroadcastReceipt, string) {
	if errVal, ok := body["error"]; ok && errVal != nil {
		errJSON, _ := json.Marshal(errVal)
		return nil, fmt.Sprintf("RPC error: %s", string(errJSON))
	}

	res, ok := body["result"].(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("result does not confirm tx %s", txID)
	}
	idStr, _ := res["id"].(string)
	expired, _ := res["expired"].(bool)
	if idStr != txID || expired {
		return nil, fmt.Sprintf("result does not confirm tx %s", txID)
	}

	receipt := &BroadcastReceipt{TxID: txID}
	if bn, ok := jsonUint64(res["block_num"]); ok {
		receipt.BlockNum = &bn
	}
	if tn, ok := jsonUint64(res["trx_num"]); ok {
		receipt.TrxNum = &tn
	}
	return receipt, ""
}

func jsonUint64(v any) (uint64, bool) {
	switch n := v.(type) {
	case float64:
		if n >= 0 {
			return uint64(n), true
		}
	case json.Number:
		if u, err := n.Int64(); err == nil && u >= 0 {
			return uint64(u), true
		}
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
	case uint64:
		return n, true
	}
	return 0, false
}

// BroadcastTransactionSynchronous broadcasts tx using condenser_api.broadcast_transaction_synchronous
// in a single pass over configured nodes (no retry rounds).
//
// Success is reported only when a node confirms this exact tx id (and expired != true), and
// the same signed payload is then relayed to a second node in the background.
//
// A "duplicate transaction" RPC error is not a confirmation, since a node also answers it for
// a transaction that is only pending. If no node confirms and one reported a duplicate, the
// id is looked up with LocateTransaction, and success is reported only if a block holds it.
//
// Pre-send failures return an error matching ErrBroadcastNotSent; every failure after the
// transaction may have left the process returns an error matching ErrBroadcastOutcomeUnknown.
func (c *Client) BroadcastTransactionSynchronous(tx *transaction.Transaction) (*BroadcastReceipt, error) {
	if len(c.Nodes) == 0 {
		return nil, &BroadcastError{Kind: ErrBroadcastNotSent, Detail: "no nodes configured"}
	}
	if tx == nil || len(tx.Signatures) == 0 {
		return nil, &BroadcastError{Kind: ErrBroadcastNotSent, Detail: "transaction is not signed"}
	}
	txID, err := tx.ID()
	if err != nil {
		return nil, &BroadcastError{Kind: ErrBroadcastNotSent, Cause: err}
	}

	payload, err := c.BuildPayload("condenser_api", "broadcast_transaction_synchronous", []any{tx.ToDict()})
	if err != nil {
		return nil, &BroadcastError{Kind: ErrBroadcastNotSent, Cause: err}
	}
	jsonPayload, err := encodeRequest(payload)
	if err != nil {
		return nil, &BroadcastError{Kind: ErrBroadcastNotSent, Cause: err}
	}

	n := len(c.Nodes)
	c.mutex.Lock()
	start := c.CurrentNodeIndex
	if start < 0 {
		start = 0
	}
	start %= n
	c.mutex.Unlock()

	lastErr := "no response"
	duplicate := false

	for i := range n {
		nodeURL := c.Nodes[(start+i)%n]
		parsedURL, err := url.Parse(nodeURL)
		if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
			lastErr = fmt.Sprintf("%s: invalid node URL", nodeURL)
			continue
		}

		req, err := http.NewRequest(http.MethodPost, parsedURL.String(), bytes.NewReader(jsonPayload))
		if err != nil {
			lastErr = fmt.Sprintf("%s: request build error: %v", nodeURL, err)
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if c.UserAgent != "" {
			req.Header.Set("User-Agent", c.UserAgent)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Sprintf("%s: request error: %v", nodeURL, err)
			continue
		}

		bodyBytes, readErr := func() ([]byte, error) {
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
			}
			return readBodyCapped(resp.Body, resp.ContentLength, c.maxResponseBytes())
		}()
		if readErr != nil {
			lastErr = fmt.Sprintf("%s: %v", nodeURL, readErr)
			continue
		}

		var body map[string]any
		if err := json.Unmarshal(bodyBytes, &body); err != nil {
			lastErr = fmt.Sprintf("%s: invalid response: %v", nodeURL, err)
			continue
		}

		receipt, failMsg := interpretBroadcastResponse(body, txID)
		if receipt != nil {
			if n > 1 {
				nextNode := c.Nodes[(start+i+1)%n]
				httpClient := c.httpClient
				ua := c.UserAgent
				relayBytes := append([]byte(nil), jsonPayload...)
				go func() {
					if relayReq, err := http.NewRequest(http.MethodPost, nextNode, bytes.NewReader(relayBytes)); err == nil {
						relayReq.Header.Set("Content-Type", "application/json")
						if ua != "" {
							relayReq.Header.Set("User-Agent", ua)
						}
						if relayResp, err := httpClient.Do(relayReq); err == nil {
							_ = relayResp.Body.Close()
						}
					}
				}()
			}
			return receipt, nil
		}

		duplicate = duplicate || isDuplicate(body)
		lastErr = fmt.Sprintf("%s: %s", nodeURL, failMsg)
	}

	if duplicate {
		location, err := c.LocateTransaction(txID)
		if err == nil {
			return &BroadcastReceipt{TxID: txID, BlockNum: &location.BlockNum, TrxNum: &location.TrxNum}, nil
		}
		lastErr = fmt.Sprintf("%s; a node reported a duplicate, but looking up %s failed: %v", lastErr, txID, err)
	}

	return nil, &BroadcastError{Kind: ErrBroadcastOutcomeUnknown, Detail: lastErr}
}

// BroadcastVote creates, signs, and broadcasts a vote transaction.
func (c *Client) BroadcastVote(voter, author, permlink string, weight int16, wif string) (any, error) {
	tx := transaction.NewTransaction(c)
	tx.AppendOp(&transaction.Vote{
		Voter:    voter,
		Author:   author,
		Permlink: permlink,
		Weight:   weight,
	})
	if err := tx.Sign(wif); err != nil {
		return nil, err
	}
	return tx.Broadcast()
}

// BroadcastTransfer creates, signs, and broadcasts a transfer transaction.
func (c *Client) BroadcastTransfer(from, to, amount, memo string, wif string) (any, error) {
	tx := transaction.NewTransaction(c)
	tx.AppendOp(&transaction.Transfer{
		From:   from,
		To:     to,
		Amount: amount,
		Memo:   memo,
	})
	if err := tx.Sign(wif); err != nil {
		return nil, err
	}
	return tx.Broadcast()
}

// BroadcastComment creates, signs, and broadcasts a comment (post or reply) transaction.
func (c *Client) BroadcastComment(author, permlink, parentAuthor, parentPermlink, title, body, jsonMetadata string, wif string) (any, error) {
	tx := transaction.NewTransaction(c)
	tx.AppendOp(&transaction.Comment{
		Author:         author,
		Permlink:       permlink,
		ParentAuthor:   parentAuthor,
		ParentPermlink: parentPermlink,
		Title:          title,
		Body:           body,
		JSONMetadata:   jsonMetadata,
	})
	if err := tx.Sign(wif); err != nil {
		return nil, err
	}
	return tx.Broadcast()
}

// BroadcastCustomJSON creates, signs, and broadcasts a custom JSON transaction using posting authority.
func (c *Client) BroadcastCustomJSON(id, jsonString string, requiredPostingAuths []string, wif string) (any, error) {
	tx := transaction.NewTransaction(c)
	tx.AppendOp(&transaction.CustomJSON{
		ID:                   id,
		JSON:                 jsonString,
		RequiredAuths:        []string{},
		RequiredPostingAuths: requiredPostingAuths,
	})
	if err := tx.Sign(wif); err != nil {
		return nil, err
	}
	return tx.Broadcast()
}
