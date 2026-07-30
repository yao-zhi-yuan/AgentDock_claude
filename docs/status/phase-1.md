# Phase 1 status — Domain model & pure state machine

- Branch: `codex/agentdock-verify`
- Date: 2026-07-30
- Scope: **Phase 1 only** (plan §10). No phase-2+ code (no DB, no Eino, no Docker).
- Result: **Gate 1 PASSED** (see §Gate 1 below, checked item by item).

## 0. Baseline re-run (Gate 0 regression, before starting)

| Command | Exit | Key output |
|---|---|---|
| `go mod verify` | 0 | `all modules verified` |
| `make doctor` | 0 | `summary: 5 ok, 2 warn, 0 fail` / `doctor: OK` |
| `git diff --check` | 0 | (no output) |

Baseline intact — no regression. Phase 1 then proceeded.

## 1. What was actually done

Implemented the deterministic runtime state machine entirely with pure functions
and in-memory persistence (plan §10.1: no database, no Eino, no Docker).

- **Domain (`internal/domain`)** — the pure core, standard-library only:
  - `state.go`: `Status` enum with all 11 states from plan §6.1
    (Queued/Provisioning/Reasoning/Acting/Verifying/Repairing/WaitingApproval/
    Paused + terminal Succeeded/Failed/Cancelled), `DesiredState`
    (Running/Paused/Cancelled), and the reduced `State` value type.
  - `event.go`: `EventType` (the full frozen event set from plan §6.3 as
    constants; phase 1 gives behavior to the subset needed for the fake loop +
    control events), `Event` and `Payload` — every value the reducer reads is
    carried on the event, never computed inside `Reduce`.
  - `reduce.go`: `Reduce(events) -> State` (pure, sorts by seq so it is
    order-independent, rejects gaps/duplicates/illegal transitions) and
    `CanApply(state, event)` (the pure transition guard). The whole state
    machine is the explicit transition table in `applyEvent`.
  - `decide.go`: `Decide(state) -> Command` and `ActionID(run, attempt, kind)`
    — one action per cycle, with a **stable, purely-derived action id**.
- **Store (`internal/store`)** — the `Store` interface (the seam phase 2 will
  implement against PostgreSQL) plus two implementations sharing one pure append
  routine: `InMemoryStore` (authoritative for tests/demo) and `JSONStore`
  (file-backed, so the CLI persists a run across process invocations). Both do
  gapless per-run seq assignment and `(run_id, idempotency_key)` de-duplication.
- **Reasoner (`internal/reasoner`)** — `Reasoner` interface + deterministic
  `FakeReasoner` with a `ModeIllegalToolCall` for the negative test. No model,
  no network.
- **Controller (`internal/controller`)** — the single-process reconcile loop
  (plan §3.3): `Load events -> Reduce -> Decide -> Execute -> Persist`. It is the
  only component that appends events, and always through `CanApply` first, so
  state is never written directly (plan §6.1). Illegal tool calls and reasoner
  errors become **controlled failures** (`RunFailed`), never panics. Recovery
  and normal execution share this one path.
- **CLI (`cmd/agentdock`)** — cobra v1.8.1: `run create/get/step/pause/resume/
  cancel` over the JSON store, plus `demo fake` (wired to `make demo-fake`).
- **Makefile** — `demo-fake`, `test`, `test-race`, `lint` are now real
  (replaced the phase-0 placeholders); help text updated.

## 2. Files created / modified

New files:

```
internal/domain/state.go
internal/domain/event.go
internal/domain/reduce.go
internal/domain/decide.go
internal/domain/reduce_test.go
internal/domain/decide_test.go
internal/domain/purity_test.go
internal/store/store.go
internal/store/json_store.go
internal/store/store_test.go
internal/reasoner/fake.go
internal/reasoner/fake_test.go
internal/controller/controller.go
internal/controller/controller_test.go
cmd/agentdock/main.go
cmd/agentdock/run.go
cmd/agentdock/demo.go
cmd/agentdock/demo_test.go
docs/status/phase-1.md            (this file)
```

Modified: `Makefile` (implemented `demo-fake`/`test`/`test-race`/`lint`).
Removed: the now-redundant `.gitkeep` placeholders in the 5 directories that
gained real code (`internal/{domain,controller,store,reasoner}`,
`cmd/agentdock`).

`go.mod` / `go.sum`: **unchanged** — no new dependency introduced (verified by
`git diff HEAD -- go.mod go.sum` = empty).

## 3. Automated acceptance — real exit codes and key output (§10.3)

| Command | Exit | Key output |
|---|---|---|
| `go test ./internal/domain/... ./internal/controller/...` | 0 | both packages `ok` |
| `go test -race ./internal/domain/... ./internal/controller/...` | 0 | both packages `ok` (race clean) |
| `make demo-fake` | 0 | full event sequence + `demo-fake: OK` (see §5) |
| `git diff --check` | 0 | (no output — no whitespace/conflict errors) |

Full-suite regression (all packages):

| Command | Exit | Key output |
|---|---|---|
| `make test` | 0 | 4 packages `ok`, `cmd/doctor` no-test |
| `make test-race` | 0 | 5 test binaries `ok`; benign `ld: warning: malformed LC_DYSYMTAB` (macOS 26 + external linkmode, non-fatal, all `ok`) |
| `make lint` | 0 | `gofmt check... / go vet... / lint: OK` |
| `go build ./...` | 0 | (builds) |
| `go vet ./...` | 0 | (clean) |
| `make doctor` | 0 | `summary: 5 ok, 2 warn, 0 fail` / `doctor: OK` |
| `go mod verify` | 0 | `all modules verified` |

Test totals: **4/4 packages pass**, **47 test cases pass** (top-level +
subtests), **0 failures**, race detector clean.

Note on the test binary linker: `internal/domain` and `internal/controller`
(the §10.3 targets) run cleanly with plain `go test`. Packages that link cobra
(`cmd/agentdock`) need the phase-0 `-ldflags=-linkmode=external` workaround for
the macOS 26 + Go 1.22 `missing LC_UUID` dyld abort; the Makefile `test`/
`test-race` targets apply it module-wide, so `make test` covers everything.

## 4. §10.3 unit-test coverage — each point mapped to a test

| §10.3 requirement | Test function(s) | File |
|---|---|---|
| 1. Empty events → initial state | `TestReduceEmptyIsInitialState` | `internal/domain/reduce_test.go` |
| 2. Same sequence → identical Reduce (determinism) | `TestReduceIsDeterministic` (1000 iters) | `internal/domain/reduce_test.go` |
| 3. Illegal event order rejected | `TestReduceIllegalOrderRejected`, `TestReduceTerminalCannotAdvance` | `internal/domain/reduce_test.go` |
| 4. Terminal state cannot advance | `TestReduceTerminalCannotAdvance`, `TestDecideTerminalProducesNoCommand` | `reduce_test.go`, `decide_test.go` |
| 5. Pause → no new action | `TestPauseThenNoNewAction`, `TestDecidePausedProducesNoCommand`, `TestReconcilePausedTenTimesNoSideEffects` | `decide_test.go`, `controller_test.go` |
| 6. Resume → continue original path | `TestResumeContinuesOriginalPath`, `TestReconcilePauseResumeCompletes` | `decide_test.go`, `controller_test.go` |
| 7. Cancel → stop | `TestCancelStops`, `TestCancelFromPaused`, `TestReconcileCancelStops` | `decide_test.go`, `controller_test.go` |
| 8. Same Command → same action id | `TestDecideActionIDIsStable` (1000 iters), `TestActionIDDistinctPerKindAndAttempt` | `internal/domain/decide_test.go` |
| 9. Out-of-order / missing / duplicate events → defined behavior | `TestReduceOutOfOrderIsOrderIndependent`, `TestReduceMissingSeqRejected`, `TestReduceDuplicateSeqRejected` | `internal/domain/reduce_test.go` |
| 10. Reducer has no time/random/network inputs | `TestReduceIsDeterministic` (behavioral) + `TestDomainHasNoNondeterministicImports` (structural: parses domain source, fails on any import of `time`/`math/rand`/`crypto/rand`/`net`/`net/http`/`os`/`os/exec`/`database/sql`) | `reduce_test.go`, `purity_test.go` |

## 5. Negative acceptance — §10.4 (four points)

| §10.4 requirement | Test function | File |
|---|---|---|
| 1. Manual `Succeeded → Acting` must fail | `TestSucceededToActingRejected` (+ `TestControllerRejectsIllegalDirectTransition`) | `internal/domain/reduce_test.go`, `internal/controller/controller_test.go` |
| 2. Duplicate idempotency key kept once | `TestIdempotencyKeyDedup`, `TestIdempotencyKeyDedupWithinBatch` | `internal/store/store_test.go` |
| 3. Paused: 10 reconciles, no side-effect command | `TestReconcilePausedTenTimesNoSideEffects` | `internal/controller/controller_test.go` |
| 4. Illegal Tool Call → controlled failure (no panic / no silent success) | `TestReconcileIllegalToolCallControlledFailure` (+ `TestFakeReasonerIllegalToolCallMode`) | `internal/controller/controller_test.go`, `internal/reasoner/fake_test.go` |

## 6. `make demo-fake` real stdout

```
== AgentDock Verify :: demo-fake ==
Deterministic run: create -> succeed (no model / db / docker)
------------------------------------------------------------
event: RunCreated
event: AttemptStarted
event: ReasoningCompleted
event: VerificationPassed
event: RunSucceeded
------------------------------------------------------------
final: status=Succeeded attempt=1 verified=true

== pause / resume scenario (state recovery) ==
------------------------------------------------------------
created:  status=Queued desired=Running attempt=0 verified=false
step 1:   status=Reasoning desired=Running attempt=1 verified=false
paused:   status=Paused desired=Paused attempt=1 verified=false (pre-pause status recorded=Reasoning)
while paused: 5 reconciles, 0 side effects (suppressed=5)
resumed:  status=Reasoning desired=Running attempt=1 verified=false (restored to pre-pause status)
final:    status=Succeeded desired=Running attempt=1 verified=true
------------------------------------------------------------
demo-fake: OK
```

The required §10.5 sequence
`RunCreated -> AttemptStarted -> ReasoningCompleted -> VerificationPassed ->
RunSucceeded` is emitted in order, followed by a pause/resume scenario that shows
zero side effects while paused and exact restoration of the pre-pause status
(`Reasoning`) on resume, then completion.

## 7. No Eino / Docker / database dependency (evidence)

- `go list -deps ./internal/domain` → only the domain package itself; **stdlib
  only**, zero third-party imports.
- `go list -deps ./internal/controller ./internal/store ./internal/reasoner` →
  **zero** third-party imports.
- `go list -deps ./cmd/agentdock` third-party → only `spf13/cobra`, `spf13/pflag`
  (and vendored `golang.org/x/net` pulled by the stdlib net resolver). No
  `eino`, `docker`, `pgx`, `jackc`, `database/sql`.
- `git diff HEAD -- go.mod go.sum` → empty (no dependency added this phase).

## 8. Known limitations (honest)

1. **Phase-1 verification is a deterministic stub that always passes.** The
   `CmdVerify` executor emits `VerificationPassed` unconditionally. Real
   evidence-backed verifiers (and the "only a Verifier worker may emit it"
   integrity enforcement) arrive in phase 6. The state machine already *models*
   `VerificationFailed → Repairing → new Attempt`, and the reducer already
   forbids `RunSucceeded` before `VerificationPassed`, but no verifier logic
   exists yet.
2. **No persistence beyond a JSON file.** The CLI's `JSONStore` is a phase-1
   convenience so `run create` then `run step` work across processes; it has no
   transactions, version CAS, or fencing. Those are phase 2/3. The `Store`
   interface is the seam for the PostgreSQL swap.
3. **Provisioning / Acting / WaitingApproval are modeled but not driven.** The
   fake loop goes Queued → Reasoning → Verifying → Succeeded. The other
   non-terminal states have legal transitions defined and guarded, but no
   phase-1 executor produces them (they belong to leasing/sandbox/approval in
   later phases). `Decide` returns `CmdNone` for them by design.
4. **macOS 26 + Go 1.22 linker workaround still required** for any test/exe that
   links cobra (`cmd/agentdock`): the Makefile applies
   `-ldflags=-linkmode=external`. `make test-race` additionally prints a benign
   `ld: warning: malformed LC_DYSYMTAB` under this combination; all packages
   still report `ok` and the race detector passes. This is a local toolchain/OS
   interaction, not a code defect.
5. **Single-process only.** No lease, heartbeat, or fencing token yet (phase 3).
   The event carries a `FencingToken` field for forward-compatibility but phase 1
   never sets or checks it.

## 9. Not done (intentionally out of phase-1 scope)

PostgreSQL, migrations, CAS, lease/fencing, crash recovery matrix, Docker
sandbox, Git worktree, policy, Tool contracts, Eino adapter, real verifiers,
repair policy, fault injection, OTel, replay/cassettes. All deferred to their
planned phases.

## 10. Gate 1 checklist (§10.6) — item by item

| Gate 1 item | Status | Evidence |
|---|---|---|
| Reducer 100% deterministic | PASS | `TestReduceIsDeterministic` (1000 iters, identical), `TestDecideActionIDIsStable` (1000 iters), `TestDomainHasNoNondeterministicImports` (no time/rand/net/os imports); `-race` clean |
| State transitions all program-controlled | PASS | State only changes via `Reduce`; `CanApply` guards every append in the controller; illegal transitions rejected (`TestSucceededToActingRejected`, `TestReduceIllegalOrderRejected`, `TestControllerRejectsIllegalDirectTransition`) |
| Fake Reasoner can complete one Run | PASS | `TestReconcileFakeRunToSuccess` (Succeeded) + `make demo-fake` exit 0 with the full event sequence |
| Race test passes | PASS | `go test -race ./internal/domain/... ./internal/controller/...` exit 0; `make test-race` exit 0 (all `ok`) |
| No Eino / Docker dependency yet | PASS | `go list -deps` shows stdlib-only domain, cobra-only CLI; `go.mod` unchanged (§7) |

**Gate 1: PASSED.** Phase 2 is NOT started (per instruction).
