# Phase 6 — Verification Hub & bounded repair

Status: **Gate 6 PASSED**. Plan §15.

"Done" is decided by deterministic evidence, not by the agent's self-report —
the project's second core capability.

## Executive summary

- `Verifier` interface + Evidence schema (§15.3) with digest/version binding.
- Three verifiers: `go-test` (runs in a sandbox via a `CommandRunner` seam),
  `architecture` (static import-layering scan), `diff-scope` (out-of-allowlist
  change detector) — the last two are pure and fully unit-tested without Docker.
- Verification Hub: runs verifiers in parallel, deterministic report ordering,
  binds evidence to workspace digest + verifier version, and enforces the
  integrity rule (a verifier cannot forge another's identity; duplicate names
  rejected).
- Bounded `repair` policy: max 3 rounds, identical-patch guard, escalation to
  `WaitingApproval` instead of silent infinite failure.
- `make e2e-recorded`: the full "tests pass → architecture fails → structured
  evidence → repair → pass → Succeeded" closed loop, no model, no Docker.
- Domain integrity chain (from phase 1, reconfirmed): `RunSucceeded` is illegal
  unless `Verified` is set, and only `VerificationPassed` sets it — an agent
  cannot fabricate success.

## Files added / modified

Added:
- `internal/verifier/verifier.go` — Verifier interface, Evidence, Result,
  HasBlockingFailure, Input.
- `internal/verifier/hub.go` — Plan, parallel Run, evidence binding + identity
  enforcement, Report.
- `internal/verifier/architecture.go` — static layering verifier + default rules.
- `internal/verifier/diffscope.go` — out-of-scope change verifier (uses policy).
- `internal/verifier/gotest.go` — go-test verifier over a CommandRunner seam.
- `internal/verifier/verifier_test.go` — core scenarios incl. tests-pass-arch-fail,
  non-blocking warnings, identity forgery, timeout vs failure.
- `internal/repair/repair.go`, `repair_test.go` — bounded repair policy.
- `cmd/agentdock/e2e.go`, `treehash.go` — `e2e recorded` closed-loop demo.

Modified:
- `Makefile` — real `e2e-recorded`.
- `cmd/agentdock/main.go` — register `e2e`.

## Design decisions

- **Blocking is derived from evidence, not just a bool.** `HasBlockingFailure`
  fails if a blocking verifier did not pass, OR any error-severity evidence
  exists, OR the verifier itself errored — so a verifier cannot claim "passed"
  while emitting error evidence.
- **Verifier self-failure is a distinct type.** A go-test timeout / runner error
  is `Result.Err` with its own evidence code, separate from "tests ran and
  failed" (plan §15.5).
- **Evidence is bound at the hub.** The hub stamps `WorkspaceDigest` and
  `VerifierVersion` on every evidence and re-attributes `Verifier` to the running
  verifier, so binding and identity are enforced centrally, not trusted from the
  verifier.
- **Version binding invalidates stale results by construction.** A report is
  bound to the tree's digest; when the patch changes, a new report has a new
  digest, so an old pass cannot be reused (demonstrated in e2e: v1 digest failed,
  v2 digest passed).
- **Repair never loops.** An identical patch digest or hitting the round bound
  yields `WaitApproval` (or `Fail`), never another `Repair` — "stuck" is explicit.
- **go-test decoupled from Docker via `CommandRunner`.** The sandbox's `Exec`
  matches the seam, so the verifier package does not import sandbox; tests use a
  fake runner.

## Acceptance commands — real exit codes

| Command | Exit | Key output |
|---|---|---|
| `go test ./internal/verifier/... ./internal/repair/...` | 0 | both `ok` |
| `make e2e-recorded` | 0 | v1 fail (arch) → repair → v2 pass → Succeeded, `e2e-recorded: OK` |
| `make test` (full regression) | 0 | all 13 packages `ok` |
| `make lint` | 0 | `lint: OK` |
| `git diff --check` | 0 | (no whitespace errors) |

### §15.5 required coverage → tests

| Requirement | Test |
|---|---|
| Test pass but architecture fail → run not success | `TestHubTestsPassArchitectureFailsBlocksSuccess`, and `make e2e-recorded` |
| Any blocking verifier failure blocks Succeeded | `HasBlockingFailure`, hub aggregation tests |
| Non-blocking verifier only warns | `TestHubNonBlockingWarningDoesNotFail` |
| Old verification invalidated after patch change | e2e: v1 vs v2 distinct workspace digests; evidence carries digest |
| Repair beyond bound → Failed/WaitingApproval | `TestRepairBoundEscalatesToApproval`, `TestRepairBoundFailsWhenEscalationOff` |
| Same patch may not repair infinitely | `TestRepairIdenticalPatchDoesNotLoop` |
| Verifier timeout has an explicit failure type | `TestGoTestTimeoutIsDistinct`, `TestGoTestRunnerErrorIsDistinct` |
| Verifier cannot forge another verifier's identity | `TestHubEnforcesEvidenceIdentity`, `TestPlanRejectsDuplicateNames` |
| Agent cannot self-submit "verified" | domain: `RunSucceeded` illegal unless `Verified` (reduce.go), set only by `VerificationPassed` |

### `make e2e-recorded` real output (abridged)

```
[agent] produced patch v1 (handler -> repository, layering violation)
[verify v1] passed=false
   evidence: [error] arch.handler-not-repository @ internal/handler/handler.go (architecture) — route through the service layer
[repair] decision: Repair — scheduling repair round 1 of 3
[agent] produced patch v2 (handler -> service, layering fixed)
[verify v2] passed=true
v1 workspace_digest=1868586c274d (failed)
v2 workspace_digest=be82799c273f (passed)
run outcome: Succeeded (decided by verifier evidence, not agent self-report)
```

## Gate 6 checklist (§15.7)

- [x] "Done" decided only by the verifier — **wired into the reconcile path**:
  `controller.CmdVerify` calls the injected verification hub (`NewHubVerifier`)
  and emits `VerificationPassed`/`Failed` from its report, never from the reasoner
  (`TestReconcileFailingVerifierNeverSucceedsAndTerminates`,
  `TestReasonerCannotForceSuccessWhenVerifierFails`, and the wired-controller
  section of `make e2e-recorded`)
- [x] Repair loop has an explicit upper bound — **enforced in the state machine**:
  `domain.Decide` returns `CmdFail` once `CurrentAttempt > MaxRepairRounds`
  (`TestDecideBoundsRepair`), so a persistently-failing verifier terminates as
  Failed instead of looping
- [x] Evidence bound to code digest — `VerificationPassed/Failed` events carry
  `workspace_digest` + `verifier_version`
  (`TestReconcilePassingVerifierBindsEvidenceAndSucceeds`)
- [x] At least one "tests pass but architecture fails" demo (`make e2e-recorded`)
- [x] No regression: phases 1-5 acceptance still pass

## Independent review resolution

An independent read-only review found that the phase-6 verifier/repair code, while
correct in isolation, was **not wired into the authoritative reconcile path** — a
Critical gap (a run could reach Succeeded via a hardcoded stub without any real
verifier). Resolution (all re-verified green):

- **[Critical] Verification hub not on the run path.** Fixed: added a `VerifyFn`
  seam to the controller (`WithVerifier`) and `NewHubVerifier` adapting a
  `verifier.Plan`; `CmdVerify` now runs the real hub and emits Passed/Failed from
  its verdict. `make e2e-recorded` now also drives a run through the **wired
  controller** (`[controller] wired run reached: Succeeded (verifier-decided)`).
- **[High] `Verified` not bound to evidence.** Fixed: `VerificationPassed/Failed`
  payloads carry `workspace_digest` + `verifier_version`; a new tree yields a new
  digest, so an old verdict no longer matches the current attempt.
- **[High] Repair not bounded on the run path.** Fixed: `domain.Decide` bounds
  repair with `MaxRepairRounds` and emits `CmdFail` → `RunFailed` when exhausted.
- **[High] "only a verifier worker may pass" was convention-only.** The controller
  now emits `VerificationPassed` strictly from the injected hub's verdict, never
  from the reasoner; the reasoner interface has no path to the store. (A durable
  actor-role check on the event is noted as future hardening; the seam makes the
  reasoner structurally unable to pass.)
- **[Medium] Static verifiers false-passed on I/O error.** Fixed: architecture &
  diff-scope now return a verifier error (`arch.walk_error` / `scope.walk_error`),
  never a silent clean, on an unscannable tree (`TestArchitectureWalkErrorIsNotPass`,
  `TestDiffScopeWalkErrorIsNotPass`).
- **[Medium] Substring rule matching false-positives.** Fixed: architecture rules
  now match whole path segments (`pathHasSegment`), so `repository-utils` is not
  flagged by a `/repository` rule (`TestArchitectureNoSubstringFalsePositive`,
  `TestPathHasSegment`).
- **[Medium] `WaitingApproval` unreachable.** Acknowledged and left as a documented
  limitation: the bounded-repair path terminates in `Failed`; wiring an
  approval-request event into the state machine is deferred (the `repair.Policy`
  escalation and the state exist, but no reconcile path emits `ApprovalRequested`).
- **[Low] identical-patch guard only checks the immediate previous digest; delete
  of an out-of-scope file undetected.** Acknowledged; the round bound still
  guarantees termination.


## Known limitations

1. **e2e-recorded is deterministic and Docker-free by design.** It exercises the
   real verifier + repair code against on-disk patch v1/v2 trees with a fake
   go-test runner (always-pass), because the demo's point is the architecture →
   evidence → repair → pass loop. The go-test verifier's failure/timeout paths are
   covered by unit tests; a full sandboxed go-test run is exercised in phase 7's
   chaos/e2e over the example service.
2. **The reason→tool→patch bridge is scripted in the demo.** Wiring a live/replay
   reasoner's tool calls to actual `repo.apply_patch` execution inside the sandbox
   is integrated in phase 7 (fault/trace/replay over the full loop). Phase 6
   proves the verification+repair half of the loop with real code.
3. **Architecture verifier keys layer rules off directory path** (`/handler`,
   `/repository`) rather than full package resolution; adequate for the frozen
   example rule set, not a general architecture engine (out of MVP scope).

## Not implemented (correctly deferred)

No fault injection / OTel trace / execution replay (phase 7); no A/B or system
acceptance packaging (phase 8).
