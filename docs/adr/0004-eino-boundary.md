# ADR 0004: Eino boundary

- Status: Accepted (phase 0)
- Date: 2026-07-30
- Deciders: AgentDock Verify authors
- Related: [architecture.md](../architecture.md), plan §3.2, §14

## Context

Eino is the agent/model framework this runtime is built to serve. Eino already
provides a Runner, interrupts, tool calling, and streaming. So two questions must
be answered up front:

1. **Where exactly does Eino stop and this runtime start?**
2. **If Eino already has a Runner/Interrupt, why build a separate runtime at
   all?** (This is interview question §21.1.)

## Decision

**Eino is confined to an adapter package (`internal/reasoner`) behind a
`Reasoner` interface. The controller never imports Eino's concrete agent-state
types.**

Eino owns: ChatModel, Message, tool calling, streaming, token/usage, and
agent-internal event adaptation.

AgentDock Verify owns: managed Run lifecycle; Session/Run/Event persistence;
Worker Lease; Checkpoint/Resume; Tool Contract; Sandbox; Policy; Verifier; Fault
Injection; Trace/Replay/Audit.

The `Reasoner` interface is the entire contract:

```text
Reasoner input:  messages, available tool contracts, task summary,
                 current failure evidence, budget
Reasoner output: a normalized stream of {TextDelta, ToolCall, Usage, Finish, Error}
```

Three implementations satisfy it: `FakeReasoner` (deterministic, no creds),
`EinoReasoner` (live model, adapter-only), `ReplayReasoner` (cassette-backed).
Because the controller speaks only this vocabulary, swapping implementations
requires **zero** controller changes, and CI never needs model credentials.

## Why a separate runtime when Eino has Runner/Interrupt

Eino's Runner orchestrates an agent **within a process**. It does not provide:

- a durable, authoritative **event log** as the source of truth (ADR 0001);
- **cross-process** crash recovery via reduce-and-reconcile;
- **worker leases + fencing tokens** so a stale worker cannot corrupt a run;
- **deterministic verification** that gates "success" independent of the agent's
  self-report;
- **Docker sandbox + policy** isolating untrusted tool execution;
- **fault injection, OTel trace, and Event/Execution replay** as first-class
  operations.

Eino answers "how does the agent think and call tools." AgentDock Verify answers
"how do we run that agent safely, durably, and verifiably as a managed service."
They are complementary layers, not competitors. Keeping Eino behind an adapter
is what lets us make that claim credibly — the managed properties do not depend
on any Eino internal.

## Consequences

Positive:

- **Eino is replaceable** — provably, via Fake/Replay drop-ins.
- CI is credential-free; live model use is a separate, optional path
  (`make e2e-live`, phase 8).
- The controller's correctness tests never depend on a real model.

Negative / costs:

- The adapter must normalize Eino's streaming/tool-call/usage/error shapes into
  our vocabulary, and classify provider errors — real adapter work in phase 5.
- Some Eino features that don't map to the `Reasoner` contract are intentionally
  not surfaced.

## Guardrails (enforced from phase 5)

- The controller package must not `import` Eino agent-state types.
- The Eino adapter lives only in `internal/reasoner`.
- The project must not be a fork of an Eino example dressed up as a runtime; the
  runtime is the contribution, Eino is a dependency behind an interface.
