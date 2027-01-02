# Wire format

Hive signs a binary encoding of the transaction. Anther builds it locally in `transaction` and `types`.

## Transaction

| Field              | Encoding                                  |
| ------------------ | ----------------------------------------- |
| `ref_block_num`    | uint16, little-endian                     |
| `ref_block_prefix` | uint32, little-endian                     |
| `expiration`       | uint32 Unix seconds, little-endian        |
| operations         | varint count, then each operation         |
| extensions         | `0x00`                                    |

An operation is its varint id followed by its fields. A string is a varint length followed by its bytes.

## Amounts

Hive kept Steem's asset names on the wire, so `HIVE` is written as `STEEM` and `HBD` as `SBD`. Write `HIVE` and `HBD` in your code; the conversion is automatic. `VESTS` is unchanged.

| Asset | Wire name | Decimals |
| ----- | --------- | -------- |
| HIVE  | STEEM     | 3        |
| HBD   | SBD       | 3        |
| VESTS | VESTS     | 6        |

An amount is 16 bytes. `0.001 HIVE` is:

```text
01 00 00 00 00 00 00 00   amount in base units, int64 little-endian
03                        decimals
53 54 45 45 4d 00 00      "STEEM", padded to 7 bytes
```

## Transfer

Operation id 2, then `from`, `to`, the amount and the memo. From `agent.smith01` to `agent.smith02`, `0.001 HIVE`, empty memo:

```text
02
0d 61 67 65 6e 74 2e 73 6d 69 74 68 30 31   "agent.smith01"
0d 61 67 65 6e 74 2e 73 6d 69 74 68 30 32   "agent.smith02"
01 00 00 00 00 00 00 00 03 53 54 45 45 4d 00 00
00                                          memo
```
