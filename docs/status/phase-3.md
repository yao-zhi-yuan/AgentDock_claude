# Phase 3 — Worker Lease, Fencing & Crash Recovery

Status: **Gate 3 PASSED**. Plan §12.

This is the plan's highest-priority correctness phase (§12.6: "not passing means
Eino must not be integrated"). It proves that under multiple workers a run is
never advanced by an old and a new worker at once, and that recovery and normal
execution share one reconcile path.

## Executive summary

- New `internal/lease` package: worker leasing, TTL, heartbeat, monotonic
  fencing tokens, expiry takeover, in-memory + PostgreSQL stores.
- Event store gains a **fenced write path** (`AppendFenced` / `ErrFencedOut` /
  `RaiseFencingFloor`) enforced atomically with the version CAS.
- New `WorkerController`: lease-gated reconcile. Recovery == normal execution
  (same `ReconcileOnce`), no shadow resume path (§3.1/§12.1).
- 7 crash windows + 6 §12.4 assertions, each backed by a named test.
- Deterministic (seeded) chaos harness: 100 random kill/takeover runs converge.
- `docs/acceptance/recovery-matrix.md` maps every window to its test.

## Files added / modified

Added:
- `internal/lease/lease.go` — Store interface, Lease, `FenceCheck`, sentinels.
- `internal/lease/mem_store.go` — in-memory reference lease store.
- `internal/lease/pg_store.go` — PostgreSQL lease store (transactional, monotonic).
- `internal/lease/lease_test.go` — lease-primitive unit tests (race-clean).
- `internal/lease/pg_store_integration_test.go` — durable lease behaviour.
- `internal/controller/worker.go` — `WorkerController` (fenced reconcile).
- `internal/controller/worker_test.go` — crash windows + §12.4 assertions.
- `internal/controller/chaos_test.go` — seeded 100x kill/converge (`-tags=chaos`).
- `internal/controller/pg_lease_integration_test.go` — durable takeover/fencing.
- `internal/store/fencing_test.go` — in-memory fenced-append tests.
- `cmd/agentdock/takeover.go` — `demo takeover` human demo (§12.5).
- `migrations/0002_fencing.up.sql` / `.down.sql` — `runs.fencing_floor` column.
- `docs/acceptance/recovery-matrix.md` — crash-window → test matrix.

Modified:
- `internal/store/store.go` — `FencedStore` interface + `ErrFencedOut`;
  `InMemoryStore` gains `AppendFenced`/`FencingFloor`/`RaiseFencingFloor`.
- `internal/store/pg_store.go` — unified `appendTxFenced`; fencing floor read
  under row lock, raised in the same transaction; `RaiseFencingFloor`.
- `cmd/agentdock/demo.go` — register `demo takeover`.
- `Makefile` — real `test-chaos`, `test-chaos-worker-kill`, `chaos-worker-kill`,
  `demo-takeover`; `test-integration` now includes `internal/lease/...`.

## Design decisions

- **Fencing floor raised at takeover, not just at first write.** A subtle but
  real bug the crash-window tests caught: if the floor only rises when the new
  holder writes, a stale worker can slip a write in between takeover and that
  first write. Fix: `TryAcquire` calls `RaiseFencingFloor(token)` immediately, so
  a superseded worker is fenced the instant it is superseded. (Evidence: the two
  tests that failed before the fix — `TestWorkerStaleAppendRejectedAfterTakeover`,
  `TestCrashWindow6_ExpiredWorkerResume` — now pass.)
- **Monotonicity survives Release.** The token counter (in-memory) / durable
  `runs.fencing_floor` (PostgreSQL) is never rolled back by Release or expiry, so
  a token is never reused. `TestReleaseThenAcquireStillIncrements` /
  `TestPgLeaseMonotonicAcrossReleaseAndTakeover`.
- **No new dependency.** `go.mod` unchanged; lease/fencing use stdlib + existing
  pgx. No exactly-once claim anywhere.
- **Determinism.** All lease timing is driven by an injected clock (`WithNow`);
  chaos randomness is a recorded seed (`0xA9E7D0C`). No `time.Now`, no sleeping.

## Acceptance commands — real exit codes

Environment note: on macOS 26 + Go 1.22, packages that transitively link pgx
abort under the bare `go test` linker (missing `LC_UUID`), so §12.4's commands
are run through the make targets / with `-ldflags=-linkmode=external` (see
phase-0.md). The benign `malformed LC_DYSYMTAB` linker warning may appear; tests
still report `ok`.

| Command | Exit | Key output |
|---|---|---|
| `go test -ldflags=-linkmode=external -tags=integration ./internal/lease/... ./internal/controller/...` | 0 | both `ok` (durable lease/fencing/takeover) |
| `make test-chaos` (`-tags=chaos ... -run Chaos`) | 0 | `ok` — 100 seeded kill/takeover runs converge |
| `go test -ldflags=-linkmode=external -race ./internal/...` | 0 | all 5 packages `ok`, race clean |
| `make chaos-worker-kill` (demo) | 0 | `demo-takeover: OK`, stale writer fenced |
| `make test-integration` | 0 | store + controller + lease all `ok` |
| `make lint` | 0 | `lint: OK` (after `make fmt`) |
| `make test` (regression) | 0 | all packages `ok` |
| `make demo-fake` (regression) | 0 | `demo-fake: OK` |
| `make demo-recover` (regression) | 0 | `seq contiguous: yes (1..5) final: Succeeded` |
| `make migrate-down && make migrate` | 0 | schema rebuilds from empty (atomic) |
| `git diff --check` | 0 | (no whitespace errors) |

### PostgreSQL integration (`TestPG*`), verbose

```
--- PASS: TestPGStaleAppendRejectedAfterTakeover (0.13s)
--- PASS: TestPGAtMostOneValidLease (0.02s)
--- PASS: TestPGFencingTokenMonotonic (0.04s)
```

### Two-worker takeover demo (`make chaos-worker-kill`) — real output

```
[2] worker-A acquired lease, fencing_token=1
[3] worker-A reconciled one step -> status=Reasoning
[4] worker-A is KILLED (stops heartbeating)
[6] worker-B took over, fencing_token=2 (strictly greater)
[7] worker-A wakes and writes with old token=1 -> store: writer fenced out (stale fencing token)
[8] worker-B drove the run to: status=Succeeded
    seq 2  AttemptStarted      worker=worker-A token=1
    seq 3  ReasoningCompleted  worker=worker-B token=2
seq contiguous: true   final: Succeeded   fenced stale writer: yes
```

## §12.4 assertions → tests

| Assertion | Test |
|---|---|
| At most one valid lease | `TestWorkerAtMostOneValidLease`, `TestAcquireAtMostOneValidLease`, `TestPGAtMostOneValidLease` |
| Fencing token monotonic (concurrent) | `TestFencingTokenMonotonicAcrossTakeovers`, `TestConcurrentAcquireExactlyOneWinsUniqueTokens`, `TestPGFencingTokenMonotonic` |
| Stale worker Append rejected | `TestWorkerStaleAppendRejectedAfterTakeover`, `TestInMemoryAppendFencedRejectsStaleToken`, `TestPGStaleAppendRejectedAfterTakeover` |
| Random Kill 100x → allowed terminal | `TestChaosRandomKill100Converges` (seed `0xA9E7D0C`) |
| Idempotent action not duplicated | `TestCrashWindow4_IdempotentReplayNoDuplicate` |
| Unsafe action → controlled failure, not fake success | `TestWorkerIllegalToolCallControlledFailure` |

## 7 crash windows → tests

See `docs/acceptance/recovery-matrix.md` for the full matrix. Summary:
Window 1 → `TestCrashWindow1_BeforeAction`; Windows 2/3/5 →
`TestCrashWindow2to5_MidRunResumesFromLog`; Window 4 →
`TestCrashWindow4_IdempotentReplayNoDuplicate` (+ durable PG test); Window 6 →
`TestCrashWindow6_ExpiredWorkerResume`; Window 7 →
`TestCrashWindow7_ConcurrentTakeoverOneWins`.

## Gate 3 checklist (§12.6)

- [x] Chaos Kill test stably passes (seeded, reproducible; 100 runs converge)
- [x] Stale worker cannot pollute state (fenced out at store, verified in-memory + PG)
- [x] No exactly-once claim (grep confirms only denials; §3.4 wording used)
- [x] Recovery matrix complete (`docs/acceptance/recovery-matrix.md`, every row has a test)
- [x] Highest-priority phase passing → Eino integration (phase 5) is unblocked
- [x] No regression: phase-1/2 acceptance (`demo-fake`, `demo-recover`, integration, golden) still pass

## Known limitations

1. **macOS 26 + Go 1.22 linker.** Packages linking pgx (store, controller,
   lease) must run through make / `-ldflags=-linkmode=external`; a bare
   `go test ./internal/controller/...` aborts. Environment issue, not a code
   defect (documented since phase 0).
2. **Lease is single-writer coordination over PostgreSQL**, not distributed
   consensus. The DB row lock is the arbiter. Adequate for the single-controller
   / multi-worker MVP; not a Raft/Paxos replacement.
3. **`WaitingApproval` for undecidable actions is modelled but not yet wired to a
   decision-maker** — that is phase 6 (verifier-driven). In phase 3 the only side
   effects are event-log appends and lease rows, both idempotent, so no action is
   currently "unsafe to retry".
4. **Chaos is deterministic/simulated**, driven by an injected clock and a fixed
   seed rather than real process kills. This is intentional (reproducible CI);
   real `kill -9` process chaos is out of scope for the MVP.

## Not implemented (correctly deferred)

No Docker Sandbox / Worktree / Policy (phase 4), no Eino / real model (phase 5).
`go list -deps` shows no eino/docker imports; the Fake Reasoner is the only
reasoner used.

## Independent review resolution

An independent read-only review of the phase-3 commit raised one High and several
Medium/Low findings. Resolution (all changes re-verified green):

- **[High] Control events (Pause/Resume/Cancel) bypass fencing, no cross-process
  test.** Resolved as an *explicit, tested design boundary* rather than by fencing
  them. Fencing governs execution writes; control events express operator intent
  over *desired* state and must not require a worker lease (control-plane /
  data-plane split). Documented in `docs/architecture.md` §7, and now proven by
  `TestPGControlEventsCrossProcess`: Pause/Resume/Cancel driven from independent
  controller instances over one database; a paused run suppresses a worker's
  progress cross-process; a cancelled run cannot be resurrected.
- **[Medium] `ErrVersionConflict` treated as fatal.** Fixed: `IsFatalWrite` now
  returns true only for `ErrFencedOut`. A version conflict is retryable ("the log
  moved, re-read"), handled by `DriveToSettle` / `RunWithHeartbeat` / chaos loop.
- **[Medium] Chaos asserted only the final state.** Strengthened: the chaos suite
  now asserts, per run, that the in-log fencing token never decreases and that
  each token was written by exactly one worker (single-writer-per-token), in
  addition to seq contiguity and no-duplicate-action-id.
- **[Medium] Heartbeat not wired to a run loop.** Added `RunWithHeartbeat`, which
  renews the lease each cycle and stops on `lease.ErrLost`. Tests:
  `TestWorkerHeartbeatKeepsLeaseAndCompletes` (a heartbeating worker is never
  taken over) and `TestWorkerHeartbeatStopsWhenLost`.
- **[Low] Release `ErrLost` / fenced version-conflict untested.** Added
  `TestReleaseByNonHolderIsLost` and `TestInMemoryAppendFencedVersionConflict`.
- **[Low] Receipt / WaitingApproval naming.** Left as documented limitations
  (already disclosed): the "receipt" is the `(run_id, idempotency_key)` uniqueness,
  and `WaitingApproval` is modelled but wired in phase 6. Wording unchanged.
- **[Low] In-memory TryAcquire floor-raise non-atomic vs PG.** Acknowledged: the
  production path (PostgreSQL) raises the floor inside the acquire transaction and
  has no window; the in-memory reference is only exercised sequentially with an
  injected clock. Noted here rather than adding lock-coupling to the reference
  type.

