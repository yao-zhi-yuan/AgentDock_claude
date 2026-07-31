package tools

import (
	"errors"
	"testing"
	"time"
)

func TestDefaultContractsValidate(t *testing.T) {
	cs := DefaultContracts()
	if len(cs) != 5 {
		t.Fatalf("expected 5 default tools, got %d", len(cs))
	}
	for _, c := range cs {
		if err := c.Validate(); err != nil {
			t.Fatalf("default contract %s invalid: %v", c.Name, err)
		}
	}
	// The registry indexes them all.
	r, err := NewRegistry(cs)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	for _, name := range []string{"repo.list", "repo.read", "repo.search", "repo.apply_patch", "repo.test"} {
		if _, ok := r.Lookup(name); !ok {
			t.Fatalf("registry missing %s", name)
		}
	}
	// There is no host shell tool (plan §13.3 "no arbitrary host shell").
	if _, ok := r.Lookup("host.shell"); ok {
		t.Fatalf("registry must not offer host.shell")
	}
}

func TestContractValidateRejectsMalformed(t *testing.T) {
	base := Contract{
		Name: "x", Version: "1", Capabilities: []Capability{CapReadFS},
		Timeout: time.Second, MaxOutput: 1024,
	}
	// missing name
	bad := base
	bad.Name = ""
	if err := bad.Validate(); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("empty name should be invalid")
	}
	// read-only but requests write
	bad = base
	bad.ReadOnly = true
	bad.Capabilities = []Capability{CapReadFS, CapWriteFS}
	if err := bad.Validate(); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("read-only + write_fs should be invalid")
	}
	// network capability disagrees with AllowNetwork
	bad = base
	bad.Capabilities = []Capability{CapReadFS, CapNetwork}
	bad.AllowNetwork = false
	if err := bad.Validate(); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("network cap without AllowNetwork should be invalid")
	}
	// zero timeout
	bad = base
	bad.Timeout = 0
	if err := bad.Validate(); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("zero timeout should be invalid")
	}
}

func TestRegistryRejectsDuplicate(t *testing.T) {
	c := Contract{Name: "dup", Version: "1", Capabilities: []Capability{CapReadFS}, Timeout: time.Second, MaxOutput: 1}
	if _, err := NewRegistry([]Contract{c, c}); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("duplicate tool name should fail registry")
	}
}

func TestContractPolicyFor(t *testing.T) {
	c := Contract{Name: "repo.read", Version: "1", Capabilities: []Capability{CapReadFS}, Timeout: time.Second, MaxOutput: 1}
	// No AllowedPaths on the contract -> inherit run defaults.
	p := c.PolicyFor([]string{"internal/"})
	if len(p.AllowedPaths) != 1 || p.AllowedPaths[0] != "internal/" {
		t.Fatalf("PolicyFor should inherit run defaults, got %v", p.AllowedPaths)
	}
	if p.AllowNetwork {
		t.Fatalf("default policy must not allow network")
	}
}
