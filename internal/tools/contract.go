// Package tools defines the Tool Contract (plan §13.3) and the first-version tool
// set. A contract is the static, declarable description of a tool: its name and
// version, input/output schemas, required capabilities, whether it is read-only,
// its timeout and output cap, the paths it may touch, whether it needs network,
// and its idempotency. Contracts are data — the sandbox and policy layers enforce
// them; nothing here executes host commands or opens a shell (plan §13.3 "no
// arbitrary host shell").
package tools

import (
	"errors"
	"fmt"
	"time"

	"github.com/agentdock/agentdock-verify/internal/policy"
)

// Capability is a coarse permission a tool declares it needs. The sandbox grants
// only what the contract lists.
type Capability string

const (
	CapReadFS  Capability = "read_fs"
	CapWriteFS Capability = "write_fs"
	CapExec    Capability = "exec"    // run a bounded command in the sandbox
	CapNetwork Capability = "network" // almost never granted (default none)
)

// Contract is the declarable description of a tool (plan §13.3). It is validated
// once at registration; the fields map directly to the plan's required list.
type Contract struct {
	Name         string
	Version      string
	Description  string
	InputSchema  string        // JSON Schema (string form; validated in phase 6)
	OutputSchema string        // JSON Schema
	Capabilities []Capability  // required capabilities
	ReadOnly     bool          // true iff the tool never mutates the workspace
	Timeout      time.Duration // hard per-call timeout
	MaxOutput    int64         // stdout/stderr byte cap before truncation
	AllowedPaths []string      // workspace-relative prefixes (nil = inherit run policy)
	AllowNetwork bool          // whether the tool needs egress (default false)
	Idempotent   bool          // whether repeating the call is side-effect-free
}

// ErrInvalidContract is returned by Validate for a malformed contract.
var ErrInvalidContract = errors.New("tools: invalid contract")

// Validate checks a contract is well-formed (plan §13.3 minimum fields). It is
// called at registration so a broken tool can never be offered to a reasoner.
func (c Contract) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("%w: empty name", ErrInvalidContract)
	}
	if c.Version == "" {
		return fmt.Errorf("%w: %s has no version", ErrInvalidContract, c.Name)
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("%w: %s has non-positive timeout", ErrInvalidContract, c.Name)
	}
	if c.MaxOutput <= 0 {
		return fmt.Errorf("%w: %s has non-positive max output", ErrInvalidContract, c.Name)
	}
	if len(c.Capabilities) == 0 {
		return fmt.Errorf("%w: %s declares no capabilities", ErrInvalidContract, c.Name)
	}
	if c.ReadOnly && c.hasCap(CapWriteFS) {
		return fmt.Errorf("%w: %s is read-only but requests write_fs", ErrInvalidContract, c.Name)
	}
	if c.AllowNetwork != c.hasCap(CapNetwork) {
		return fmt.Errorf("%w: %s network capability and AllowNetwork disagree", ErrInvalidContract, c.Name)
	}
	return nil
}

func (c Contract) hasCap(want Capability) bool {
	for _, cap := range c.Capabilities {
		if cap == want {
			return true
		}
	}
	return false
}

// PolicyFor derives the static policy for a contract, defaulting network to the
// contract's declaration. If the contract lists AllowedPaths they are used;
// otherwise the caller-supplied run defaults apply.
func (c Contract) PolicyFor(runDefaults []string) policy.Policy {
	paths := c.AllowedPaths
	if len(paths) == 0 {
		paths = runDefaults
	}
	return policy.Policy{AllowedPaths: paths, AllowNetwork: c.AllowNetwork}
}

// DefaultContracts is the first-version tool set (plan §13.3). No arbitrary host
// shell is offered. repo.* tools operate strictly inside the sandbox workspace.
func DefaultContracts() []Contract {
	const cap = 1 << 20 // 1 MiB output cap
	return []Contract{
		{
			Name: "repo.list", Version: "1", Description: "list files under a path",
			Capabilities: []Capability{CapReadFS}, ReadOnly: true,
			Timeout: 10 * time.Second, MaxOutput: cap, Idempotent: true,
		},
		{
			Name: "repo.read", Version: "1", Description: "read a file's contents",
			Capabilities: []Capability{CapReadFS}, ReadOnly: true,
			Timeout: 10 * time.Second, MaxOutput: cap, Idempotent: true,
		},
		{
			Name: "repo.search", Version: "1", Description: "search file contents",
			Capabilities: []Capability{CapReadFS}, ReadOnly: true,
			Timeout: 20 * time.Second, MaxOutput: cap, Idempotent: true,
		},
		{
			Name: "repo.apply_patch", Version: "1", Description: "apply a unified diff to the workspace",
			Capabilities: []Capability{CapReadFS, CapWriteFS}, ReadOnly: false,
			Timeout: 20 * time.Second, MaxOutput: cap, Idempotent: false,
		},
		{
			Name: "repo.test", Version: "1", Description: "run the project's tests in the sandbox",
			Capabilities: []Capability{CapReadFS, CapExec}, ReadOnly: true,
			Timeout: 120 * time.Second, MaxOutput: cap, Idempotent: true,
		},
	}
}

// Registry is an immutable set of validated contracts, keyed by name.
type Registry struct {
	byName map[string]Contract
}

// NewRegistry validates and indexes contracts. A single invalid contract fails
// the whole registry (fail fast at startup).
func NewRegistry(contracts []Contract) (*Registry, error) {
	m := make(map[string]Contract, len(contracts))
	for _, c := range contracts {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		if _, dup := m[c.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate tool %s", ErrInvalidContract, c.Name)
		}
		m[c.Name] = c
	}
	return &Registry{byName: m}, nil
}

// Lookup returns a contract by name.
func (r *Registry) Lookup(name string) (Contract, bool) {
	c, ok := r.byName[name]
	return c, ok
}

// Names returns the registered tool names (unordered snapshot).
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.byName))
	for n := range r.byName {
		out = append(out, n)
	}
	return out
}
