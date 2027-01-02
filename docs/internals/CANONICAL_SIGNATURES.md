# Canonical signatures

A Hive signature is 65 bytes: one recovery byte, then `r` and `s`, 32 bytes each.

## Rule

Hive accepts a signature only if both `r` and `s` have the top bit clear and no redundant leading zero byte. `crypto.IsCanonicalSignature` checks this. It is stricter than the common "low `s`" rule (`s <= N/2`), which alone is not enough.

## How Anther meets it

`crypto` computes the signature with an RFC 6979 nonce, using Decred's secp256k1 arithmetic. If `s > N/2` it is replaced by `N - s`. If the result is still not canonical, it signs again with extra nonce data, so signing stays deterministic.

## Recovery byte

The byte is `27 + 4 + recovery_id`, so 31 to 34 (the 4 marks a compressed public key).

- Bit 0 of `recovery_id` is the parity of the nonce point's `y`. Negating `s` flips it.
- Bit 1 is set if the point's `x` was at least the curve order.

The recovery byte lets Hive, and `crypto.RecoverKeyFromSignature`, work out the signing public key from the signature and the digest.
