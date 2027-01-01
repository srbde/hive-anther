# 🌿 Anther

**A Go SDK for the Hive blockchain and its L2 contract protocol.**

**Anther** builds, signs and broadcasts Hive transactions locally, reads and streams the chain, and works with Hive L2 tokens and NFTs, using goroutines, channels and `context.Context` the way Go programs expect.

It is meant for backend services, bots and block indexers.

---

## What is in the box

| Package       | Purpose                                                                          |
| ------------- | -------------------------------------------------------------------------------- |
| `client`      | JSON-RPC calls with node failover and retries, block and operation streams        |
| `transaction` | Operations, local serialization, signing, multi-signature and held transactions   |
| `l2`          | Hive L2 contract-protocol nodes: token and NFT actions, signing, outcomes, tables |
| `account`     | Account data, voting power, Resource Credits, follow and mute                     |
| `wallet`      | In-memory keys by account and role                                                |
| `memo`        | Encrypted memos                                                                   |
| `quorum`      | Reads that several Hive nodes must agree on                                       |
| `haf`         | HAF REST lookups                                                                  |

- **Local serialization and signing.** Operations are encoded to Hive's wire bytes and signed in your process, with canonical secp256k1 signatures. No node sees a private key. Signing uses [Decred's secp256k1](https://github.com/decred/dcrd/tree/master/dcrec/secp256k1); that module and `golang.org/x/crypto` are the only dependencies.
- **Streams.** `StreamBlocks` and `StreamOperations` deliver head or irreversible data over Go channels.
- **Encrypted memos.** secp256k1 ECDH, SHA-512 key derivation and AES-256-CBC. A memo is encrypted only if it starts with `#`.

Full reference: [docs/API.md](docs/API.md). More snippets: [docs/guides/EXAMPLES.md](docs/guides/EXAMPLES.md). Open work: [ROADMAP.md](ROADMAP.md).

---

## 🚀 Quick Start

Requires Go >= 1.26.3.

```bash
go get github.com/srbde/hive-anther
```

The examples use the test accounts `agent.smith01` and `agent.smith02`. Put your own account names and keys in their place.

### Read account data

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
		log.Fatalf("failed to fetch account: %v", err)
	}

	fmt.Printf("Account:      %s\n", acc.Name)
	fmt.Printf("HIVE Balance: %v\n", acc.Data["balance"])
	fmt.Printf("HBD Balance:  %v\n", acc.Data["hbd_balance"])
}
```

### Sign and broadcast a transaction

```go
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/transaction"
)

func main() {
	api := client.NewClient([]string{"https://api.hive.blog"}, 30)
	tx := transaction.NewTransaction(api)

	tx.AppendOp(&transaction.Transfer{
		From:   "agent.smith01",
		To:     "agent.smith02",
		Amount: "0.001 HIVE",
		Memo:   "Sent with Anther 🌿",
	})

	// Signed locally; the key never leaves this process.
	if err := tx.Sign(os.Getenv("ACTIVE_WIF")); err != nil {
		log.Fatalf("failed to sign transaction: %v", err)
	}

	receipt, err := api.BroadcastTransactionSynchronous(tx)
	if err != nil {
		// errors.Is(err, client.ErrBroadcastOutcomeUnknown) means it may still be
		// included: look it up with api.LocateTransaction before paying again.
		log.Fatalf("failed to broadcast: %v", err)
	}
	fmt.Printf("Transaction %s confirmed\n", receipt.TxID)
}
```

### Hive L2: tokens and NFTs

The `l2` package talks to Hive L2 contract-protocol nodes. Nothing is defaulted: you name the node URLs and the L2 chain id. A send goes in four steps:

1. Build actions (`TransferTokens`, `IssueTokens`, `IssueNFTs`, `TransferNFTs`, ...).
2. `Pack` them into `custom_json` operations for the signing account.
3. `Sign` up to five operations into one Hive transaction, and broadcast it.
4. Ask the L2 node for the `Outcome` of each action id.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/l2"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	hive := client.NewClient([]string{"https://api.hive.blog"}, 30)
	node, err := l2.New([]string{os.Getenv("L2_NODE_URL")}, os.Getenv("L2_CHAIN_ID"), l2.Options{})
	if err != nil {
		log.Fatal(err)
	}
	if err := node.CheckChain(ctx); err != nil {
		log.Fatal(err)
	}

	ops, err := node.Pack("agent.smith01",
		l2.TransferTokens("agent.smith02", "BEE", "0.001", "Sent with Anther"))
	if err != nil {
		log.Fatal(err)
	}

	// An empty Hive chain id means mainnet.
	signed, err := l2.Sign(hive, "", os.Getenv("ACTIVE_WIF"), ops)
	if err != nil {
		log.Fatal(err)
	}
	// In a real service, store signed here: resending it cannot apply it twice.

	receipt, err := hive.BroadcastTransactionSynchronous(signed.Transaction)
	if err != nil {
		log.Fatalf("broadcast of %s: %v", signed.HiveTxID, err)
	}
	if receipt.BlockNum == nil {
		log.Fatalf("no block number for %s; see LocateTransaction", signed.HiveTxID)
	}

	for {
		outcome, logs, err := node.Outcome(ctx, signed.ActionIDs[0], *receipt.BlockNum)
		if err != nil {
			log.Fatal(err)
		}
		switch outcome {
		case l2.Pending:
			select {
			case <-time.After(3 * time.Second):
				continue
			case <-ctx.Done():
				log.Fatalf("still pending: %s", signed.ActionIDs[0])
			}
		case l2.Succeeded:
			// No errors is not proof: look for the change you asked for.
			if !logs.Moved("agent.smith01", "agent.smith02", "BEE", "0.001") {
				log.Fatal("recorded without errors, but nothing moved")
			}
			fmt.Println("moved")
		default:
			log.Fatalf("%s: %v", outcome, logs.Errors)
		}
		return
	}
}
```

Read the outcomes with care:

| Outcome     | Meaning                                                                                              |
| ----------- | ---------------------------------------------------------------------------------------------------- |
| `Pending`   | The node may not have processed the Hive block yet. Ask again.                                       |
| `Succeeded` | Recorded without errors. **It may not have happened**: a contract can skip all or part of an action. |
| `Failed`    | Recorded with errors. Some events may still have happened.                                           |
| `Missing`   | The node is past the Hive block and has no record. Final only once that block is irreversible.       |

- **Several signers:** `l2.SignMany` signs one transaction with several keys. The operations succeed or fail together on Hive, but the L2 node runs each action on its own.
- **Signing in turns:** `l2.Prepare` makes an unsigned held transaction, each party checks it with `l2.Operations` and calls `AddSignature`, and anyone broadcasts it. A signed copy cannot be cancelled except by changing the key, so treat it as a secret. See [the guide](docs/guides/EXAMPLES.md#hive-l2-held-transactions).
- **Tables:** `Find`, `FindOne` and `FindAll` read contract tables.

### Stream operations

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/srbde/hive-anther/client"
)

func main() {
	api := client.NewClient([]string{"https://api.hive.blog"}, 30)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Irreversible transfer operations, from the current block.
	ops, errs := api.StreamOperations(ctx, 0, client.Irreversible, []string{"transfer"})

	// Errors must be drained too, or the stream stalls.
	go func() {
		for err := range errs {
			log.Printf("stream error: %v", err)
		}
	}()

	// Both channels close when ctx is done.
	for op := range ops {
		fmt.Printf("Transfer [Block %d]: %v\n", op.Block, op.Op[1])
	}
}
```

---

## 🛠️ Building and Testing

Anther uses standard Go tooling alongside a structured Makefile.

```bash
# Auto-format codebase
make fmt

# Run all tests with the race detector
make test

# Compile all modules
make build
```

---

## 🌐 Built by SRBDE

Anther is developed and maintained by [SRBDE](https://ecoinstats.net). Sister Hive SDKs: [Pollen](https://github.com/srbde/hive-pollen) (TypeScript), [Xylem](https://github.com/srbde/hive-xylem) (Rust) and [Nectar](https://github.com/srbde/hive-nectar) (Python).

---

## 🤝 Contributing

Audits, forks, and pull requests are welcome. **Anther** is built to last for the decade, not the quarter. If you find a security issue, please open a private advisory rather than a public issue.
