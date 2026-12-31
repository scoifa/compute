package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scoifa/compute/internal/worker"
)

func TestInitConfigAndPrecedenceWithoutWrapperScripts(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	caPath := filepath.Join(dir, "server.crt")
	tokenPath := filepath.Join(dir, "worker.token")
	stateDir := filepath.Join(dir, "state")

	const secretToken = "super-secret-worker-token-value"
	if err := os.WriteFile(caPath, []byte("cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenPath, []byte(secretToken), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCOIFA_COMPUTE_CONFIG", cfgPath)
	t.Setenv("SCOIFA_COMPUTE_URL", "")
	t.Setenv("SCOIFA_COMPUTE_CA", "")
	t.Setenv("SCOIFA_COMPUTE_TOKEN", "")
	t.Setenv("SCOIFA_COMPUTE_STATE", "")

	var out bytes.Buffer
	if err := run(t.Context(), []string{
		"init",
		"--url", "https://10.145.201.227:8443",
		"--ca", caPath,
		"--token", tokenPath,
		"--state", stateDir,
	}, &out); err != nil {
		t.Fatalf("compute init: %v", err)
	}

	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config file not created: %v", err)
	}
	if strings.Contains(string(rawCfg), secretToken) {
		t.Fatal("config.json must store token path, never secret token contents")
	}

	// compute config shows saved values.
	out.Reset()
	if err := run(t.Context(), []string{"config"}, &out); err != nil {
		t.Fatalf("compute config: %v", err)
	}
	var got cliConfig
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("config JSON: %v", err)
	}
	if got.URL != "https://10.145.201.227:8443" || got.CA != caPath || got.Token != tokenPath || got.State != stateDir {
		t.Fatalf("unexpected saved config: %+v", got)
	}

	// Env overrides saved config; explicit flag overrides env.
	t.Setenv("SCOIFA_COMPUTE_URL", "https://env.example:8443")
	out.Reset()
	if err := run(t.Context(), []string{"config"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://env.example:8443" {
		t.Fatalf("expected env override, got %q", got.URL)
	}

	out.Reset()
	if err := run(t.Context(), []string{"--url", "https://flag.example:8443", "config"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://flag.example:8443" {
		t.Fatalf("expected flag override, got %q", got.URL)
	}

	// worker controls default to saved State directory when omitted.
	out.Reset()
	if err := run(t.Context(), []string{"worker", "pause"}, &out); err != nil {
		t.Fatalf("worker pause with default state: %v", err)
	}
	if err := run(t.Context(), []string{"worker", "status"}, &out); err != nil {
		t.Fatalf("worker status with default state: %v", err)
	}
	var st worker.Status
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("status JSON: %v", err)
	}
	if !st.Paused {
		t.Fatalf("expected paused=true in default state dir, got %+v", st)
	}
}

func TestRunSubcommandValidatesBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOIFA_COMPUTE_CONFIG", filepath.Join(dir, "missing.json"))
	t.Setenv("SCOIFA_COMPUTE_TOKEN", "")
	if err := run(t.Context(), []string{"run", "--cpu", "0"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected invalid --cpu to fail")
	}
	if err := run(t.Context(), []string{"run", "--policy", "schedule"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected schedule without window to fail")
	}
	if err := run(t.Context(), []string{"run", "--max-temp-c", "150"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected out-of-range --max-temp-c to fail")
	}
}
