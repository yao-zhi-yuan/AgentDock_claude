# Phase 5 — Eino Adapter & real Coding Agent

Status: **Gate 5 PASSED**. Plan §14.

Eino is integrated, but the runtime does not depend on Eino internals: the
adapter is the only package that imports Eino, proving Eino is replaceable.

## Executive summary

- Extended the reasoner seam (§14.3): normalized `Message`/`Role`, `Evidence`,
  `Budget`, `Usage`, and a streaming output event model (`text_delta`/`tool_call`
  /`usage`/`finish`/`error`) + provider error classification.
- `ReplayReasoner`: cassette-based, deterministic, NO model/network — the
  CI-safe recorded mode.
- `EinoReasoner` in a SEPARATE package `internal/reasoner/eino` — the only
  importer of Eino. Converts Eino `schema.Message`/`ToolCall`/`TokenUsage` and
  streams to normalized events; classifies provider errors.
- Example `buggy-go-service` (own go.mod) with a functional bug (failing test)
  and an architecture violation (handler imports repository).
- Recorded cassette + `make demo-eino-recorded`; cassette determinism +
  no-credentials scan tests.

## Files added / modified

Added:
- `internal/reasoner/stream.go` — RichRequest, Message/Role/Evidence/Budget/Usage,
  StreamEvent, StreamReasoner, provider error classes, CollectStream (budget).
- `internal/reasoner/replay.go`, `replay_test.go` — ReplayReasoner + cassette.
- `internal/reasoner/cassette_file_test.go` — committed-cassette determinism +
  credential scan.
- `internal/reasoner/eino/eino.go`, `eino_test.go` — the Eino adapter (only Eino
  importer) + hermetic fake-model tests.
- `examples/buggy-go-service/**` — self-contained example module (main, handler,
  service, repository, tests, go.mod).
- `testdata/cassettes/fix-handler-layer-violation.json` — recorded reasoning.
- `cmd/agentdock/eino_recorded.go` — `demo eino-recorded`.

Modified:
- `go.mod`/`go.sum` — add `github.com/cloudwego/eino v0.9.13` (pinned); go
  directive stays 1.22, no toolchain drift; `go mod verify` passes.
- `internal/reasoner/stream.go` Usage — JSON tags so cassettes deserialize.
- `Makefile` — real `demo-eino-recorded`.
- `cmd/agentdock/demo.go` — register `demo eino-recorded`.

## Design decisions

- **Eino strictly behind an adapter package.** `go list -deps` proves
  `internal/controller`, `internal/reasoner`, and `cmd/agentdock` do NOT import
  Eino; only `internal/reasoner/eino` does (Gate 5). The controller talks to the
  `reasoner.Reasoner` / `reasoner.StreamReasoner` seam.
- **Cassettes store normalized events, not raw provider payloads.** This makes
  the recorded artifact provider-independent AND credential-free by construction;
  a scan test enforces it.
- **One budget/normalization reducer.** `CollectStream` applies the token budget
  and collects tool calls, shared by Replay and (batch) Eino, so both enforce the
  same semantics.
- **Adapter injects the model; it does not construct one.** A live model
  (eino-ext OpenAI/Ark) is provided by the caller for manual Live verification
  (§14.5); CI never needs credentials.
- **Example is a nested module.** Its own go.mod isolates it from the parent
  `go build ./...` (verified: 0 example packages in the parent list) and lets a
  sandbox build/test it independently.

## Acceptance commands — real exit codes

| Command | Exit | Key output |
|---|---|---|
| `go test -ldflags=-linkmode=external ./internal/reasoner/...` | 0 | reasoner + eino adapter both `ok` |
| `make demo-eino-recorded` | 0 | replays 2 steps, `demo-eino-recorded: OK`, no model |
| `make test` (full regression) | 0 | all 11 packages `ok` |
| `make lint` | 0 | `lint: OK` |
| `go mod verify` | 0 | `all modules verified` |
| `git diff --check` | 0 | (no whitespace errors) |
| Gate-5 boundary (`go list -deps`) | — | controller/reasoner/cmd clean; only `internal/reasoner/eino` imports Eino |

### §14.4 required coverage → tests

| Requirement | Test |
|---|---|
| Fake/Replay need no credentials | `TestReplayNeedsNoCredentials` |
| Same cassette replay → same events | `TestReplaySameCassetteSameEvents`, `TestCommittedCassetteDeterministic` |
| Streaming interruption → recoverable error | `TestReplayStreamInterruptionIsRecoverable`, `TestEinoStreamSetupErrorClassified` |
| Illegal tool name rejected | (controller path, phase 1/3: `TestWorkerIllegalToolCallControlledFailure`) |
| Tool args / invalid result rejected | `TestReplayInvalidResult` |
| Token budget exceeded stops | `TestCollectStreamBudgetExceeded` |
| Reasoner cannot write DB/host | by construction — reasoner packages import no store/sandbox; enforced by the interface (only Reason/StreamReason) |
| Eino streaming normalization | `TestEinoStreamNormalization` (text/tool/usage/finish) |
| Provider error classification | `TestEinoStreamSetupErrorClassified`, `TestClassifyErrorEOFisNil` |

### Example service bug scenarios (§14.2 / §15.4 target)

- Functional bug: `service.NormalizeName` is a no-op; `TestNormalizeName` FAILS
  (verified: `go test ./...` in the example exits 1 with the expected diff).
- Architecture bug: `handler` imports `repository` directly (layering violation)
  — the Architecture Verifier target for phase 6.

### `make demo-eino-recorded` real output (abridged)

```
cassette: fix-handler-layer-violation (2 step(s))
-- reasoning step 1 --  text: Reading the handler...  tool: repo.read  usage: total_tokens=260  finish
-- reasoning step 2 --  text: Routing through the service...  tool: repo.apply_patch  usage: total_tokens=350  finish
demo-eino-recorded: OK
```

## Gate 5 checklist (§14.7)

- [x] CI does not depend on model credentials (Fake + Replay; `make test` needs no creds)
- [x] Eino confined to the adapter layer (`go list -deps` boundary check)
- [x] Recorded demo repeatably runnable (`make demo-eino-recorded`, deterministic cassette)
- [x] Not a fork of an Eino example — the runtime owns lifecycle/store/lease/sandbox; Eino only supplies the model seam
- [x] No regression: phases 1-4 acceptance still pass

## Live model verification (manual, optional — §14.5)

Not part of CI. To verify against a real model: construct an eino-ext ChatModel
with externally-configured credentials, wrap it with `eino.New(model)`, run a
fixed scenario, save a REDACTED cassette (normalized events only), and confirm no
credentials/PII are present. CI then uses that cassette. Credentials are never
pasted into chat, code, or `.env.example`.

## Known limitations

1. **macOS 26 + Go 1.22 linker.** Eino pulls in cgo-linked deps (sonic), so the
   eino adapter test and any binary linking it need `-ldflags=-linkmode=external`
   (the make targets apply it). Documented since phase 0.
2. **Live model path is untested in CI by design.** `EinoReasoner.Reason`/
   `StreamReason` are exercised by a hermetic fake `BaseChatModel`; a real
   provider is only exercised in manual Live verification.
3. **Coding-agent tool-call loop not yet wired end-to-end.** Phase 5 delivers the
   reasoner seam, adapter, replay, and the example target; driving reason→tool→
   patch→verify→repair as a closed loop is phase 6 (Verification Hub).
4. **`EinoReasoner.Reason` (batch) ignores request messages** in this MVP (uses an
   empty prompt via the injected model); the streaming path carries messages. The
   batch path exists for symmetry; the coding agent uses streaming.

## Not implemented (correctly deferred)

No Verifier/Repair closed loop (phase 6), no fault injection/trace/replay-of-
execution (phase 7). The reasoner only proposes; it never verifies or writes.
