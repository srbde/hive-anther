# Anther usage examples

The examples use the test accounts `agent.smith01` and `agent.smith02`. Put your own account names and keys in their place. Keep keys in the environment or a secret store, never in source or version control.

## Runnable programs

Run these from the repository root.

| Command                          | What it does                                                   | Needs         |
| -------------------------------- | -------------------------------------------------------------- | ------------- |
| `go run .`                       | Tour: chain status, a block, an account, memos, serialization  | Nothing       |
| `go run ./examples/advanced-api` | Config, account history, voting power and Resource Credits     | Nothing       |
| `go run ./examples/block-range`  | Fetches a range of blocks                                      | Nothing       |
| `go run ./examples/comment-feed` | Streams new posts and comments                                 | Nothing       |
| `go run ./examples/memo-demo`    | Encrypts and decrypts a memo with sample keys                  | Nothing       |
| `go run ./examples/verify-keys`  | Finds the account for a key and lists its public keys          | `ACTIVE_WIF`  |
| `go run ./examples/send`         | **Broadcasts** 0.001 HIVE from `agent.smith01` to `agent.smith02` | `ACTIVE_WIF`  |
| `go run ./examples/vote-bot`     | **Broadcasts** votes that copy another account's votes         | `POSTING_KEY` |

`vote-bot` also reads `BOT_USER`, `FOLLOW_USER` and `VOTE_WEIGHT`.

## Accounts

```go
package main

import (
	"fmt"
	"log"

	"github.com/srbde/hive-anther/account"
	"github.com/srbde/hive-anther/client"
)

func main() {
	api := client.NewClient([]string{"https://api.hive.blog"}, 30)

	acc := account.NewAccount("agent.smith01", api)
	if err := acc.Refresh(); err != nil {
		log.Fatal(err)
	}

	vp, err := acc.VotingPower() // percent
	if err != nil {
		log.Fatal(err)
	}
	rc, err := acc.RC() // percent
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("voting power %.2f%%, RC %.2f%%\n", vp, rc)
}
```

## Transfer, signed with a wallet

```go
package main

import (
	"log"
	"os"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/transaction"
	"github.com/srbde/hive-anther/wallet"
)

func main() {
	api := client.NewClient([]string{"https://api.hive.blog"}, 30)

	tx := transaction.NewTransaction(api)
	tx.AppendOp(&transaction.Transfer{
		From:   "agent.smith01",
		To:     "agent.smith02",
		Amount: "0.001 HIVE",
		Memo:   "Payment",
	})

	w := wallet.NewWallet()
	if err := w.AddKey("agent.smith01", "active", os.Getenv("ACTIVE_WIF")); err != nil {
		log.Fatal(err)
	}
	if err := w.Sign(tx, "agent.smith01", "active"); err != nil {
		log.Fatal(err)
	}

	receipt, err := api.BroadcastTransactionSynchronous(tx)
	if err != nil {
		log.Fatal(err)
	}
	log.Println(receipt.TxID)
}
```

## Vote

Weight is in basis points: 10000 is a 100% upvote.

```go
package main

import (
	"log"
	"os"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/transaction"
)

func main() {
	api := client.NewClient([]string{"https://api.hive.blog"}, 30)

	tx := transaction.NewTransaction(api)
	tx.AppendOp(&transaction.Vote{
		Voter:    "agent.smith01",
		Author:   "agent.smith02",
		Permlink: "example-post",
		Weight:   10000,
	})
	if err := tx.Sign(os.Getenv("POSTING_KEY")); err != nil {
		log.Fatal(err)
	}
	if _, err := api.BroadcastTransactionSynchronous(tx); err != nil {
		log.Fatal(err)
	}
}
```

## Follow

`Follow`, `Unfollow` and `Ignore` return an unsigned transaction.

```go
package main

import (
	"log"
	"os"

	"github.com/srbde/hive-anther/account"
	"github.com/srbde/hive-anther/client"
)

func main() {
	api := client.NewClient([]string{"https://api.hive.blog"}, 30)

	tx, err := account.NewAccount("agent.smith01", api).Follow("agent.smith02")
	if err != nil {
		log.Fatal(err)
	}
	if err := tx.Sign(os.Getenv("POSTING_KEY")); err != nil {
		log.Fatal(err)
	}
	if _, err := api.BroadcastTransactionSynchronous(tx); err != nil {
		log.Fatal(err)
	}
}
```

## Hive L2: several signers

Here `agent.smith01` and `agent.smith02` each send tokens in one Hive transaction. `SignMany` takes the keys for every authority the operations name. See the [README](../../README.md#hive-l2-tokens-and-nfts) for a single sender and for reading outcomes.

```go
package main

import (
	"log"
	"os"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/l2"
)

func main() {
	hive := client.NewClient([]string{"https://api.hive.blog"}, 30)
	node, err := l2.New([]string{os.Getenv("L2_NODE_URL")}, os.Getenv("L2_CHAIN_ID"), l2.Options{})
	if err != nil {
		log.Fatal(err)
	}

	first, err := node.Pack("agent.smith01", l2.TransferTokens("agent.smith02", "BEE", "0.001", ""))
	if err != nil {
		log.Fatal(err)
	}
	second, err := node.Pack("agent.smith02", l2.TransferTokens("agent.smith01", "BEE", "0.001", ""))
	if err != nil {
		log.Fatal(err)
	}

	signed, err := l2.SignMany(hive, "",
		[]string{os.Getenv("SMITH01_ACTIVE_WIF"), os.Getenv("SMITH02_ACTIVE_WIF")},
		append(first, second...))
	if err != nil {
		log.Fatal(err)
	}

	if _, err := hive.BroadcastTransactionSynchronous(signed.Transaction); err != nil {
		log.Fatal(err)
	}
	log.Println(signed.ActionIDs)
}
```

The operations succeed or fail together on Hive. The L2 node runs each action on its own, so check every action's outcome.

## Hive L2: held transactions

Use this when the keys are held by different parties. One party prepares and signs, passes the transaction on as JSON, and the next reviews it and signs.

```go
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/l2"
	"github.com/srbde/hive-anther/transaction"
)

// propose runs on agent.smith01's side.
func propose(hive *client.Client, ops []l2.Operation) ([]byte, error) {
	tx, err := l2.Prepare(hive, time.Hour, ops)
	if err != nil {
		return nil, err
	}
	if err := tx.AddSignature(os.Getenv("SMITH01_ACTIVE_WIF"), crypto.HiveChainID); err != nil {
		return nil, err
	}
	return json.Marshal(tx)
}

// countersign runs on agent.smith02's side. The L2 chain id comes from their own settings.
func countersign(data []byte) (*transaction.Transaction, error) {
	tx := new(transaction.Transaction)
	if err := json.Unmarshal(data, tx); err != nil {
		return nil, err
	}
	ops, err := l2.Operations(tx, os.Getenv("L2_CHAIN_ID"))
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		// Review this before signing: one signature approves all of it.
		fmt.Println(op.CustomJSON.RequiredAuths, op.CustomJSON.JSON)
	}
	if err := tx.AddSignature(os.Getenv("SMITH02_ACTIVE_WIF"), crypto.HiveChainID); err != nil {
		return nil, err
	}
	return tx, nil
}

func main() {
	hive := client.NewClient([]string{"https://api.hive.blog"}, 30)
	node, err := l2.New([]string{os.Getenv("L2_NODE_URL")}, os.Getenv("L2_CHAIN_ID"), l2.Options{})
	if err != nil {
		log.Fatal(err)
	}
	first, err := node.Pack("agent.smith01", l2.TransferTokens("agent.smith02", "BEE", "0.001", ""))
	if err != nil {
		log.Fatal(err)
	}
	second, err := node.Pack("agent.smith02", l2.TransferTokens("agent.smith01", "BEE", "0.001", ""))
	if err != nil {
		log.Fatal(err)
	}

	data, err := propose(hive, append(first, second...))
	if err != nil {
		log.Fatal(err)
	}
	tx, err := countersign(data)
	if err != nil {
		log.Fatal(err)
	}
	// A transaction loaded from JSON has no API client, so broadcast through one.
	if _, err := hive.BroadcastTransactionSynchronous(tx); err != nil {
		log.Fatal(err)
	}
}
```

A signed copy cannot be cancelled except by changing the signing key, so treat it as a secret.

## Catching up on many blocks

`GetOpsInBlockRange` fetches up to 1000 blocks' operations, 20 requests at a time, and returns them in block order. Use it to clear a backlog before switching to `StreamOperations`. In one run against public nodes on 2026-07-13, 200 blocks (7,236 operations) took 55.7s one block at a time and 9.4s this way.

```go
ops, err := api.GetOpsInBlockRange(from, 1000)
if err != nil {
	return err
}
```

## Errors

- `wallet.AddKey` returns `*exceptions.InvalidKeyFormatError` for a malformed WIF, and `wallet.Sign` returns `*exceptions.MissingKeyError` for a key that was never added.
- `BroadcastTransactionSynchronous` errors match one of two values with `errors.Is`:
  - `client.ErrBroadcastNotSent`: nothing left your process, so it is safe to retry.
  - `client.ErrBroadcastOutcomeUnknown`: it may still be included until it expires. Look it up with `LocateTransaction` before signing a replacement.

## Nodes

Pass several nodes for failover:

```go
api := client.NewClient([]string{"https://api.hive.blog", "https://api.syncad.com"}, 30)
```
