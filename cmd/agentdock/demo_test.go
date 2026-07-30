package main

import (
	"bytes"
	"strings"
	"testing"
)

// The demo-fake output must contain the plan §10.5 event sequence in order:
// RunCreated -> AttemptStarted -> ReasoningCompleted -> VerificationPassed ->
// RunSucceeded, followed by a pause/resume recovery scenario ending Succeeded.
func TestDemoFakeOutputSequence(t *testing.T) {
	var buf bytes.Buffer
	root := newRootCmd()
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs([]string{"demo", "fake"})
	if err := root.Execute(); err != nil {
		t.Fatalf("demo fake: %v\noutput:\n%s", err, buf.String())
	}
	out := buf.String()

	wantOrder := []string{
		"RunCreated",
		"AttemptStarted",
		"ReasoningCompleted",
		"VerificationPassed",
		"RunSucceeded",
	}
	idx := 0
	for _, line := range strings.Split(out, "\n") {
		if idx < len(wantOrder) && strings.Contains(line, "event: "+wantOrder[idx]) {
			idx++
		}
	}
	if idx != len(wantOrder) {
		t.Fatalf("event sequence incomplete: matched %d/%d in order\noutput:\n%s", idx, len(wantOrder), out)
	}

	for _, must := range []string{
		"paused:",
		"0 side effects",
		"resumed:",
		"demo-fake: OK",
	} {
		if !strings.Contains(out, must) {
			t.Fatalf("demo output missing %q\noutput:\n%s", must, out)
		}
	}
}

// The CLI run lifecycle works end to end over the JSON store: create, step to
// completion, get.
func TestCLIRunLifecycle(t *testing.T) {
	dir := t.TempDir()

	exec := func(args ...string) (string, error) {
		var buf bytes.Buffer
		root := newRootCmd()
		root.SetOut(&buf)
		root.SetErr(&buf)
		full := append([]string{"--store", dir}, args...)
		root.SetArgs(full)
		err := root.Execute()
		return buf.String(), err
	}

	if out, err := exec("run", "create", "cli-run"); err != nil {
		t.Fatalf("create: %v (%s)", err, out)
	}
	out, err := exec("run", "step", "cli-run", "--all")
	if err != nil {
		t.Fatalf("step: %v (%s)", err, out)
	}
	if !strings.Contains(out, "status=Succeeded") {
		t.Fatalf("run did not reach Succeeded:\n%s", out)
	}

	get, err := exec("run", "get", "cli-run", "--events")
	if err != nil {
		t.Fatalf("get: %v (%s)", err, get)
	}
	for _, must := range []string{"RunCreated", "RunSucceeded", "status=Succeeded"} {
		if !strings.Contains(get, must) {
			t.Fatalf("get output missing %q:\n%s", must, get)
		}
	}
}

// Pause via the CLI, then reconcile, produces no progress; resume then step
// completes the run.
func TestCLIPauseResume(t *testing.T) {
	dir := t.TempDir()
	exec := func(args ...string) (string, error) {
		var buf bytes.Buffer
		root := newRootCmd()
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs(append([]string{"--store", dir}, args...))
		err := root.Execute()
		return buf.String(), err
	}

	if _, err := exec("run", "create", "pr"); err != nil {
		t.Fatal(err)
	}
	if _, err := exec("run", "step", "pr"); err != nil { // one step
		t.Fatal(err)
	}
	if out, err := exec("run", "pause", "pr"); err != nil || !strings.Contains(out, "status=Paused") {
		t.Fatalf("pause: %v (%s)", err, out)
	}
	out, err := exec("run", "step", "pr")
	if err != nil {
		t.Fatalf("step while paused: %v", err)
	}
	if !strings.Contains(out, "no-op") {
		t.Fatalf("step while paused should be no-op:\n%s", out)
	}
	if out, err := exec("run", "resume", "pr"); err != nil || !strings.Contains(out, "status=Reasoning") {
		t.Fatalf("resume: %v (%s)", err, out)
	}
	if out, err := exec("run", "step", "pr", "--all"); err != nil || !strings.Contains(out, "status=Succeeded") {
		t.Fatalf("finish: %v (%s)", err, out)
	}
}
