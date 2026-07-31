# Security Policy

## Scope and threat model

AgentDock Verify runs untrusted, model-generated code inside a disposable Docker
sandbox. The full threat model — assets, trust boundaries, attack surface, and
which controls are implemented vs unresolved — is in
[docs/threat-model.md](docs/threat-model.md). Read it before relying on the
sandbox for anything hostile.

**Important honesty statement:** the Docker sandbox is a *strong isolation
default, not a hardened multi-tenant boundary*. Non-root, read-only rootfs,
dropped capabilities, `no-new-privileges`, `network=none`, and CPU/memory/PID
limits raise the bar substantially, but a kernel or container-escape exploit is
NOT fully mitigated. Do not run untrusted code from mutually hostile tenants on
shared hosts without additional isolation (gVisor/Kata/VMs).

## What the harness protects

- Path traversal / absolute paths / symlink escape are rejected before any tool
  touches the filesystem (`internal/policy`).
- Every policy denial produces an audit event (`internal/audit`).
- Secrets (API keys, DB DSNs, bearer tokens, home paths) are redacted before
  reaching a trace/span (`internal/telemetry`).
- Recorded cassettes contain only normalized events and are scanned for
  credential-shaped strings in CI.
- A stale worker (whose lease was taken over) is fenced out of the event store.

## Reporting a vulnerability

This is a demonstration project without a production deployment. If you find a
security issue in the code, please open an issue describing the problem and a
reproduction. Do not include real credentials or private data in the report.

## Handling secrets

- Never commit real credentials. `.env.example` documents required keys with
  placeholder values only.
- Model credentials are only needed for the optional, manual Live model
  verification (§14.5) and must be supplied via the environment, never pasted
  into code, cassettes, chat, or `.env.example`.
