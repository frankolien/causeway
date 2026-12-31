# Contributing

Thanks for your interest in Causeway.

## Development

Requirements: Go 1.24 or newer (see `relay/go.mod` and `causewayd/go.mod`). Running the full system needs two Linux hosts with virtax, kernel WireGuard, nftables and KVM.

```bash
cd causewayd && go build ./... && go vet ./... && go test ./...
cd ../relay && go build ./... && go vet ./... && go test ./...
```

Run `gofmt -l causewayd relay` and make sure it prints nothing.

## Changes

- Keep changes focused and describe what changed and why.
- Use [Conventional Commits](https://www.conventionalcommits.org/) for commit subjects, for example `feat(path): ...` or `fix(dns): ...`.
- Update `README.md` and `CHANGELOG.md` when behaviour changes.
- Never commit private keys, API keys or tokens. Use `causeway.conf.example` as the template for configuration.

## Reporting problems

Open an issue with the command you ran, the output of `causeway status`, and the host kernel and virtax versions. For security issues, see [SECURITY.md](SECURITY.md).
