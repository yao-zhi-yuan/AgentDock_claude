# State machine

Status: **frozen in phase 0.** Defines the Run lifecycle, who is allowed to
change state, the leasing/fencing rules, and the crash-window recovery matrix.
Implemented as pure functions in phase 1 and enforced against PostgreSQL from
phase 2. No state code exists yet in phase 0 — this is the contract those phases
must satisfy.

## Run states

```text
Queued
Provisioning
Reasoning
Acting
Verifying
Repairing
WaitingApproval
Paused
Succeeded    (terminal)
Failed       (terminal)
Cancelled    (terminal)
```

Terminal states are only `Succeeded`, `Failed`, `Cancelled`. Once terminal, a
run cannot be advanced again.

## Transition diagram

```text
                 ┌──────────┐
                 │  Queued  │
                 └────┬─────┘
                      │ lease acquired
                      ▼
              ┌───────────────┐
              │ Provisioning  │  (create worktree + sandbox)
              └──────┬────────┘
                     ▼
              ┌───────────────┐
              │  Reasoning    │◀───────────────┐
              └──────┬────────┘                │
                     ▼                         │
              ┌───────────────┐                │
              │    Acting     │  (tool calls)  │
              └──────┬────────┘                │
                     ▼                         │
              ┌───────────────┐   fail +       │
              │   Verifying   │   rounds left  │
              └──────┬────────┘                │
              pass   │   fail          ┌───────┴────────┐
          ┌──────────┤   (rounds left) │   Repairing    │
          ▼          │─────────────────▶└────────────────┘
   ┌────────────┐    │   fail (rounds exhausted / unsafe)
   │ Succeeded  │    │                 │
   └────────────┘    │                 ▼
                     │        ┌──────────────────┐
                     │        │ WaitingApproval  │──▶ resolved ──▶ (resume/fail)
                     │        └──────────────────┘
                     ▼
              ┌────────────┐
              │   Failed   │
              └────────────┘

Cross-cutting (from most non-terminal states):
   Pause  ──▶ Paused ──▶ Resume ──▶ (prior stage)
   Cancel ──▶ Cancelled (terminal)
```

## Who may change state

State is **never** written directly by any component. The only legal way state
changes is:

```text
append Event  →  Reduce(all events) → new State
```

A pure function `guard(from, event) → (to | reject)` rejects illegal
transitions (e.g. `Succeeded → Acting` must fail). The reducer has **no** access
to wall-clock time, randomness, or the network; given the same events it always
produces the same state. This is what makes crash recovery and Event Replay
correct by construction.

Specifically:

- The controller/worker may propose actions and append most events.
- **Only a Verifier worker may append `VerificationPassed` / `VerificationFailed`.**
  The reasoning agent cannot fabricate a "verified" event; this is enforced in
  phase 6 and is a core integrity property.

## Leasing and fencing

Question answered here: *how do we stop a stale worker from writing after its
lease expires?* (plan §9.3).

- Each run has at most one active **lease**:
  `Lease{ run_id, worker_id, fencing_token, expires_at, heartbeat_at }`.
- The active worker sends **heartbeats** to renew `expires_at`.
- If the lease expires (no heartbeat within TTL), another worker may **take
  over**. On takeover the new lease gets a **strictly greater, monotonically
  increasing `fencing_token`**.
- Every appended `Event` carries the writer's `fencing_token`. The store rejects
  any append whose token is **less than the current maximum** fencing token for
  that run.

Why a lease alone is insufficient: a lease is a *time-based* claim. A worker can
be paused (GC, `SIGSTOP`, a slow syscall, a VM freeze) past its TTL, then wake
up believing it still holds the lease and try to write. The fencing token turns
this from a timing hope into a **hard database rule**: the stale worker's token
is no longer the max, so its writes are refused atomically. We cannot stop the
old worker from *attempting* a write — we make the attempt *fail safely*.

```text
t0  Worker A: lease, fencing_token=7, heartbeating
t1  Worker A pauses (GC/stall) — misses heartbeats
t2  Lease TTL expires
t3  Worker B: takeover, fencing_token=8
t4  Worker A wakes, tries append(fencing_token=7)
t5  Store: 7 < max(8) -> REJECT.  A learns it lost the lease and stops.
```

## Crash window matrix

Question answered here: *what happens if a worker crashes before / during /
after a tool executes?* (plan §9.3). Every side-effecting action follows:

```text
append ActionPlanned(action_id)  →  execute  →  append ActionCompleted|ActionFailed
```

Recovery = `Reduce(events)` then react to the last durable fact. The seven
windows and their required behavior (the full, test-backed version becomes
`docs/acceptance/recovery-matrix.md` in phase 3):

| # | Crash window | Recovery behavior | Retry? | Idempotency basis | Check receipt? | Expected end |
|---|---|---|---|---|---|---|
| 1 | Before `ActionPlanned` | Re-decide, plan fresh | Yes | Nothing promised yet | No | Normal progress |
| 2 | After `ActionPlanned`, before execute | Re-execute same `action_id` | Yes | Scoped/idempotent side effect | Optional | Normal progress |
| 3 | During execution | Recreate disposable worktree/container, re-execute | Yes | No external system mutated | Optional | Normal progress |
| 4 | After execute, before `ActionCompleted` | **Check receipt** (artifact digest / container result) before re-running; if unclear → `WaitingApproval` | Conditional | Receipt / digest | **Yes** | Progress or `WaitingApproval` |
| 5 | After `ActionCompleted` | Fact durable; proceed to next decision | No | Already recorded | No | Normal progress |
| 6 | Lease just expired, old worker resumes | Old fencing token rejected at store | No (old worker) | Fencing token | n/a | Takeover proceeds |
| 7 | Two workers race takeover | Only one wins the lease CAS / higher token | No (loser) | Lease CAS + fencing | n/a | Single active worker |

The only genuinely risky window is #4, and its rule is explicit: **prefer
`WaitingApproval` over guessing success.** We never fabricate an
`ActionCompleted` we cannot substantiate with a receipt.

## Pause / Resume / Cancel

- **Pause:** sets desired state to paused. Once paused, reconcile must produce
  **no** side-effecting command (verified in phase 1 by running reconcile many
  times against a paused run and asserting zero action commands).
- **Resume:** restores the desired state; execution continues on the **same**
  reconcile path from where the event log left off — recovery and normal
  execution are not two code paths.
- **Cancel:** moves the run toward the `Cancelled` terminal state; no further
  actions are produced. Cancel is durable and cross-process (it is an event,
  not an in-memory flag).

## Invariants (asserted by tests in later phases)

1. Empty event list ⇒ deterministic initial state.
2. Reducing the same event sequence twice ⇒ identical state (idempotent reduce).
3. Illegal event order is rejected by `guard`, not silently absorbed.
4. Terminal states never advance.
5. A `Command` for the same logical action always carries the same `action_id`.
6. Reducer uses no time, randomness, or I/O.
7. At most one active lease per run; fencing tokens strictly increase.
