package domain

// EventType enumerates the event kinds. The frozen minimal event set lives in
// docs/event-model.md; phase 1 lands the subset needed to drive the fake loop
// from creation to Succeeded, plus the pause/resume/cancel control events. The
// remaining types (leasing, workspace, tool-call, repair, approval, checkpoint)
// are declared as constants so later phases add behavior without renaming.
type EventType string

const (
	// Lifecycle / control (implemented in phase 1).
	EventRunCreated             EventType = "RunCreated"
	EventRunDesiredStateChanged EventType = "RunDesiredStateChanged"
	EventAttemptStarted         EventType = "AttemptStarted"
	EventReasoningPlanned       EventType = "ReasoningPlanned"
	EventReasoningCompleted     EventType = "ReasoningCompleted"
	EventVerificationPlanned    EventType = "VerificationPlanned"
	EventVerificationPassed     EventType = "VerificationPassed"
	EventVerificationFailed     EventType = "VerificationFailed"
	EventRunSucceeded           EventType = "RunSucceeded"
	EventRunFailed              EventType = "RunFailed"
	EventRunCancelled           EventType = "RunCancelled"

	// Declared now, given behavior in later phases (kept for a stable contract).
	EventLeaseAcquired             EventType = "LeaseAcquired"
	EventLeaseRenewed              EventType = "LeaseRenewed"
	EventLeaseExpired              EventType = "LeaseExpired"
	EventWorkspaceProvisionPlanned EventType = "WorkspaceProvisionPlanned"
	EventWorkspaceProvisioned      EventType = "WorkspaceProvisioned"
	EventToolCallPlanned           EventType = "ToolCallPlanned"
	EventToolCallCompleted         EventType = "ToolCallCompleted"
	EventToolCallFailed            EventType = "ToolCallFailed"
	EventPatchProduced             EventType = "PatchProduced"
	EventRepairScheduled           EventType = "RepairScheduled"
	EventApprovalRequested         EventType = "ApprovalRequested"
	EventApprovalResolved          EventType = "ApprovalResolved"
	EventCheckpointSaved           EventType = "CheckpointSaved"
)

// Payload carries event-specific, deterministic data. Every field the reducer
// reads must be captured on the event itself — the reducer never derives values
// from time.Now, rand, or the network (plan §3.3, §10.3). Timestamps and IDs
// are injected by the caller and travel on the event/payload, not computed
// inside Reduce.
type Payload struct {
	// RunCreated
	ScenarioID string `json:"scenario_id,omitempty"`
	SpecHash   string `json:"spec_hash,omitempty"`

	// RunDesiredStateChanged
	Desired DesiredState `json:"desired,omitempty"`

	// AttemptStarted
	AttemptNumber int `json:"attempt_number,omitempty"`

	// ReasoningCompleted — the reasoner's proposed outcome, already normalized.
	ReasoningSummary string `json:"reasoning_summary,omitempty"`

	// VerificationFailed / RunFailed
	Reason string `json:"reason,omitempty"`

	// VerificationPassed / VerificationFailed binding (plan §3.5): a verification
	// verdict is tied to the exact tree it ran against and the verifier version,
	// so a later code change (new digest) means the old verdict no longer matches
	// the current attempt. The reducer does not branch on these — they exist so
	// the authoritative log carries the evidence binding for audit/replay.
	WorkspaceDigest string `json:"workspace_digest,omitempty"`
	VerifierVersion string `json:"verifier_version,omitempty"`
}

// Event is one durable fact in a run's log (plan §6.2). Seq is a per-run gapless
// sequence assigned by the store. IdempotencyKey de-duplicates appends. The
// reducer treats the event stream as the single source of truth.
type Event struct {
	RunID          string    `json:"run_id"`
	Seq            int       `json:"seq"`
	Type           EventType `json:"event_type"`
	Payload        Payload   `json:"payload"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	CausationID    string    `json:"causation_id,omitempty"`
	CorrelationID  string    `json:"correlation_id,omitempty"`
	WorkerID       string    `json:"worker_id,omitempty"`
	FencingToken   int64     `json:"fencing_token,omitempty"`
	// CreatedAt is an injected timestamp (RFC3339 string to keep the reducer
	// clock-free and the value trivially comparable). The reducer never reads
	// it for control flow; it exists for audit/ordering only.
	CreatedAt string `json:"created_at,omitempty"`
}
