# Recovery Matrix (Phase 3)

> Plan §12.3. For each crash window this table records: the recovery behaviour,
> whether a retry is allowed, the idempotency basis, whether a receipt must be
> checked, and the final expected state. Every row is backed by a real test —
> the "Test evidence" column names the function and file so the claim is
> verifiable, not asserted.

The invariant across all windows: **the event log is the authoritative state**
(plan §3.3). Recovery is not a special code path — a worker that takes over just
acquires the lease and calls the *same* `ReconcileOnce` (plan §3.1/§12.1),
rebuilding state by reducing the durable log. Every write is fenced by a
monotonic token, so a superseded worker can never pollute the log.

Execution semantics (plan §3.4), never "exactly-once":

```
at-least-once execution + idempotent action (stable action_id) + fencing token
= effectively-once for scoped idempotent actions
```

| # | Crash window | Recovery behaviour | Retry allowed? | Idempotency basis | Check receipt? | Final expected state | Test evidence |
|---|---|---|---|---|---|---|---|
| 1 | Crash **before** writing `ActionPlanned` (no event appended) | New worker takes over after TTL, re-decides the same first action from the reduced log | Yes | Nothing was written; the re-decided action has the same stable `action_id` | No (nothing to reconcile) | `Succeeded` | `TestCrashWindow1_BeforeAction` (`worker_test.go`) |
| 2 | Crash **after** `ActionPlanned`, **before** execution | Takeover reduces the log; the planned action is re-executed under the new token | Yes | Stable `action_id` = `run/aN/<Kind>`; re-append dedupes | Yes — the action id acts as the receipt | `Succeeded` | `TestCrashWindow2to5_MidRunResumesFromLog` (`worker_test.go`) |
| 3 | Crash **during** action execution | Same as #2: the durable log has the last committed event; re-execution is idempotent by action id | Yes | Stable `action_id`; `AppendFenced` dedupes an already-written id | Yes | `Succeeded` | `TestCrashWindow2to5_MidRunResumesFromLog` |
| 4 | Action **done** but `Completed` **not yet** written | Re-deciding produces the identical `action_id`; re-append is a **no-op** (0 events), so the action is not duplicated / not double-counted | Yes | `(run_id, idempotency_key)` UNIQUE + stable action id | Yes — the presence of the action id in the log *is* the receipt | `Succeeded`, no duplicate event | `TestCrashWindow4_IdempotentReplayNoDuplicate` (`worker_test.go`); durable: `TestPGStaleAppendRejectedAfterTakeover` (`pg_lease_integration_test.go`) |
| 5 | Crash **after** `Completed` written | Takeover observes the completed step and moves on | Yes | Log already contains the completion; next decision advances | No | `Succeeded` | `TestCrashWindow2to5_MidRunResumesFromLog` |
| 6 | Lease **just expired**, old worker resumes | Old worker's `Renew` returns `ErrLost`; its write with the old token is `ErrFencedOut`; the taker-over converges | No (for the stale worker) | Fencing floor raised at takeover; old token < floor | Yes — fencing floor is the receipt of "someone newer exists" | `Succeeded` (driven by the new worker) | `TestCrashWindow6_ExpiredWorkerResume` (`worker_test.go`) |
| 7 | Two workers attempt takeover simultaneously | Lease store serializes; **exactly one** wins the lease and a strictly higher token; the loser gets `ErrHeld` and never writes | Winner: yes / Loser: no | Lease row `FOR UPDATE` + monotonic token | N/A (loser never acquires) | `Succeeded` (driven by the single winner) | `TestCrashWindow7_ConcurrentTakeoverOneWins` (`worker_test.go`); primitive: `TestConcurrentAcquireExactlyOneWinsUniqueTokens` (`lease_test.go`) |

## Cross-cutting guarantees (plan §12.4)

| Assertion | Test evidence |
|---|---|
| At most one valid lease per run | `TestWorkerAtMostOneValidLease`, `TestAcquireAtMostOneValidLease`; durable `TestPGAtMostOneValidLease` |
| Fencing token strictly monotonic (incl. under concurrency) | `TestFencingTokenMonotonicAcrossTakeovers`, `TestConcurrentAcquireExactlyOneWinsUniqueTokens`; durable `TestPGFencingTokenMonotonic`, `TestPgLeaseMonotonicAcrossReleaseAndTakeover` |
| Stale worker's Event Append rejected | `TestWorkerStaleAppendRejectedAfterTakeover`, `TestInMemoryAppendFencedRejectsStaleToken`; durable `TestPGStaleAppendRejectedAfterTakeover` |
| Random Kill 100x converges to an allowed terminal | `TestChaosRandomKill100Converges` (seed `0xA9E7D0C`, `chaos_test.go`) |
| Confirmed idempotent action not duplicated / re-produced | `TestCrashWindow4_IdempotentReplayNoDuplicate`; chaos asserts zero duplicate action ids across 100 runs |
| Illegal / unsafe action becomes a controlled failure, never a fake success | `TestWorkerIllegalToolCallControlledFailure` |

## What is intentionally NOT claimed

- **Not exactly-once.** See the semantics box above. A `WaitingApproval` path for
  actions whose outcome cannot be safely determined is modelled in the state
  machine; phase 6 wires the verifier-driven approval decision. In phase 3 the
  only side effects are event-log appends and lease rows, both idempotent.
- **Not a distributed consensus system.** Leasing is single-writer coordination
  over the authoritative PostgreSQL log, not Raft/Paxos. The DB is the arbiter.
