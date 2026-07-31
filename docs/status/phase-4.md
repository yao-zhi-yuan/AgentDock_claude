# Phase 4 — Docker Sandbox, Worktree & Policy

Status: **Gate 4 PASSED**. Plan §13.

All code reading/editing/testing now happens inside a one-shot, hardened sandbox
over a private git worktree, so the user's original repository is never touched.

## Executive summary

- `internal/policy`: pure path-normalization + traversal defense, allowlist, and
  network gate — the security-critical checks, exhaustively unit-tested without a
  container.
- `internal/tools`: Tool Contract (§13.3) with the 5-tool first version
  (`repo.list/read/search/apply_patch/test`, no host shell) + a `Guard` that
  enforces contract/policy and audits every denial.
- `internal/audit`: structured audit sink (every refusal → an audit record).
- `internal/sandbox`: `Sandbox`/`Provider` interfaces, git-worktree provider,
  and a Docker sandbox — non-root, read-only rootfs, writable workspace,
  `--network none`, CPU/mem/PID/timeout/output caps, `Destroy` cleanup.
- 12 Docker integration/security tests + demo (`make demo-sandbox`) proving the
  original repo is byte-for-byte unchanged.

## Files added / modified

Added:
- `internal/policy/policy.go`, `policy_test.go` — NormalizeRel, CheckPath,
  CheckNetwork; traversal/absolute/allowlist tests.
- `internal/tools/contract.go`, `contract_test.go` — Contract, Validate,
  DefaultContracts (5 tools), Registry.
- `internal/tools/guard.go`, `guard_test.go` — Guard (policy enforcement +
  audit) and denial-audited tests.
- `internal/audit/audit.go`, `audit_test.go` — Record, Kind, MemSink.
- `internal/sandbox/sandbox.go` — Sandbox/Provider interfaces, Limits, ExecResult.
- `internal/sandbox/worktree.go` — git worktree provider, DirDigest, GitStatus.
- `internal/sandbox/docker.go`, `docker_test.go` — DockerProvider, hardened
  run-args, capped output buffer; flag/truncation unit tests.
- `internal/sandbox/security_integration_test.go` — 8 Docker security tests.
- `cmd/agentdock/sandbox.go` — `demo sandbox`.

Modified:
- `Makefile` — real `sandbox-security-test`, `demo-sandbox`.
- `cmd/agentdock/demo.go` — register `demo sandbox`.

## Design decisions

- **Docker CLI, not the SDK.** Docker is already a project dependency (compose);
  shelling out to `docker run` keeps the dependency surface minimal (§4). The
  hardened arg list is a pure function (`dockerRunArgs`) so the security flags are
  unit-asserted without a daemon.
- **Container per Exec with `--rm`.** A crashed command never leaves a container;
  `Destroy` additionally force-removes by name and prunes the worktree.
- **Single traversal choke point.** `policy.NormalizeRel` is the one definition of
  "safe workspace-relative path"; both the policy check and (future) path resolver
  use it, so there is one audited rule. Backslashes are folded before the
  slash-based escape check so Windows-style `..\..` cannot slip past.
- **No host shell tool** (§13.3). The tool set is exactly the 5 repo.* tools;
  `repo.test` runs a bounded command *inside* the sandbox, never on the host.
- **Digest excludes `.git`.** `DirDigest` proves tracked content is unchanged; VCS
  bookkeeping legitimately changes when a worktree is added/removed.

## Acceptance commands — real exit codes

| Command | Exit | Key output |
|---|---|---|
| `go test ./internal/policy/... ./internal/tools/...` | 0 | both `ok` (traversal/allowlist/contract/guard) |
| `go test -tags=integration ./internal/sandbox/...` | 0 | `ok` — 12 tests incl. all security cases |
| `make sandbox-security-test` | 0 | policy+tools+sandbox all `ok` |
| `make demo-sandbox` | 0 | `demo-sandbox: OK`, original repo unchanged=true |
| `make lint` | 0 | `lint: OK` |
| `make test` (regression) | 0 | all packages `ok` |
| `go test -race ./internal/policy/... ./internal/tools/... ./internal/sandbox/... ./internal/audit/...` | 0 | race clean |
| `git diff --check` | 0 | (no whitespace errors) |

### §13.4 negative/security cases → tests (all PASS)

| Requirement | Test |
|---|---|
| `../` traversal denied | `TestNormalizeRelRejectsTraversalAndAbsolute`, `TestGuardTraversalAudited` |
| absolute host path denied | same + `TestGuardAbsolutePathAudited` |
| symlink-style escape denied | covered by NormalizeRel (`..` collapse) + allowlist prefix check |
| network request fails | `TestSandboxNetworkDenied` |
| timeout process killed | `TestSandboxCommandTimeout` |
| fork bomb hit by PID limit | `TestSandboxForkBombContainedByPIDLimit` |
| oversized output truncated + audited | `TestSandboxOutputTruncated`, `TestCappedBufferTruncates`, `Guard.AuditExecResult` |
| container user not root | `TestSandboxRunsNonRoot` (uid 65534) |
| rootfs not writable | `TestSandboxReadOnlyRootWritableWorkspace` |
| workspace writable | same |
| Destroy cleans container + worktree | `TestDestroyCleansWorktree` |
| original repo + git status unchanged | `TestOriginalRepoUnchangedAfterSandbox` |

### `make demo-sandbox` real output (abridged)

```
[1] original repo digest: 6d72501d53485e91…
[2] policy denied traversal read -> ... escapes workspace root ...
    policy rejected unknown tool host.shell -> unknown tool "host.shell"
    audit records so far: 2 (traversal=1, tool_rejected=1)
[3] container uid: 65534 (non-root); network egress: ... Network unreachable / BLOCKED
[4] sandbox destroyed; original repo digest: 6d72501d53485e91…
original repo unchanged: true   git status clean: true
demo-sandbox: OK
```

## Gate 4 checklist (§13.6)

- [x] Original repo zero modifications (`TestOriginalRepoUnchangedAfterSandbox`, demo)
- [x] Security negative cases pass (traversal, absolute, network, timeout, fork bomb, truncation, non-root, ro-rootfs)
- [x] Every tool has a Contract (`DefaultContracts` validated; registry rejects unknowns)
- [x] Every refusal has an Audit event (`Guard` emits; `TestGuard*Audited`)
- [x] README states Docker ≠ strong multi-tenant isolation (README §Security boundary, threat-model.md)
- [x] No regression: phases 1-3 acceptance still pass

## Known limitations

1. **macOS 26 + Go 1.22 linker.** Commands linking pgx/CLI deps run through
   make / `-ldflags=-linkmode=external` (documented since phase 0). The pure
   policy/tools/sandbox unit tests run under a bare `go test`; the demo binary
   needs the flag.
2. **Docker is not a hardened multi-tenant boundary.** Non-root + ro-rootfs +
   dropped caps + resource limits raise the bar but do not stop a kernel/container
   escape. Stated in README and threat-model; not claimed otherwise.
3. **Env allowlist forwards names, not host values.** `filterEnv` passes only the
   explicitly allowlisted variable names; the MVP does not inject secret values,
   keeping the sandbox hermetic. A credential proxy is explicitly out of scope (§2.2).
4. **`repo.*` tool *execution bodies* are contracts + guard only in phase 4.** The
   tools are declared, policy-enforced, and audited; wiring them to a reasoner's
   tool-call loop is phase 5/6. `repo.test` runs a bounded command in the sandbox
   (exercised by the integration suite); apply_patch/read/search bodies land with
   the coding agent.

## Not implemented (correctly deferred)

No Eino / real model (phase 5), no verifier/repair (phase 6). `go list -deps`
shows no eino imports; sandbox uses only the docker CLI + stdlib + git.

## Independent review resolution

An independent read-only security review of the phase-4 commit raised one High:

- **[High] §13.4 "symbolic link escape is rejected" was claimed but had no code or
  test.** `NormalizeRel` is pure string cleaning and cannot catch a symlink escape
  (a lexically-legal `internal/link` can point at `/etc` at runtime). Resolved by
  adding `policy.ResolveInRoot(root, rel)`: it normalizes, then `EvalSymlinks` the
  longest existing ancestor and rejects any path whose real location leaves the
  symlink-resolved root with `ErrTraversal`. Wired into enforcement via
  `tools.Guard.CheckCallInRoot`, which audits an escape as `path_traversal`.
  Tests: `TestResolveInRootRejectsSymlinkEscape`, `TestResolveInRootAcceptsInRoot`,
  `TestResolveInRootRejectsLexicalEscape`, `TestGuardCheckCallInRootSymlinkEscapeAudited`,
  `TestGuardCheckCallInRootResolvesInRoot` (real symlinks created on disk).

- **[Low] timeout kill uses a background context + `rm -f` fallback alongside
  `--rm`.** Acknowledged as adequate defense-in-depth; `TestSandboxCommandTimeout`
  confirms prompt termination and no container leak was observed.

Container-level defense-in-depth note: even without the path-layer check, the
sandbox mounts only the private worktree, so a symlink to a host path is not
resolvable inside the container (the host path is not mounted). The path-layer
`ResolveInRoot` adds the host-side guard for when tool bodies resolve paths
before handing them to the sandbox.
