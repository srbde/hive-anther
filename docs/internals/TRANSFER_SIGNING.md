# Transfer signing

A transfer needs the sender's active key.

```go
tx := transaction.NewTransaction(api)
tx.AppendOp(&transaction.Transfer{
	From:   "agent.smith01",
	To:     "agent.smith02",
	Amount: "0.001 HIVE",
	Memo:   "Payment",
})
if err := tx.Sign(wif); err != nil {
	return err
}
receipt, err := api.BroadcastTransactionSynchronous(tx)
```

- Amounts are strings with an asset symbol, `HIVE` or `HBD`, with at most 3 decimals.
- The memo is public unless encrypted with the `memo` package.
- Transfers cost Resource Credits, not a fee.

A complete program is in [examples/send](../../examples/send/main.go). See [SIGNING_IMPLEMENTATION.md](SIGNING_IMPLEMENTATION.md) for how signing works.
