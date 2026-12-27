# Standalone SDK consumer

A separate Go module (`go.mod` here, `replace` to `../../sdk/go`) proving
`sdk/go` is usable outside the root module — the "second implementation"
shape MCSP v0.2 wants before a v1 freeze.

```bash
go run . --ingest ws://127.0.0.1:8787/v1/ingest   # token from $MUDCAST_TOKEN
go test ./...                                     # fake hub, both auth transports
```

`main.go` dials with no auth or a Bearer token. `consumer_test.go` dials a
synthetic fake hub three ways: Bearer over WebSocket, Ed25519 attestation
in `hello` over WebSocket, and Bearer+attestation on `POST /v1/ingest/batch`.
The fake hub records credentials without verifying signatures.
