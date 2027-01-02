# Transaction signing

Anther serializes and signs transactions locally. No node is asked to serialize and no key leaves the process.

## Steps (`transaction.Transaction.SignWithChainID`)

1. **Reference block and expiration.** If either is unset, it is fetched through the API. `Sign` gives a 60 second lifetime; `Prepare` gives up to 24 hours less a minute.
2. **Serialize.** `tx.Bytes()` writes `ref_block_num`, `ref_block_prefix`, `expiration`, the operations and an empty extensions list. See [WIRE_FORMAT.md](WIRE_FORMAT.md).
3. **Digest.** `SHA-256(chain_id || tx bytes)`. Hive mainnet's chain id is `crypto.HiveChainID`.
4. **Sign.** `crypto.SignTransactionBytesWithChainID` produces a 65 byte compact secp256k1 signature, hex encoded. See [CANONICAL_SIGNATURES.md](CANONICAL_SIGNATURES.md).

The transaction id is the first 20 bytes of `SHA-256(tx bytes)`. It does not cover the chain id or the signatures.

## Several signatures

`SignMany` appends one signature per key, over the same digest. `AddSignature` adds to a prepared transaction without fetching or changing anything, and refuses a key that has already signed. `Signers` recovers the public keys, and `VerifyAuthority` checks them against an authority's key weights (account auths are not followed).
