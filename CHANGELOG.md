# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-12-31

First public release, built for the virtax holiday hackathon.

### Added

- Fail-closed kernel WireGuard link between two virtax clusters across clouds and NAT (`link/`, `causeway up`).
- `causewayd` daemon with event-driven cross-cluster name sync from virtax `Cluster/Events`, peer sync over `wg0:7453`, and an authoritative `.causeway` DNS server on `:5353`.
- `causeway-relay`, a blind UDP forwarder for WireGuard packets that holds no keys.
- Automatic path failover to the relay and failback to the direct path, with `causeway path` controls.
- `causeway status` and `causeway status --json`.
- `causeway move`: stateful cross-cloud move of a running microVM with a virtax rollback Point, SHA-256 verified resumable transfer, and roaming `<name>.causeway` DNS.
- Embedded read-only live dashboard on `127.0.0.1:7456`, redesigned with a persistent light/dark theme and cluster country and provider marks.
- Idempotent installer `scripts/install.sh` and example configuration.
- End-to-end gate scripts (`gate/`), demo runbook and narration script (`demo/`), and measured results from live runs between GCP Belgium and boxd Frankfurt (`docs/results/`), including the 31 December re-record.
- GitHub Actions CI running `gofmt`, `go vet`, `go build` and `go test` for `causewayd` and `relay`.

### Fixed

- `go vet` warning for a `%s` verb applied to the numeric event cursor in `causewayd/main.go`.
