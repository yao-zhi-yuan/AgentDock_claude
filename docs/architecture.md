# Architecture

Status: **frozen in phase 0.** This document is the authoritative description of
what AgentDock Verify is, where its boundaries are, and why the key technical
choices were made. Later phases implement against it; they do not redefine it.

This document, together with the four ADRs, substantively answers the eleven
architecture questions the plan requires to be frozen in phase 0 (plan §9.3).
Each question is answered here and cross-linked to the ADR / doc that owns the
detail. A quick index:

1. [Eino ↔ Runtime boundary](#1-eino--runtime-boundary)
2. [Why PostgreSQL](#2-why-postgresql)
3. [Why not Temporal](#3-why-not-temporal)
4. [Why not Kafka](#4-why-not-kafka)
5. [Why Docker and not only wazero](#5-why-docker-and-not-only-wazero)
6. [Event Replay vs. Execution Replay](#6-event-replay-vs-execution-replay)
7. [Stopping a stale worker after lease expiry](#7-stopping-a-stale-worker-after-lease-expiry)
8. [Crash before / during / after tool execution](#8-crash-before--during--after-tool-execution)
9. [Why we do not claim exactly-once](#9-why-we-do-not-claim-exactly-once)
10. [Docker sandbox security boundary](#10-docker-sandbox-security-boundary)
11. [MVP vs. extension](#11-mvp-vs-extension)

---

## 0. The one-paragraph pitch

AgentDock Verify is a managed runtime for a single Eino coding agent. It models
`Run / Stage / Attempt / Event / Artifact` explicitly, persists every event to
PostgreSQL as the authoritative state, uses a single Reconcile path for both
normal execution and crash recovery, protects concurrency with worker leases and
fencing tokens, runs all code reads/edits/tests inside disposable Docker
sandboxes with Git worktrees, and gates "success" behind deterministic verifiers
rather than the agent's self-report. Everything is traceable and replayable.

## 1. End-to-end flow: from user request to Artifact

```text
┌────────────┐   HarnessSpec (scenario YAML, plan §7)
│   User     │──────────────────────────────────────────────┐
└────────────┘                                               │
                                                             ▼
┌──────────────────────────────────────────────────────────────────────────┐
│ Controller  (thin orchestration layer)                                     │
│                                                                            │
│  Reconcile cycle (the ONLY control path — normal AND recovery):            │
│    1. Load events for run_id from Event Store                              │
│    2. Reduce(events) -> State            (pure, deterministic)             │
│    3. Decide(state)  -> Command          (pure; at most one action)        │
│    4. Persist intent  (ActionPlanned, stable action_id)                    │
│    5. Execute action  (delegated to a Worker holding the lease)            │
│    6. Persist result  (ActionCompleted / ActionFailed)                     │
│    7. Renew or release lease                                               │
└───────────────┬────────────────────────────────────────────────────────┬─┘
                │ authoritative append (tx: event + run version CAS)       │
                ▼                                                          │
      ┌───────────────────┐                                               │
      │ PostgreSQL         │  runs, events, attempts, leases, artifacts    │
      │ (authoritative)    │  (run_id, seq) unique; idempotency unique      │
      └───────────────────┘                                               │
                ▲                                                          │
                │ lease + fencing_token                                    ▼
┌──────────────────────────────────────────────────────────────────────────┐
│ Worker  (thick execution layer; one active lease per run)                  │
│                                                                            │
│   Reasoner  ── adapter boundary ──▶  Fake | Eino | Replay                  │
│      │  (messages, tool contracts, task summary, failure evidence, budget) │
│      ▼                                                                      │
│   Tool Call ─▶ Docker Sandbox (Git worktree, non-root, ro-rootfs,          │
│      │          network=none, cpu/mem/pid/timeout/output caps)             │
│      ▼                                                                      │
│   Verifier (deterministic): go-test ▸ architecture ▸ diff-scope            │
│      │      only a Verifier worker may emit VerificationPassed/Failed      │
│      ▼                                                                      │
│   bounded Repair (≤ 3 rounds) ─▶ Verifier ─▶ ... ─▶ terminal              │
└───────────────┬────────────────────────────────────────────────────────┘
                │ artifacts (patch, evidence, logs) registered after digest
                ▼
      ┌───────────────────┐        ┌───────────────────────────────────┐
      │ Artifact store     │        │ OTel Trace + Metrics + Replay      │
      │ (content-addressed)│        │ (Event Replay / Execution Replay)  │
      └───────────────────┘        └───────────────────────────────────┘
```

Narration you should be able to give from this diagram: a user submits a
HarnessSpec; the controller creates a Run and reconciles it; a worker acquires a
lease with a fencing token; the reasoner (Eino in live mode) proposes tool
calls; every tool call runs in a throwaway Docker sandbox over a Git worktree;
deterministic verifiers judge the result; on failure, structured evidence drives
up to three bounded repair rounds; the run reaches `Succeeded` only when all
blocking verifiers pass; every step is an event in PostgreSQL, every output is a
content-addressed artifact, and the whole thing is traceable and replayable.

## 2. Layering principle: thin orchestration, thick runtime/verification

The default workflow is deliberately boring:

```text
Prepare → Reason → Act → Verify → Repair → Verify → Complete
```

The workflow is **not** the contribution. The depth lives in: durable state,
crash recovery, concurrency takeover, isolated execution, deterministic
verification, fault injection, trace/replay, and audit evidence. Anything that
makes the workflow itself fancy (DAG editors, multi-agent choreography) is out
of scope precisely because it would dilute the parts that matter.

## Repository layout

```text
agentdock-verify/
├── cmd/
│   ├── agentdock/     # CLI (phase 1)
│   ├── controller/    # Controller process (phase 2)
│   ├── worker/        # Worker process (phase 3)
│   └── doctor/        # environment preflight (phase 0, implemented)
├── internal/
│   ├── domain/        # Run/Event/State/Command (phase 1)
│   ├── controller/    # Reconcile + transitions (phase 1–3)
│   ├── store/         # PostgreSQL event store (phase 2)
│   ├── lease/         # lease, heartbeat, fencing (phase 3)
│   ├── reasoner/      # Fake/Eino/Replay — Eino confined here (phase 5)
│   ├── tools/         # Tool Contract + adapters (phase 4)
│   ├── sandbox/       # Docker workspace (phase 4)
│   ├── policy/        # ACL, quota, path/network rules (phase 4)
│   ├── verifier/      # test/architecture/diff verifiers (phase 6)
│   ├── repair/        # bounded repair strategy (phase 6)
│   ├── fault/         # fault injection (phase 7)
│   ├── replay/        # event/cassette replay (phase 7)
│   ├── telemetry/     # OTel (phase 7)
│   └── artifact/      # artifact management (phase 2+)
├── migrations/        # SQL migrations (phase 2)
├── configs/           # architecture-rules.yaml (placeholder frozen in phase 0)
├── examples/
│   ├── buggy-go-service/  # target repo under test (phase 5)
│   └── scenarios/         # HarnessSpec examples (frozen in phase 0)
├── testdata/{cassettes,golden,policies}/
├── deployments/docker-compose.yml   # postgres now; otel/jaeger in phase 7
├── scripts/
├── docs/{architecture,state-machine,event-model,threat-model}.md
│   docs/{adr,acceptance,status}/
├── Makefile           # doctor real; other targets are declared placeholders
├── go.mod / go.sum    # pinned in phase 0
├── README.md
└── LICENSE
```

`cmd/doctor` is an operator utility, not runtime business logic: it only checks
that the machine can run the next phase (Go, Docker daemon, compose, ports,
config parse, required params). No domain code exists in phase 0.

---

## The eleven frozen architecture questions

### 1. Eino ↔ Runtime boundary

Eino owns model-facing concerns only: ChatModel, Message, tool calling,
streaming, token usage, and agent-internal event adaptation. AgentDock Verify
owns everything managed: run lifecycle, event persistence, lease/fencing,
checkpoint/resume, tool contract, sandbox, policy, verifier, fault injection,
and trace/replay/audit.

The mechanism that keeps this honest: Eino lives **only** in
`internal/reasoner` behind a `Reasoner` interface. The controller depends on
that interface, never on Eino's concrete agent-state types. Input to a Reasoner
is a plain value (messages, available tool contracts, task summary, current
failure evidence, budget); output is a normalized stream (text delta, tool call,
usage, finish, error). Because the controller only speaks this vocabulary,
`FakeReasoner` and `ReplayReasoner` are drop-in replacements and CI never needs
model credentials. Full rationale and the "Eino already has Runner/Interrupt,
why build this?" answer: **[adr/0004-eino-boundary.md](adr/0004-eino-boundary.md)**.

### 2. Why PostgreSQL

We need one store that gives us, in a single transaction: an append-only event
log, a uniqueness constraint on `(run_id, seq)` and on `(run_id,
idempotency_key)`, and an optimistic compare-and-swap on the run's `version`.
PostgreSQL does all three with ordinary ACID transactions and constraints — no
extra moving parts. It is ubiquitous, operable, and easy to reason about for
recovery correctness (the project's #1 risk). Full rationale, schema shape, and
the alternatives considered: **[adr/0002-postgresql.md](adr/0002-postgresql.md)**.

### 3. Why not Temporal

Temporal is an excellent durable-execution engine, but adopting it would move
the very thing this project is trying to *demonstrate* — durable state, replay,
recovery, fencing — into a black box we did not build. The interview/portfolio
value is in showing the event-sourced reconcile loop, the CAS-guarded append,
and the crash-window matrix explicitly. Temporal also adds an operational
dependency (its own cluster/DB) that conflicts with the "one Postgres, one
binary set, `make doctor` green" simplicity target. Our reconcile loop is a
deliberately small, inspectable subset of what Temporal generalizes. See
**[adr/0001-event-log.md](adr/0001-event-log.md)** and plan §4 (Temporal is on
the "do not add for architecture-flavor" list).

### 4. Why not Kafka

Kafka is a distributed log for high-throughput streaming between services. Our
event log is **per-run, low-volume, and transactional**: each append must commit
atomically with a run-version CAS, and readers rebuild a single run's state by
reading that run's events in `seq` order. That is a database transaction
problem, not a streaming problem. Kafka gives no cross-partition transaction
with our `runs` row, would require an outbox/dual-write dance to stay
consistent, and adds a broker to operate. PostgreSQL gives ordering, uniqueness,
and atomic CAS for free. See **[event-model.md](event-model.md)** and
**[adr/0001-event-log.md](adr/0001-event-log.md)**.

### 5. Why Docker and not only wazero

wazero runs WebAssembly: great for sandboxing a *pure function* tool, but our
core tool is `repo.test` — running `go test ./...` over a real Git worktree with
a real toolchain and real subprocesses. That needs a POSIX process environment,
a filesystem, and process/resource limits, which Wasm does not provide today.
Docker gives us non-root execution, read-only rootfs, a writable scratch
workspace, `network=none`, and CPU/memory/PID/timeout caps around an arbitrary
build+test process. wazero remains a listed *optional* extension for a pure-Wasm
tool example, but it cannot be the only sandbox. Full comparison and the
"security boundary" caveat: **[adr/0003-docker-sandbox.md](adr/0003-docker-sandbox.md)**.

### 6. Event Replay vs. Execution Replay

Two different questions, two different mechanisms:

- **Event Replay** answers *"given this event log, what is the state?"* It is
  `Reduce(events) → State`, a pure function over data already in PostgreSQL. It
  proves state is a deterministic projection of the log and underpins crash
  recovery. It calls no model and no tool.
- **Execution Replay** answers *"re-run this run without hitting the outside
  world."* It swaps the live Reasoner for a `ReplayReasoner` backed by a
  recorded **Cassette** (model responses + tool results), so the same decisions
  reproduce without network, credentials, or nondeterminism. Divergence from the
  recorded log is surfaced explicitly.

Event Replay is about *state*; Execution Replay is about *behavior*. Details and
divergence handling: **[event-model.md](event-model.md#replay)**.

### 7. Stopping a stale worker after lease expiry

A run has at most one active **lease** (`run_id → worker_id, fencing_token,
expires_at`). Workers heartbeat to renew. When a lease expires, another worker
takes it over and receives a **strictly greater, monotonic fencing token**.
Every event append carries the writer's fencing token; the store rejects any
append whose token is not the current maximum for that run. So a partitioned or
paused old worker that wakes up with a stale token **cannot write** — its appends
are refused at the database, not merely discouraged in application code. This is
the mechanism that makes takeover safe even though we cannot prevent the old
worker from *trying*. Full treatment, including "why a lease alone is not enough
without fencing": **[state-machine.md](state-machine.md#leasing-and-fencing)**.

**Control plane vs execution plane (an intentional boundary).** Fencing governs
*execution* writes — the lifecycle events a worker emits while driving a run
(`AttemptStarted`, `ReasoningCompleted`, `VerificationPassed`, …) go through the
fenced append path under the worker's lease token. *Control* events that express
operator intent — `Pause`, `Resume`, `Cancel` (modelled as `RunDesiredStateChanged`
/ `RunCancelled`) — are deliberately **not** fenced: an operator cancelling a run
must not need to hold some worker's lease. They are written on the idempotent,
version-checked control path and are authoritative over *desired* state. A worker
observes desired state on its next reconcile (from the durable log) and stops
producing side effects when paused/cancelled — so control takes effect across
processes without a shared clock or memory. This mirrors a control-plane /
data-plane split (an API server writes desired state; fenced workers reconcile
observed state). Evidence: `TestPGControlEventsCrossProcess` drives Pause/Resume/
Cancel from independent controller instances over one database and asserts a
paused run suppresses a worker's progress cross-process and a cancelled run
cannot be resurrected. The threat model treats the control path as a trusted
operator channel, not an attacker surface; a malicious *worker* is fenced on
execution and has no legitimate reason to emit control events.

### 8. Crash before / during / after tool execution

Every side-effecting action writes `ActionPlanned` (with a stable `action_id`)
**before** doing anything, and `ActionCompleted` / `ActionFailed` **after**.
Recovery reduces the log and reacts to the last durable fact:

- **Crash before `ActionPlanned`:** nothing was promised; the reconcile simply
  re-decides and plans fresh. No duplicate risk.
- **Crash after `ActionPlanned`, before executing:** the plan exists with no
  completion. Recovery re-executes the same `action_id`; because our side
  effects are scoped and idempotent (throwaway worktree/container, artifact keyed
  by digest), the retry is safe.
- **Crash during execution:** same as above — the container/worktree is
  disposable and gets recreated; no external system was mutated.
- **Crash after execution, before `ActionCompleted`:** the risky window. On
  recovery we check for a **receipt** (e.g., the artifact digest / container
  result) before re-running; if we cannot safely determine the outcome, the run
  goes to `WaitingApproval` rather than guessing success.
- **Crash after `ActionCompleted`:** the fact is durable; recovery proceeds to
  the next decision.

The full seven-window matrix (including "lease just expired" and "two workers
race takeover") is enumerated with expected states in
**[state-machine.md](state-machine.md#crash-window-matrix)** and will be encoded
as tests in phase 3's `docs/acceptance/recovery-matrix.md`.

### 9. Why we do not claim exactly-once

`exactly-once` across a crash boundary with real side effects is, in general,
not achievable without the side-effecting system participating in your
transaction. We are honest instead:

```text
at-least-once execution + idempotent action + fencing token
    = effectively-once for scoped idempotent actions
```

We restrict MVP side effects to things we *can* make idempotent and scoped
(temp worktree edits, temp containers, event-store appends, artifact writes) and
we explicitly forbid mutating the user's real repo or any external business
tool. Claiming `exactly-once` would be a marketing lie the crash-window matrix
would immediately contradict. See
**[event-model.md](event-model.md#consistency-semantics)** and
**[adr/0001-event-log.md](adr/0001-event-log.md)**.

### 10. Docker sandbox security boundary

What the sandbox **does** guarantee (defaults, enforced): non-root user,
read-only rootfs, a single writable scratch workspace (a disposable Git
worktree, never the user's original repo), `network=none`, and hard caps on CPU,
memory, PID count, wall-clock timeout, and stdout/stderr size, plus path
normalization to block `../` and symlink escapes. Every denial emits an audit
event.

What it **does not** claim: it is not a hardened boundary against a determined
attacker holding a kernel/container-escape exploit, and it is **not** equivalent
to strong multi-tenant isolation. It raises the cost of accidental and casual
malicious behavior to a reasonable level for a single-tenant dev/CI context;
that is the honest claim. Full asset/threat/control breakdown:
**[threat-model.md](threat-model.md)** and
**[adr/0003-docker-sandbox.md](adr/0003-docker-sandbox.md)**.

### 11. MVP vs. extension

**MVP (built in 5 weeks):** Go monorepo; PostgreSQL event store; single
controller / multi worker; Eino adapter + Fake/Replay reasoners; Docker sandbox;
one Go example repo; one default coding workflow; three deterministic verifiers
(go-test, architecture, diff-scope); four fault types (tool timeout, tool error,
invalid tool result, worker kill); OTel trace; a CLI; and Recorded Mode that
demos with zero model credentials.

**Extension (explicitly not in MVP):** multi-agent, DAG editor, web UI, K8s
operator, service mesh, MCP/skill marketplace, memory productization, credential
proxy, multi-tenancy/full authn, cross-cluster scheduling, dual wazero+Docker
sandbox, LLM-as-judge platform, arbitrary languages/frameworks, GitHub App /
auto-PR. Optional add-ons (only after all phases pass): a read-only run-detail
page, a wazero pure-function tool example, a K8s deployment example, an MCP tool
adapter, or a second model provider.

---

## The three highest risks (say these out loud in a review)

1. **Recovery correctness** — does a run always converge to an allowed terminal
   state after arbitrary crashes? (Owned by the crash-window matrix, phase 3.)
2. **Docker isolation boundary** — is the sandbox claim honest and are the
   negative security tests real? (Owned by the threat model + phase 4 tests.)
3. **Replay consistency** — does Execution Replay reproduce behavior, and is
   divergence detected rather than hidden? (Owned by phase 7.)

These three are where this project is allowed to be judged. Everything else is
supporting cast.
