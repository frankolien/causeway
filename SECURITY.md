# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| 0.1.x | yes |

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it privately to the maintainer through GitHub, using the private vulnerability reporting feature on [github.com/frankolien/causeway](https://github.com/frankolien/causeway) if it is enabled, or by contacting the repository owner directly. Include the affected component, steps to reproduce, and the impact you observed.

## Security notes

- WireGuard private keys live in `/etc/wireguard/causeway.key` and the virtax API key is read from the file named by `VIRTAX_API_KEY_FILE`. Keep both readable by root only and out of version control.
- The `wg0:7453` sync endpoint is reachable only over the WireGuard tunnel and is restricted by nftables source-IP filtering and WireGuard peer identity. It does not use per-cluster tokens or mTLS yet.
- The dashboard listens on `127.0.0.1:7456` by default. Reach it through an SSH tunnel rather than exposing it publicly.
- `causeway-relay` forwards WireGuard ciphertext only. It does not hold private keys and cannot decrypt traffic.
