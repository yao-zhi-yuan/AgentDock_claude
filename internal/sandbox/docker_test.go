package sandbox

import (
	"strings"
	"testing"
	"time"
)

// The hardened docker run args must encode every security constraint from
// plan §13.2. This asserts the flags without needing Docker.
func TestDockerRunArgsSecurityFlags(t *testing.T) {
	s := &dockerSandbox{
		provider: NewDockerProvider(),
		wt:       &worktree{dir: "/tmp/ws-xyz"},
		image:    "golang:1.22-alpine",
		limits:   DefaultLimits(),
		name:     "agentdock-sbx-test",
	}
	args := s.dockerRunArgs([]string{"go", "test", "./..."})
	joined := strings.Join(args, " ")

	mustContain := []string{
		"run --rm",
		"--user 65534:65534",
		"--cap-drop ALL",
		"--security-opt no-new-privileges",
		"--read-only",
		"--tmpfs /tmp:rw,size=16m,mode=1777",
		"-v /tmp/ws-xyz:/workspace:rw",
		"-w /workspace",
		"--network none",
		"--pids-limit 128",
		"--memory 536870912",
		"--cpus 1",
	}
	for _, want := range mustContain {
		if !strings.Contains(joined, want) {
			t.Fatalf("docker args missing %q\nfull: %s", want, joined)
		}
	}
	// The image and argv come last, in order.
	if !strings.HasSuffix(joined, "golang:1.22-alpine go test ./...") {
		t.Fatalf("image/argv not at tail: %s", joined)
	}
}

// When network is explicitly allowed, --network none must NOT be present.
func TestDockerRunArgsNetworkAllowed(t *testing.T) {
	lim := DefaultLimits()
	lim.Network = true
	s := &dockerSandbox{provider: NewDockerProvider(), wt: &worktree{dir: "/w"}, image: "img", limits: lim, name: "n"}
	joined := strings.Join(s.dockerRunArgs([]string{"true"}), " ")
	if strings.Contains(joined, "--network none") {
		t.Fatalf("network allowed but got --network none: %s", joined)
	}
}

// The capped buffer truncates at the cap and flags truncation, while reporting
// the full length to the writer so the process is not blocked.
func TestCappedBufferTruncates(t *testing.T) {
	c := &cappedBuffer{cap: 10}
	n, _ := c.Write([]byte("0123456789ABCDEF")) // 16 bytes into a 10 cap
	if n != 16 {
		t.Fatalf("Write reported %d, want 16 (must not block the process)", n)
	}
	if !c.truncated {
		t.Fatalf("buffer should be marked truncated")
	}
	if got := string(c.Bytes()); got != "0123456789" {
		t.Fatalf("stored %q, want first 10 bytes", got)
	}
	// Further writes stay truncated and store nothing more.
	c.Write([]byte("more"))
	if got := string(c.Bytes()); got != "0123456789" {
		t.Fatalf("stored %q after overflow, want unchanged", got)
	}
}

func TestDefaultLimitsAreBounded(t *testing.T) {
	l := DefaultLimits()
	if l.Network {
		t.Fatalf("default limits must disable network")
	}
	if l.CommandTimeout <= 0 || l.MemoryBytes <= 0 || l.PIDs <= 0 || l.MaxOutputBytes <= 0 {
		t.Fatalf("default limits must all be bounded/positive: %+v", l)
	}
	_ = 1 * time.Second
}
