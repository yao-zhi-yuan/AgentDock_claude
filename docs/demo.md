# 5-Minute Demo Script

> Plan §17.8. A tight, honest walkthrough. Every step runs a real `make` target;
> nothing here is mocked narration. Total budget ~5 minutes.

All commands assume Docker is running and the compose postgres is up:

```bash
docker compose -f deployments/docker-compose.yml up -d postgres
make migrate
```

## 0:00–0:30 — Problem & architecture (30s)

> "AI coding agents claim they're done. This runtime replaces *self-report* with
> *deterministic evidence*, and makes runs safe, recoverable, and replayable."

Show `docs/architecture.md` diagram; point out Eino occupies only the reasoner
adapter layer — everything else (event log, lease/fencing, sandbox, verifier) is
the runtime.

## 0:30–1:15 — Create a run, deterministic state machine (45s)

```bash
make demo-fake
```

Shows `RunCreated → AttemptStarted → ReasoningCompleted → VerificationPassed →
RunSucceeded`, then pause/resume state recovery — all from a pure, deterministic
reducer, no DB/model.

## 1:15–2:15 — Verification-driven repair: the core loop (60s)

```bash
make e2e-recorded
```

Patch v1: unit tests pass **but architecture fails** → structured evidence →
bounded repair → patch v2 → all verifiers pass → **Succeeded**. Note the wired
controller line: the verdict flows through the state machine, and v1/v2 are bound
to distinct workspace digests.

## 2:15–3:00 — Crash recovery & fencing (45s)

```bash
make demo-recover        # restart mid-run, resume from PostgreSQL, seq contiguous
make chaos-worker-kill   # worker A killed, B takes over, stale A fenced out
```

## 3:00–3:30 — Fault injection, bounded (30s)

```bash
make e2e-chaos
```

Tool 503 / timeout / invalid + worker-kill injected; metrics come from a REAL
wired run (`reconciles=… repair_rounds=3 runs_failed=1`) — bounded, no loop.

## 3:30–4:00 — Sandbox isolation (30s)

```bash
make demo-sandbox
```

Original repo digest identical before/after; non-root uid, network blocked,
traversal + host-tool denied and audited.

## 4:00–4:30 — Trace & replay (30s)

```bash
make e2e-replay
```

Pure event replay (no model/tool) → Succeeded; a tampered stream is detected and
the divergence is localized to the exact event.

## 4:30–5:00 — Honest A/B & limits (30s)

```bash
make experiment
```

Harness OFF hid N false successes; Harness ON let 0 through — **and** the report
shows the cost (extra reconciles, repair rounds, latency). Close on the honest
limitations: Docker ≠ hardened multi-tenant boundary; not exactly-once; live
model is optional/manual.
