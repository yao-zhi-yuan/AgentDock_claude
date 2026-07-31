package tools

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// All example scenario specs must be valid YAML (plan §17.2 six fixed scenarios).
func TestScenarioYAMLParse(t *testing.T) {
	dir := "../../examples/scenarios"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read scenarios: %v", err)
	}
	count := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		count++
	}
	if count < 6 {
		t.Fatalf("expected >=6 scenarios, got %d", count)
	}
}
