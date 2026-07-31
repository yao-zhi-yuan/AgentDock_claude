package verifier

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Plan is an ordered set of verifiers to run for a run. Independent verifiers run
// in parallel (plan §15.2); the aggregate outcome is "all blocking verifiers
// passed and none produced error evidence".
type Plan struct {
	verifiers []Verifier
}

// NewPlan builds a plan, rejecting duplicate verifier names so one verifier can
// never masquerade as another (integrity, plan §15.5 "a verifier's output cannot
// forge another verifier's identity").
func NewPlan(vs ...Verifier) (*Plan, error) {
	seen := map[string]struct{}{}
	for _, v := range vs {
		if _, dup := seen[v.Name()]; dup {
			return nil, fmt.Errorf("verifier: duplicate verifier name %q in plan", v.Name())
		}
		seen[v.Name()] = struct{}{}
	}
	return &Plan{verifiers: vs}, nil
}

// Report is the aggregate outcome of running a plan.
type Report struct {
	Results         []Result
	WorkspaceDigest string
	// Passed is true iff no blocking failure occurred across all verifiers.
	Passed bool
}

// AllEvidence flattens every verifier's evidence in a deterministic order.
func (r Report) AllEvidence() []Evidence {
	var out []Evidence
	for _, res := range r.Results {
		out = append(out, res.Evidence...)
	}
	return out
}

// Run executes every verifier in the plan concurrently and aggregates the
// results. Results are returned in a deterministic (verifier-name) order so the
// report is stable/replayable regardless of goroutine scheduling. The hub stamps
// each evidence with the workspace digest and verifier version if a verifier did
// not (defense-in-depth binding, plan §3.5), and enforces the integrity rule
// that a result's evidence may only carry that verifier's own name.
func (p *Plan) Run(ctx context.Context, in Input) Report {
	results := make([]Result, len(p.verifiers))
	var wg sync.WaitGroup
	wg.Add(len(p.verifiers))
	for i, v := range p.verifiers {
		go func(i int, v Verifier) {
			defer wg.Done()
			res := v.Verify(ctx, in)
			res.Verifier = v.Name()
			res.Blocking = v.Blocking()
			// Bind + enforce identity on every piece of evidence.
			for j := range res.Evidence {
				if res.Evidence[j].Verifier == "" {
					res.Evidence[j].Verifier = v.Name()
				}
				// Integrity: evidence must be attributed to the running verifier;
				// a verifier cannot forge another's identity (plan §15.5).
				res.Evidence[j].Verifier = v.Name()
				if res.Evidence[j].WorkspaceDigest == "" {
					res.Evidence[j].WorkspaceDigest = in.WorkspaceDigest
				}
				if res.Evidence[j].VerifierVersion == "" {
					res.Evidence[j].VerifierVersion = v.Version()
				}
			}
			results[i] = res
		}(i, v)
	}
	wg.Wait()

	sort.SliceStable(results, func(i, j int) bool { return results[i].Verifier < results[j].Verifier })

	passed := true
	for _, r := range results {
		if r.HasBlockingFailure() {
			passed = false
		}
	}
	return Report{Results: results, WorkspaceDigest: in.WorkspaceDigest, Passed: passed}
}
