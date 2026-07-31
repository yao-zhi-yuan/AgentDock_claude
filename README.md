# AgentDock Verify

> A safe, recoverable, verifiable, and replayable **managed runtime** for Eino coding agents.

AgentDock Verify wraps an LLM coding agent in a production-minded control plane:
every run is persisted as an event log, survives worker crashes, executes tool
calls inside disposable Docker sandboxes, and is only allowed to succeed when
**deterministic verifiers** — not the agent's own claim — say it did.

This is an interview-grade MVP built to demonstrate production design thinking
and engineering evidence. It does **not** claim real multi-tenancy or
large-scale production readiness. Read [Consistency semantics](#consistency-semantics)
and [Security boundary](#security-boundary) before drawing conclusions.

---

## The problem it solves

An LLM coding agent that "says it fixed the bug" is not trustworthy on its own:

- It can crash mid-task and lose all state.
- Two workers can pick up the same task and both push changes.
- It can read or write anywhere on the host filesystem.
- It can pass one unit test while silently violating the architecture.
- It can claim success with no reproducible evidence.
- You cannot replay what it did after the fact.

AgentDock Verify turns "the agent claims completion" into "deterministic
evidence proves completion, and the whole run is durable, isolated, and
replayable."

## The problem it does NOT solve

- Multi-agent collaboration, DAG editors, or workflow marketplaces.
- A web console, Kubernetes operator, or service mesh.
- Multi-tenancy, full identity/authn, credential proxying, or egress policy.
- Strong container-based security isolation equivalent to a hardened
  multi-tenant sandbox (see [Security boundary](#security-boundary)).
- `exactly-once` execution (see [Consistency semantics](#consistency-semantics)).
- Arbitrary languages or arbitrary agent frameworks. First target: a Go repo,
  driven through Eino.

## Where Eino stops and this runtime starts

Eino is the agent/model library. AgentDock Verify is the managed runtime around
it. The boundary is strict and one-directional:

| Eino owns | AgentDock Verify owns |
|---|---|
| ChatModel, Message, Tool Calling | Managed Run lifecycle (Run/Stage/Attempt) |
| Streaming, token usage | Event log persistence (PostgreSQL) |
| Agent-internal event adaptation | Worker Lease, Fencing Token, crash takeover |
| | Pause / Resume / Cancel |
| | Tool Contract, Docker Sandbox, Policy |
| | Verifier, bounded Repair |
| | Fault injection, Trace, Replay, Audit |

Eino is confined to an **adapter package** (`internal/reasoner/eino`) — the only
package that imports Eino. The controller never imports Eino's types, so Eino is
replaceable by `FakeReasoner` or `ReplayReasoner` with no controller changes
(`go list -deps` confirms the boundary). Full rationale:
[docs/adr/0004-eino-boundary.md](docs/adr/0004-eino-boundary.md).

## Consistency semantics

AgentDock Verify **does not claim `exactly-once`.** The honest formula is:

```text
at-least-once execution
  + idempotent action (stable action_id)
  + fencing token (monotonic, per-lease)
= effectively-once for scoped idempotent actions
```

Every external action writes `ActionPlanned` (with a stable `action_id`) before
executing, then `ActionCompleted` / `ActionFailed` after. Recovery replays the
log and uses the receipt to avoid duplicating side effects. Why not
`exactly-once`: [docs/event-model.md](docs/event-model.md) and
[docs/adr/0001-event-log.md](docs/adr/0001-event-log.md).

## Security boundary

The Docker sandbox is a **strong isolation default, not a hardened
multi-tenant boundary.** It gives: non-root user, read-only rootfs, writable
scratch workspace only, `network=none` by default, and CPU/memory/PID/timeout/
output caps. It does **not** claim to contain a determined attacker with a
container-escape (kernel) exploit. See
[docs/adr/0003-docker-sandbox.md](docs/adr/0003-docker-sandbox.md) and
[docs/threat-model.md](docs/threat-model.md).

## Architecture at a glance

```text
User request
  → HarnessSpec (scenario)
    → Controller (Reconcile: load events → reduce → decide → persist → act)
      → Worker (holds Lease + Fencing Token)
        → Reasoner (Fake | Eino | Replay)   [Eino adapter boundary]
        → Tool Call → Docker Sandbox (Git worktree, network=none)
        → Verifier (go-test | architecture | diff-scope)  [deterministic]
        → bounded Repair (≤ 3 rounds) → Verifier
      → Event Store (PostgreSQL, authoritative) + Artifacts
        → OTel Trace + Replay (Event Replay / Execution Replay)
```

Detail: [docs/architecture.md](docs/architecture.md),
[docs/state-machine.md](docs/state-machine.md),
[docs/event-model.md](docs/event-model.md).

## What is MVP vs. extension

**In the 5-week MVP:** Go monorepo; PostgreSQL event store; single controller /
multi worker; Eino adapter + Fake/Replay reasoners; Docker sandbox; one Go
example repo; a default coding workflow; three deterministic verifiers; four
fault-injection types; OTel trace; a CLI; and a **Recorded Mode** that runs a
full demo with no model credentials.

**Explicitly out of scope (extension):** multi-agent, DAG editor, web UI, K8s
operator, service mesh, MCP/skill marketplace, memory productization, credential
proxy, multi-tenancy/full authn, cross-cluster scheduling, dual wazero+Docker
sandbox, LLM-as-judge platform, arbitrary languages/frameworks, GitHub App /
auto-PR, and any `exactly-once` or "container == strong multi-tenant boundary"
claim.

## Quickstart

No model credentials are needed — the default path runs on the Fake and Recorded
reasoners.

```bash
make doctor            # environment preflight (Go, Docker, Compose, ports)
make test              # unit tests (no DB, no model, no docker)

# deterministic run: create → Succeeded, then pause/resume recovery
make demo-fake

# the core loop: unit tests pass but architecture fails → evidence → repair → pass
make e2e-recorded

# fault injection (tool 503/timeout/invalid + worker kill), bounded, with metrics
make e2e-chaos

# event replay (no model/tool) + divergence detection
make e2e-replay

# honest A/B: Harness On vs Off, wins AND costs
make experiment
```

With Docker + a local PostgreSQL:

```bash
docker compose -f deployments/docker-compose.yml up -d postgres
make migrate
make test-integration        # store + reconciliation + lease/fencing + perf
make demo-recover            # crash mid-run, resume from PostgreSQL
make chaos-worker-kill       # worker takeover + stale-worker fencing
make sandbox-security-test   # docker isolation + policy negative cases
```

### Recorded Mode (default, credential-free)

`make e2e-recorded` and `make demo-eino-recorded` replay recorded cassettes of
normalized reasoning events — no model, no network. Cassettes store only
normalized events and are scanned for credential-shaped strings in CI.

### Live Eino Mode (optional, manual)

To drive a real model, construct an eino-ext ChatModel with externally-supplied
credentials and wrap it with `eino.New(model)` (see
[docs/adr/0004-eino-boundary.md](docs/adr/0004-eino-boundary.md)). This is a
manual verification step (`make e2e-live` is a placeholder for it) and never part
of CI. Credentials go in the environment only — never in code, cassettes, chat,
or `.env.example`.

### Fault demo & trace

`make e2e-chaos` injects all four fault kinds and drives a real wired run,
reporting metrics from it (reconciles, repair rounds, failures). Traces use an
in-memory OpenTelemetry recorder by default; the commented `otel-collector` /
`jaeger` services in the compose file enable a live Jaeger view (the span-building
code is identical).

### Five-minute demo

The full walkthrough script is in [docs/demo.md](docs/demo.md).

## Relation to CI, AgentOps, and Agent infra

- **vs. traditional CI:** CI verifies human commits after the fact; AgentDock
  Verify puts the same deterministic gate *inside the agent's loop* — a run cannot
  reach Succeeded until the verifiers pass, and it repairs (bounded) on failure.
- **vs. AgentOps / tracing tools:** those observe agent calls; this owns the
  *authoritative run state* (event log), so it can recover from crashes, fence
  stale workers, and replay a run — not just chart it.
- **vs. agent infra / runners (incl. Eino's own Runner/Interrupt):** Eino runs an
  agent; this manages the run's lifecycle, durability, isolation, and evidence
  around any such runner. Eino is one replaceable reasoner behind the adapter.

## Roadmap

All eight phases are implemented; each has a status report in `docs/status/`.

| Phase | Deliverable | Status |
|---|---|---|
| 0 | Repo bootstrap + architecture freeze | ✅ |
| 1 | Domain model + pure state machine (Reduce/Decide), Fake reasoner, CLI | ✅ |
| 2 | PostgreSQL event store + reconciliation + state rebuild | ✅ |
| 3 | Worker lease, fencing token, crash recovery (highest-risk phase) | ✅ |
| 4 | Docker sandbox, Git worktree, Tool Contract, static policy | ✅ |
| 5 | Eino adapter + real coding agent (CI stays credential-free) | ✅ |
| 6 | Verification hub + bounded repair (second core capability) | ✅ |
| 7 | Fault injection, OTel trace, Event/Execution replay | ✅ |
| 8 | System acceptance, A/B experiment, docs, demo, open-source polish | ✅ |

Future (explicitly out of the MVP scope): live Jaeger wiring, a read-only run
detail page, a wazero pure-function tool example, a Kubernetes deployment example,
an MCP tool adapter, and a second model provider.

## Repository layout

See [docs/architecture.md](docs/architecture.md#repository-layout) for the full
tree. The `internal/` packages — domain, controller, store, lease, reasoner
(+ eino adapter), tools, sandbox, policy, audit, verifier, repair, fault, replay,
telemetry — are all implemented with tests.

## Documents

- [docs/architecture.md](docs/architecture.md) — end-to-end architecture, the 11 frozen questions
- [docs/state-machine.md](docs/state-machine.md) — Run states, transitions, lease/fencing, crash windows
- [docs/event-model.md](docs/event-model.md) — event log, replay kinds, consistency semantics
- [docs/threat-model.md](docs/threat-model.md) — assets, trust boundaries, controls, open risks
- [docs/adr/](docs/adr/) — 0001 event log, 0002 PostgreSQL, 0003 Docker sandbox, 0004 Eino boundary
- [docs/demo.md](docs/demo.md) — the 5-minute demo script
- [docs/status/](docs/status/) — per-phase status reports with real acceptance evidence
- [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md)

## License

[MIT](LICENSE).
