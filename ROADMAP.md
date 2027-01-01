# Anther roadmap

What is open. Finished work is in the git history and [docs/API.md](docs/API.md).

## Gaps

| Gap | Where | Notes |
|---|---|---|
| `Outcome` can report a false `Missing` | `l2.Client.Outcome` | Status and lookup can fail over to different nodes. Give the client one node, and check `Missing` again before acting on it |
| `quorum` requests lack the client's request escaping | `quorum/quorum.go` | A read parameter holding `<`, `>`, `&` or control characters reaches hived altered |
| hived's parser behaviour is unverified against its pinned `fc` | `client/encode.go` | Read from an `fc` mirror |
| A held transaction needing extra signatures can outgrow the size limit | `l2/held.go` | Passes `Prepare`, refused at broadcast |
| `json.Marshal` of a transaction handles only `transfer` and `custom_json` | `transaction/json.go` | Other operations return an error; needs a release note |
| Older lint findings | `client`, `haf`, `quorum`, `account`, `crypto`, `transaction` tests | Unchecked `Body.Close` and `staticcheck` warnings |

## Not yet tried live

- A lost broadcast reply, and failover between Hive nodes during a broadcast.
- Held transaction JSON passed between separate people or machines.

## Not yet verified

- `go test -race` for `account`: Windows Defender quarantined the test binary.

## Ideas

- A `resourcemanager.subscribe` builder.
- Market helpers. `nftmarket.buy` can fill nothing or part without an error, so require `expPrice`.
- Opt-in network constants, with no default chain id or node URL.
- Reject `[]` payloads under test, and unpaired UTF-16 surrogates in contract and action names.
