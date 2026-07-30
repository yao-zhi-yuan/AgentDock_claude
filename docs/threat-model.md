# Threat model

Status: **frozen in phase 0**, expanded in phase 8. Phase 0 fixes the assets,
trust boundaries, attack surface, and the honest statement of what is and is not
controlled. No security code exists yet in phase 0; the negative security tests
land in phase 4 (sandbox) and phase 7 (fault/replay).

This document deliberately states residual risk plainly. Overclaiming security
would be worse than the risk itself.

## Assets to protect

1. The user's **original repository** — must be **zero-modified** by any run.
2. **Host filesystem** outside the disposable workspace.
3. **Credentials** — model API keys, database passwords, environment secrets.
4. **Integrity of verification evidence** — a "pass" must be real.
5. **Event-log integrity** — no stale or forged writes.
6. **Host availability** — a run must not exhaust host CPU/memory/PIDs/disk.

## Trust boundaries

```text
┌────────────────────────────────────────────────────────────┐
│ Host (trusted): controller, worker, PostgreSQL, artifacts   │
│                                                            │ │
│   ┌──────────────────────────────────────────────────┐   │ │
│   │ Sandbox (UNTRUSTED code executes here)            │   │ │
│   │  - agent-produced patches                         │   │ │
│   │  - `go test` and other tool subprocesses          │   │ │
│   │  network=none · non-root · ro-rootfs · rw scratch │   │ │
│   └──────────────────────────────────────────────────┘   │ │
│                                                            │ │
│   Model provider (external, semi-trusted): reached only    │ │
│   from the host reasoner adapter, never from the sandbox   │ │
└────────────────────────────────────────────────────────────┘
```

The key boundary: **code the agent generates or runs is untrusted and executes
only inside the sandbox.** The sandbox has no network and cannot reach the model
provider or the database.

## Attack surface and controls

| Threat | Vector | Control (phase) | Residual risk |
|---|---|---|---|
| **Tool injection** | Agent invokes an unlisted/dangerous tool or bad args | Tool Contract + JSON-schema validation; no arbitrary host shell (p4) | A contracted tool with a logic bug |
| **Prompt injection** | Repo content steers the agent to misbehave | Deterministic verifiers gate success; diff-scope limits writes; sandbox has no network (p4/p6) | Agent wastes budget; cannot exfiltrate (no egress) |
| **Path escape** | `../`, absolute paths, symlink escape out of workspace | Path normalization + symlink-escape checks; writable scratch only (p4) | Undiscovered normalization edge case |
| **Container escape** | Kernel/runtime exploit to break out of Docker | Non-root, ro-rootfs, dropped caps, resource caps (p4) | **Not fully mitigated** — see honest limits below |
| **Credential leak** | Secrets end up in events/traces/cassettes | No secrets in payloads; trace/cassette scrubbing + scan (p2/p7) | Misconfigured custom tool logging a secret |
| **Replay data leak** | Cassette contains private data | Redaction rules + credential scan before commit (p7) | Incomplete redaction of novel data shapes |
| **Denial of service** | Fork bomb, CPU/mem hog, huge output, infinite repair | PID/CPU/mem/timeout/output caps; repair ≤ 3 rounds; DB pool limits (p4/p6) | Host-level contention under many parallel runs |
| **Stale/forged writes** | Old worker or agent forges events | Fencing token + `(run_id,seq)` unique + CAS; only Verifier emits verdicts (p2/p3/p6) | Bugs in the guard/reducer (covered by tests) |
| **Original-repo mutation** | Run writes into the source repo | All work in a disposable Git worktree; digest+status compared before/after (p4) | n/a if worktree isolation holds (tested) |

## Honest limits (do not overclaim)

- **Docker is not a hardened multi-tenant boundary.** The sandbox raises the bar
  against accidental damage and casual misbehavior in a single-tenant dev/CI
  context. It does **not** claim to contain a determined attacker with a working
  kernel or container-escape exploit. For hostile multi-tenant workloads you
  would need microVMs (Firecracker/Kata/gVisor) or per-tenant hosts — an
  explicit non-goal here.
- **No egress firewall / credential proxy.** MVP relies on `network=none` inside
  the sandbox rather than a policy-enforced egress proxy. That is sufficient
  because the sandbox never needs the network; it is not a general egress
  control.
- **No multi-tenancy or authn.** There is no tenant isolation, RBAC, or identity
  layer. Single-operator assumption.
- **LLM-as-judge is non-blocking only.** Success is decided by deterministic
  oracles; any model-based check is advisory and can never gate a run.

## Why these choices are safe *enough* for the stated scope

The stated scope is a single-operator, single-tenant demonstration runtime whose
untrusted input is (a) agent-generated patches and (b) a known example repo,
executed with no network and no host write access outside a disposable worktree.
Under that scope, the dominant risks are accidental host damage, repo mutation,
credential leakage into logs, and forged progress/verification — all of which
have concrete, tested controls above. Container-escape and multi-tenant
isolation are out of scope and are stated as residual risk rather than papered
over.

## Verification of these claims

Security claims are backed by negative tests, not prose:

- Phase 4: `../` escape denied, absolute-path host access denied, symlink escape
  denied, network request fails, timeout kills the process, fork bomb hits PID
  cap, oversized output truncated + audited, container user is non-root, rootfs
  read-only, workspace writable, destroy cleans up, original repo digest + git
  status unchanged.
- Phase 7: cassette credential scan, trace scrubbing, fault behavior bounded.

Every policy denial emits an **audit event**; "we blocked it" is itself
evidence in the log.
