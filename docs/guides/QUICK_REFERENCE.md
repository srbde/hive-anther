# Anther quick reference

Snippets assume `api := client.NewClient([]string{"https://api.hive.blog"}, 30)`. Full reference: [API.md](../API.md).

## Transactions

```go
tx := transaction.NewTransaction(api)
tx.AppendOp(op)
err := tx.Sign(wif)                                       // 60 second lifetime
err = tx.SignMany([]string{wif1, wif2})                   // instead of Sign, for several keys
receipt, err := api.BroadcastTransactionSynchronous(tx)   // confirmed in a block
location, err := api.LocateTransaction(receipt.TxID)      // which block holds it
```

For a transaction signed later or by several parties, use `tx.Prepare(expireIn)` and `tx.AddSignature(wif, chainID)`; see [EXAMPLES.md](EXAMPLES.md#hive-l2-held-transactions).

## Common operations

```go
&transaction.Transfer{From: "agent.smith01", To: "agent.smith02", Amount: "1.000 HIVE", Memo: "Payment"}

&transaction.Vote{Voter: "agent.smith01", Author: "agent.smith02", Permlink: "example-post", Weight: 10000}

&transaction.Comment{
	ParentPermlink: "test", // a top-level post: its category, with no parent author
	Author:         "agent.smith01",
	Permlink:       "post-permlink",
	Title:          "Post Title",
	Body:           "Post body",
	JSONMetadata:   `{"tags":["test"]}`,
}

&transaction.CustomJSON{ID: "my-app", JSON: `{"hello":"hive"}`, RequiredPostingAuths: []string{"agent.smith01"}}
```

## Client

```go
api.Call("condenser_api", "get_config", []any{})
api.GetDynamicGlobalPropertiesStruct()
api.GetAccounts([]string{"agent.smith01"})
api.GetAccountHistory("agent.smith01", -1, 10)
api.GetBlock(blockNum)
api.GetOpsInBlockRange(start, count)
api.StreamOperations(ctx, 0, client.Irreversible, []string{"transfer"})
```

## Account and wallet

```go
acc := account.NewAccount("agent.smith01", api)
acc.Refresh()
acc.VotingPower()
acc.RC()

w := wallet.NewWallet()
w.AddKey("agent.smith01", "active", wif) // roles: owner, active, posting, memo
w.Sign(tx, "agent.smith01", "active")
```

## Hive L2

```go
node, err := l2.New([]string{nodeURL}, l2ChainID, l2.Options{})
ops, err := node.Pack("agent.smith01", l2.TransferTokens("agent.smith02", "BEE", "0.001", ""))
signed, err := l2.Sign(api, "", wif, ops)
outcome, logs, err := node.Outcome(ctx, signed.ActionIDs[0], hiveBlock)
```

`l2.Succeeded` means recorded without errors, not that the change happened. Check the events, for example with `logs.Moved`.

## Common mistakes

- Treating a nil error from a broadcast or a `Succeeded` outcome as proof of the effect you wanted.
- Signing a second transaction after `ErrBroadcastOutcomeUnknown` without looking up the first.
- Writing amounts without Hive's precision: HIVE and HBD have 3 decimals, VESTS has 6.
- Using a posting key where an operation needs the active key.

## See also

- [Signing](../internals/SIGNING_IMPLEMENTATION.md)
- [Wire format](../internals/WIRE_FORMAT.md)
