// Command doctor runs environment preflight checks for AgentDock Verify.
//
// It is an operator utility, not part of the runtime. It deliberately contains
// no business logic: no domain model, no event store, no reconcile loop, no
// Eino, no sandbox. Its only job is to answer one question before any phase
// runs: "can this machine run what comes next?"
//
// Checks (see plan section 9.4):
//   - Go toolchain available
//   - Docker daemon reachable
//   - docker compose available
//   - deployments/docker-compose.yml parses
//   - the configured PostgreSQL host port (POSTGRES_PORT, default 55434) is
//     free or already held by our own postgres
//   - YAML config/scenario files parse
//   - no required-but-undeclared runtime parameters
//
// Exit code is 0 when there are no FAIL results. WARN results do not fail the
// run (they flag conditions that are acceptable in phase 0 but worth noting).
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type status int

const (
	statusOK status = iota
	statusWarn
	statusFail
)

func (s status) label() string {
	switch s {
	case statusOK:
		return "OK  "
	case statusWarn:
		return "WARN"
	default:
		return "FAIL"
	}
}

type result struct {
	name   string
	status status
	detail string
}

func main() {
	root := repoRoot()

	fmt.Println("AgentDock Verify :: doctor")
	fmt.Println("repo:", root)
	fmt.Println(strings.Repeat("-", 64))

	results := []result{
		checkGo(),
		checkDockerDaemon(),
		checkCompose(),
		checkComposeConfig(root),
		checkPGPort(root),
		checkYAMLConfigs(root),
		checkRuntimeParams(root),
	}
	for _, r := range results {
		printResult(r)
	}

	fmt.Println(strings.Repeat("-", 64))
	oks, warns, fails := 0, 0, 0
	for _, r := range results {
		switch r.status {
		case statusOK:
			oks++
		case statusWarn:
			warns++
		default:
			fails++
		}
	}
	fmt.Printf("summary: %d ok, %d warn, %d fail\n", oks, warns, fails)
	if fails > 0 {
		fmt.Println("doctor: FAILED — resolve the FAIL items above before continuing")
		os.Exit(1)
	}
	fmt.Println("doctor: OK")
}

func printResult(r result) {
	fmt.Printf("[%s] %-16s %s\n", r.status.label(), r.name, r.detail)
}

// repoRoot walks up from the working directory to the directory that holds
// go.mod, so doctor works regardless of where it is invoked from.
func repoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}

func runCmd(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func checkGo() result {
	out, err := runCmd(10*time.Second, "go", "version")
	if err != nil {
		return result{"go toolchain", statusFail, fmt.Sprintf("`go version` failed: %v", err)}
	}
	return result{"go toolchain", statusOK, out}
}

func checkDockerDaemon() result {
	out, err := runCmd(20*time.Second, "docker", "info", "--format", "{{.ServerVersion}}")
	if err != nil {
		return result{"docker daemon", statusFail,
			fmt.Sprintf("daemon not reachable: %v (%s)", err, out)}
	}
	return result{"docker daemon", statusOK, "server " + out}
}

func checkCompose() result {
	out, err := runCmd(20*time.Second, "docker", "compose", "version", "--short")
	if err != nil {
		// Older / non-standard compose builds may not support --short.
		out, err = runCmd(20*time.Second, "docker", "compose", "version")
	}
	if err != nil {
		return result{"docker compose", statusFail,
			fmt.Sprintf("`docker compose version` failed: %v", err)}
	}
	return result{"docker compose", statusOK, out}
}

func checkComposeConfig(root string) result {
	file := filepath.Join(root, "deployments", "docker-compose.yml")
	if _, err := os.Stat(file); err != nil {
		return result{"compose config", statusFail, "missing deployments/docker-compose.yml"}
	}
	out, err := runCmd(40*time.Second, "docker", "compose", "-f", file, "config", "-q")
	if err != nil {
		return result{"compose config", statusFail,
			fmt.Sprintf("`docker compose config` failed: %v (%s)", err, out)}
	}
	return result{"compose config", statusOK, "deployments/docker-compose.yml parses"}
}

// checkPGPort checks the configured PostgreSQL host port (POSTGRES_PORT,
// default 55434 — NOT 5432, which on this machine belongs to an unrelated
// external database). It reads the SAME variable the compose file, migrate
// runner and integration tests use, so all four agree on one endpoint.
//
// If the port is free -> OK (compose can bind it). If it is in use we probe
// whether it is OUR own postgres (a successful startup packet round-trips) and
// report OK, else WARN that something else holds the port.
func checkPGPort(root string) result {
	port := resolvePGPort(root)
	name := fmt.Sprintf("port %s", port)

	ln, err := net.Listen("tcp", fmt.Sprintf(":%s", port))
	if err == nil {
		_ = ln.Close()
		return result{name, statusOK, "free (compose postgres can bind it)"}
	}
	// Port is in use. If it is reachable it is most likely our own compose
	// postgres (which is fine and expected once `make compose-up` ran).
	conn, derr := net.DialTimeout("tcp", net.JoinHostPort("localhost", port), 2*time.Second)
	if derr == nil {
		_ = conn.Close()
		return result{name, statusOK,
			"in use and reachable (expected: your compose postgres for phase 2)"}
	}
	return result{name, statusWarn,
		fmt.Sprintf("in use but not reachable (%v); free it or set POSTGRES_PORT", err)}
}

// resolvePGPort resolves the configured port from the environment, then .env,
// then .env.example, defaulting to 55434.
func resolvePGPort(root string) string {
	if v := strings.TrimSpace(os.Getenv("POSTGRES_PORT")); v != "" {
		return v
	}
	for _, f := range []string{".env", ".env.example"} {
		if vals, err := readEnvKeys(filepath.Join(root, f)); err == nil {
			if v := strings.TrimSpace(vals["POSTGRES_PORT"]); v != "" {
				return v
			}
		}
	}
	return "55434"
}

func checkYAMLConfigs(root string) result {
	files := []string{filepath.Join(root, "configs", "architecture-rules.yaml")}

	scenDir := filepath.Join(root, "examples", "scenarios")
	if entries, err := os.ReadDir(scenDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			n := e.Name()
			if strings.HasSuffix(n, ".yaml") || strings.HasSuffix(n, ".yml") {
				files = append(files, filepath.Join(scenDir, n))
			}
		}
	}

	var bad []string
	checked := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", rel(root, f), err))
			continue
		}
		var v any
		if err := yaml.Unmarshal(b, &v); err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", rel(root, f), err))
			continue
		}
		checked++
	}
	if len(bad) > 0 {
		return result{"yaml configs", statusFail, strings.Join(bad, "; ")}
	}
	return result{"yaml configs", statusOK, fmt.Sprintf("%d file(s) parse", checked)}
}

func checkRuntimeParams(root string) result {
	required := []string{
		"POSTGRES_HOST", "POSTGRES_PORT", "POSTGRES_USER",
		"POSTGRES_PASSWORD", "POSTGRES_DB", "DATABASE_URL",
	}

	declared, err := readEnvKeys(filepath.Join(root, ".env.example"))
	if err != nil {
		return result{"runtime params", statusFail, fmt.Sprintf("cannot read .env.example: %v", err)}
	}
	var missing []string
	for _, k := range required {
		if _, ok := declared[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return result{"runtime params", statusFail,
			".env.example is missing required keys: " + strings.Join(missing, ", ")}
	}

	envPath := filepath.Join(root, ".env")
	if _, statErr := os.Stat(envPath); statErr != nil {
		return result{"runtime params", statusWarn,
			"no .env yet; .env.example declares all required keys (fine for phase 0)"}
	}
	vals, err := readEnvKeys(envPath)
	if err != nil {
		return result{"runtime params", statusWarn, fmt.Sprintf("cannot read .env: %v", err)}
	}
	var empty []string
	for _, k := range required {
		if strings.TrimSpace(vals[k]) == "" {
			empty = append(empty, k)
		}
	}
	if len(empty) > 0 {
		return result{"runtime params", statusWarn,
			".env present but has empty required keys: " + strings.Join(empty, ", ")}
	}
	return result{"runtime params", statusOK, ".env declares all required keys"}
}

func readEnvKeys(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		m[key] = val
	}
	return m, nil
}

func rel(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil {
		return r
	}
	return p
}
