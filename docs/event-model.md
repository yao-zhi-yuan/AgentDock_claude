# Event model

Status: **frozen in phase 0.** Defines the event log as the authoritative state,
the entity/event shapes, the consistency semantics (and why not `exactly-once`),
and the two distinct kinds of replay. Implemented against PostgreSQL from phase
2. No event code exists in phase 0.

## Why the event log is authoritative

Every reconcile cycle is:

```text
Load events → Reduce state → Decide one action → Persist intent
→ Execute action → Persist result → Release/renew lease
```

In-process objects are **caches only**. After any restart, state is rebuilt
solely from database events plus persisted artifacts. Nothing that matters lives
only in memory. This is what makes crash recovery and audit possible: the log is
the truth, the running process is a disposable projection of it.

## Core entities

`Run` — `run_id, scenario_id, spec_hash, desired_state, observed_state,
current_attempt, version, created_at, updated_at`

`Event` — `run_id, seq, event_type, payload, idempotency_key, causation_id,
correlation_id, worker_id, fencing_token, created_at`

`Attempt` — `attempt_id, run_id, number, workspace_digest, reason, started_at,
finished_at`

`Lease` — `run_id, worker_id, fencing_token, expires_at, heartbeat_at`

`Artifact` — `artifact_id, run_id, attempt_id, type, digest, path, size,
created_at`

## Minimal event set

```text
RunCreated
RunDesiredStateChanged
LeaseAcquired
LeaseRenewed
LeaseExpired
AttemptStarted
WorkspaceProvisionPlanned
WorkspaceProvisioned
ReasoningPlanned
ReasoningCompleted
ToolCallPlanned
ToolCallCompleted
ToolCallFailed
PatchProduced
VerificationPlanned
VerificationPassed
VerificationFailed
RepairScheduled
ApprovalRequested
ApprovalResolved
CheckpointSaved
RunSucceeded
RunFailed
RunCancelled
```

The `*Planned` / `*Completed` / `*Failed` triads are the backbone of safe
recovery: intent is always durable before the effect, outcome is always durable
after.

## Durability and consistency rules

These are enforced starting in phase 2:

- **Event and run `version` commit in the same transaction.** No dual-write.
- **`(run_id, seq)` is unique** — the log is a gap-checked ordered sequence per
  run.
- **`(run_id, idempotency_key)` is unique** — appending the same idempotency key
  twice keeps exactly one event; duplicates are absorbed, not duplicated.
- **Append is guarded by expected `version` (CAS).** A stale version returns an
  explicit conflict; it never silently overwrites. Two writers racing the same
  run ⇒ exactly one succeeds.
- **Fencing:** an append whose `fencing_token` is below the run's current max is
  rejected (see state-machine.md).
- **Artifacts are registered only after content is fully written and its digest
  computed.** No half-registered artifacts.
- **No secrets in payloads.** Event payloads never contain model API keys, DB
  passwords, or environment credentials.
- **One clock.** All timestamps use the database time in a single timezone;
  the reducer itself never reads a clock.
- **Migrations run from an empty DB and never leave a half-applied schema.**

## Consistency semantics

AgentDock Verify explicitly **does not** claim `exactly-once`. The honest model:

```text
at-least-once execution
  + idempotent action (stable action_id)
  + fencing token
= effectively-once for scoped idempotent actions
```

Rationale (this is question §9.3 "why not exactly-once"): across a crash between
"effect happened" and "effect recorded", you cannot achieve true exactly-once
unless the effecting system enrolls in your transaction. Rather than lie, we
constrain MVP side effects to ones we can make **idempotent and scoped**, so a
retry is harmless:

- temporary worktree file edits (disposable),
- temporary Docker containers (disposable),
- event-store appends (idempotency-key deduped),
- artifact directory writes (content-addressed by digest).

Forbidden side effects in MVP: modifying the user's real repository, publishing
code, or calling any external tool with real business side effects. Because the
only effects are idempotent and scoped, "at-least-once + idempotent + fencing"
gives the user-visible behavior of effectively-once — which is what we claim, no
more.

## Replay

Two different mechanisms answer two different questions (§9.3 "Event Replay vs
Execution Replay"):

### Event Replay — "what is the state?"

`Reduce(events) → State`, a pure projection over data already in PostgreSQL.

- Deterministic; no model, no tool, no network.
- Underpins crash recovery and the Golden Trace test
  (`Reduce(golden events) == golden state`, compared field-by-field, phase 2).
- Proves state is a function of the log, nothing else.

### Execution Replay — "reproduce the behavior"

Re-run a run with the live Reasoner swapped for a `ReplayReasoner` backed by a
recorded **Cassette** (model responses + tool results).

- No network, no credentials, no nondeterminism from the model/tools.
- The same decisions reproduce the same normalized events.
- **Divergence is surfaced explicitly**, never hidden: if replay produces an
  event stream that does not match the recorded one, a `Divergence` is reported
  with the first differing point, so it can be localized (phase 7).

| | Event Replay | Execution Replay |
|---|---|---|
| Question | What is the state? | Reproduce the behavior |
| Input | Event log (DB) | Cassette (recorded model/tool I/O) |
| Calls model/tools? | No | No (uses recording) |
| Output | State | Normalized event stream |
| Failure mode | n/a (pure) | explicit Divergence report |

## Data-hygiene rules for replay/trace

Cassettes and traces are scrubbed: no model keys, DB passwords, full
environment, user home paths, or unredacted sensitive prompt content. A cassette
credential scan is part of phase 7 acceptance.
