# ADR 0001: Event log as authoritative state

- Status: Accepted (phase 0)
- Date: 2026-07-30
- Deciders: AgentDock Verify authors
- Related: [event-model.md](../event-model.md), [state-machine.md](../state-machine.md), ADR 0002

## Context

A managed agent run must survive process crashes, support concurrent workers,
be auditable, and be replayable. The central design question is: **where does
authoritative state live?** The obvious-but-wrong answer is "in the running
process's objects, occasionally checkpointed." That loses the crash-recovery,
concurrency, and audit properties the whole project is meant to demonstrate.

## Decision

**The append-only event log is the single source of truth. In-process state is a
cache derived from it.** Every reconcile cycle executes:

```text
Load events → Reduce(events)->State → Decide(state)->Command
→ persist ActionPlanned → execute → persist ActionCompleted/Failed
→ renew/release lease
```

- State is `Reduce(events)`, a pure deterministic function (no time, randomness,
  or I/O).
- Every side-effecting action writes intent (`ActionPlanned`, stable
  `action_id`) before executing and outcome after.
- Recovery is not a special path: a restarted process just reduces the log and
  reconciles again.

## Consequences

Positive:

- Crash recovery, audit, and Event Replay fall out for free — state is a
  function of durable data.
- Concurrency safety composes with fencing tokens (ADR 0002 / state-machine.md).
- Testable determinism: same events ⇒ same state (Golden Trace, phase 2).

Negative / costs:

- Every state change must be modeled as an event; more upfront modeling.
- Reducers must stay pure; accidental clock/RNG use is a bug (guarded by tests).
- Reading current state means reducing events (mitigated by checkpoint
  snapshots in phase 2).

## Why not a durable-execution engine (Temporal) instead

Question §9.3: *why not Temporal?* Temporal would provide durable execution,
retries, and replay out of the box — but it would **hide the exact mechanism
this project exists to demonstrate.** The portfolio/interview value is showing an
explicit, inspectable event-sourced reconcile loop with CAS-guarded appends and
an enumerated crash-window matrix. Temporal also adds a whole service + its own
datastore to operate, conflicting with the "one PostgreSQL, `make doctor` green,
single set of binaries" simplicity target (plan §4 lists Temporal among
components not to add for architecture-flavor). Our reconcile loop is a
deliberately small, owned subset of what Temporal generalizes; if this were a
product rather than a demonstration, Temporal would be a reasonable build-vs-buy
reconsideration.

## Why not Kafka for the log

Question §9.3: *why not Kafka?* The log is **per-run, low-volume, and
transactional**. Each append must commit atomically with a run-version CAS in
the same transaction, and state is rebuilt by reading one run's events in `seq`
order. Kafka is built for high-throughput cross-service streaming, gives no
transaction spanning our `runs` row, and would force an outbox/dual-write to
stay consistent — plus a broker to run. A SQL table with `(run_id, seq)`
uniqueness and transactional CAS is a better fit and far simpler. See ADR 0002.

## Alternatives considered

- **In-memory state + periodic checkpoint:** simplest, but loses events between
  checkpoints and cannot support safe concurrent takeover. Rejected.
- **Temporal / durable-execution engine:** powerful, but hides the mechanism and
  adds operational weight. Rejected for this scope (possible future).
- **Kafka event stream:** wrong consistency model and extra infra. Rejected.
- **Event sourcing on PostgreSQL (chosen):** transactional, ordered, unique,
  CAS-capable, ubiquitous, inspectable.
