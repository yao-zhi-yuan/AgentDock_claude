# Phase 8 — System Acceptance, Quantitative Experiments & Open-Source Delivery

Status: **Gate 8 PASSED**. Plan §17.

Feature work stops here; this phase turns the existing capabilities into credible
engineering evidence and an open-sourceable, honestly-scoped project.

## Executive summary

- 6 fixed scenario specs (§17.2) covering normal pass, fix-after-fail, arch-fail,
  tool 503, tool timeout, worker-kill, scope violation — all valid YAML (regression
  test) .
- `make experiment`: honest A/B (Harness On vs Off) reporting both the wins (0
  false successes vs N) AND the costs (extra reconciles, repair rounds, latency).
- Performance acceptance (§17.4): 10 concurrent runs / 2 workers converge over
  PostgreSQL with contiguous logs; lease-contention on one run converges.
- `make security-test` (§17.5): policy/traversal + redaction + credential-scan.
- Full unified acceptance surface (§17.6) green.
- Open-source delivery: README completed (Quickstart, Recorded/Live modes, fault
  demo, trace, relation to CI/AgentOps), CONTRIBUTING, SECURITY, 5-minute demo
  script; internal-info/credential hygiene clean.

## Files added / modified

Added:
- `cmd/agentdock/experiment.go` — `experiment ab` (Harness On/Off, honest costs).
- `internal/controller/perf_integration_test.go` — 10-run/2-worker + contention.
- `internal/tools/scenario_parse_test.go` — all scenarios parse, ≥6 required.
- `examples/scenarios/{tool-503-bounded-retry,tool-timeout-cancel,worker-kill-recovery,scope-violation-blocked}.yaml`.
- `CONTRIBUTING.md`, `SECURITY.md`, `docs/demo.md`.

Modified:
- `Makefile` — real `security-test`, `experiment`.
- `cmd/agentdock/main.go` — register `experiment`.
- `README.md` — finished Quickstart, Recorded/Live modes, fault/trace, A/B,
  relation to CI/AgentOps/agent-infra, roadmap marked done, docs list.

## A/B experiment — honest metrics (`make experiment`)

```
Harness OFF (trust agent self-report): reported success 7/8, FALSE successes 2
Harness ON  (verifier-decided):        true success 5/8, false successes 0, blocked 2
Harness COST: extra reconcile cycles 59 / 8 runs, repair rounds 9, + latency
headline: Harness OFF hid 2 false successes; Harness ON let 0 through.
```

The cost line is intentional (plan §17.3 "must not show only favorable data").

## Acceptance commands — real exit codes

Default surface (no DB/model needed), all exit 0:

| Command | Exit |
|---|---|
| `make doctor` | 0 |
| `make lint` | 0 |
| `make test` | 0 |
| `make test-race` | 0 |
| `make security-test` | 0 |
| `make e2e-recorded` | 0 |
| `make e2e-replay` | 0 |
| `make e2e-chaos` | 0 |
| `make experiment` | 0 |
| `git diff --check` | 0 |

DB + docker surface (compose postgres up + migrate), all exit 0:

| Command | Exit |
|---|---|
| `make test-integration` (store + controller + lease + perf) | 0 |
| `make test-rebuild-state` | 0 |
| `make test-chaos` | 0 |
| `make sandbox-security-test` | 0 |
| `make demo-recover` | 0 |

### Performance (§17.4) real output

```
perf: 10 concurrent runs / 2 workers converged in ~41ms  (contiguous logs, no corruption)
```

## Open-source hygiene (§17.7)

- No internal domains (`goproxy.byted` / `.byted.org` / `.bytedance.net`): scan clean.
- No real credentials: `.env.example` uses a throwaway local password and a blank
  `OPENAI_API_KEY`; the only `api_key=` occurrence is a *fixture inside a redaction
  test* proving Redact strips it.
- `github.com/bytedance/{gopkg,sonic}` are public OSS **transitive** deps of Eino,
  not internal code (indirect in go.mod).
- LICENSE (MIT), CONTRIBUTING, SECURITY present; README states scope honestly
  (Docker ≠ hardened multi-tenant; not exactly-once).

## Gate 8 checklist (§17.9)

- [x] All default acceptance commands pass (surface above, all exit 0)
- [x] Recorded demo runs in a clean environment (no credentials: `make e2e-recorded`,
  `make demo-fake`, `make experiment` need no DB/model)
- [x] README has no production-scale exaggeration (scope + limits stated; costs shown)
- [x] Internal info cleaned (scan clean; only public OSS deps + test fixtures)
- [x] Failures and limits honestly recorded (each phase status has a limitations
  section; A/B shows costs; threat-model states unresolved risks)
- [x] Demo completes in 5 minutes (`docs/demo.md`, each step a real make target)
- [x] Project is in an open-sourceable state

## Known limitations (honest, project-wide)

1. **macOS 26 + Go 1.22 linker workaround** everywhere pgx/OTel/cgo is linked
   (`-ldflags=-linkmode=external`, applied by make). A no-op on other platforms.
2. **Docker is not a hardened multi-tenant boundary** (SECURITY.md, threat-model).
3. **Not exactly-once** — effectively-once for scoped idempotent actions (§3.4).
4. **Live model path is manual/optional**, never in CI; the reasoner defaults to
   Fake/Replay. `make e2e-live` remains a placeholder for the manual step.
5. **OTel export is in-memory by default**; live Jaeger is optional (compose
   services commented) and out of the MVP demo path.
6. **The coding-agent tool-execution-under-fault full loop** is demonstrated via
   the wired controller + real verifier/repair/telemetry; a single monolithic
   "live agent edits real files in a sandbox under injected faults" e2e is left as
   a natural extension (the components are all present and individually tested).
7. **Author commit identity** may carry a corporate email from the dev machine's
   git config; before publishing externally, scrub author history
   (`git filter-repo`) — not done automatically here to avoid rewriting history
   without explicit request.

## Project complete

All eight phases (0–8) are implemented, each with a `docs/status/phase-N.md`
report and real acceptance evidence. Phases 3, 4, 6, and 7 additionally underwent
an independent read-only review whose findings were fixed and re-verified.
