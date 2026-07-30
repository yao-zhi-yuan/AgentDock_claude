# ADR 0003: Docker sandbox for tool execution

- Status: Accepted (phase 0)
- Date: 2026-07-30
- Deciders: AgentDock Verify authors
- Related: [threat-model.md](../threat-model.md), [architecture.md](../architecture.md)

## Context

The agent reads, edits, and **tests** code. The flagship tool is `repo.test`,
which runs `go test ./...` over a Git worktree using a real toolchain and real
subprocesses. This code is **untrusted** (agent-generated patches, arbitrary
test code). It must not touch the user's original repo, must not reach the
network, and must not be able to exhaust or damage the host. The plan forbids
maintaining two sandboxes (no dual wazero+Docker) and forbids an arbitrary host
shell tool.

## Decision

**Use Docker as the single sandbox for tool execution, over a disposable Git
worktree.** Enforced defaults:

- **Non-root** user inside the container.
- **Read-only rootfs**; a single **writable scratch workspace** (the worktree),
  never the user's original repo.
- **`network=none`** by default.
- Hard caps: **CPU, memory, PID count, wall-clock timeout, stdout/stderr size.**
- **Path normalization** blocking `../` and symlink escapes; env-var whitelist.
- **Destroy** tears down the container and the temporary worktree.
- Every policy denial emits an **audit event**.

Tools are contracted (name+version, input/output JSON schema, capabilities,
read-only flag, timeout, output cap, allowed paths, network flag, idempotency).
First tool set: `repo.list`, `repo.read`, `repo.search`, `repo.apply_patch`,
`repo.test`. No arbitrary host shell.

## Why Docker and not only wazero

Question §9.3 / §21.7: *why Docker rather than only wazero?* wazero executes
WebAssembly — ideal for a **pure-function** tool with no OS needs. But
`repo.test` requires a POSIX process environment: a filesystem, a Go toolchain,
and child processes, with per-process resource limits. Wasm does not provide a
general process/OS sandbox for running an arbitrary build+test today. Docker
gives exactly the process-level isolation and resource controls we need around
an arbitrary subprocess. wazero stays a **listed optional extension** for a
pure-Wasm tool demo, but it cannot be the primary or only sandbox — hence no
dual-sandbox maintenance burden in MVP.

## The security boundary (stated honestly)

Question §9.3: *what is the Docker sandbox security boundary?*

- **What it guarantees:** non-root, ro-rootfs, writable scratch only,
  `network=none`, and CPU/mem/PID/timeout/output caps, plus path/symlink escape
  prevention. This meaningfully raises the cost of accidental damage and casual
  malicious behavior in a **single-tenant** dev/CI context.
- **What it does NOT claim:** it is **not** a hardened multi-tenant boundary and
  **not** proof against a determined attacker with a kernel/container-escape
  exploit. For hostile multi-tenant workloads, microVMs (Firecracker/Kata) or
  gVisor or per-tenant hosts would be required — an explicit non-goal.

The README and threat model must repeat this: **Docker ≠ strong multi-tenant
isolation.** Overstating this would be the project's most damaging dishonesty.

## Consequences

Positive:

- Realistic, resource-bounded execution of real `go test`.
- Original repo provably untouched (digest + git status compared before/after,
  phase 4).
- One sandbox implementation to build and secure.

Negative / costs:

- Container startup adds latency per tool/run (measured, not hidden, in phase 8).
- Requires a Docker daemon on the host (`make doctor` checks this).
- Security depends on correct daemon/host configuration; residual escape risk is
  stated, not eliminated.

## Alternatives considered

- **wazero only:** cannot run `go test` / arbitrary subprocesses. Rejected as
  sole sandbox; kept as optional pure-function example.
- **Raw host processes + chroot/rlimits:** brittle, easy to get wrong, weaker
  isolation than containers. Rejected.
- **microVM (Firecracker/Kata) / gVisor:** stronger isolation, but heavier and
  beyond a single-tenant MVP's needs. Documented as the upgrade path for real
  multi-tenancy.
