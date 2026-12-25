package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/gpu"
	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
	"github.com/scoifa/compute/internal/worker"
)

func TestSubmitCLIReportsDistinctCapacityErrorsWithoutPartialOutput(t *testing.T) {
	for _, history := range []bool{false, true} {
		name, limit, message := "active", store.MaxActive, "active queue full; retry after active jobs finish"
		if history {
			name, limit, message = "history", store.MaxJobs, "retained job history full; delete your terminal jobs or contact the operator"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db, err := store.Open(t.Context(), filepath.Join(dir, "db"), 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			owner, err := db.Issue(t.Context(), "submitter")
			if err != nil {
				t.Fatal(err)
			}
			caller, err := db.Issue(t.Context(), "submitter")
			if err != nil {
				t.Fatal(err)
			}
			spec := work.Spec{Kind: work.Kind, Width: 16, Height: 16, Rows: 16, Iterations: 8}
			for range limit {
				id, err := db.Submit(t.Context(), owner.ID, spec)
				if err != nil {
					t.Fatal(err)
				}
				if history {
					if err := db.Cancel(t.Context(), owner.ID, id); err != nil {
						t.Fatal(err)
					}
				}
			}
			server := httptest.NewTLSServer(api.Serve(db, "synthetic-admin-token-for-tests-only", slog.New(slog.NewTextHandler(io.Discard, nil))))
			defer server.Close()
			ca, token := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "submitter.token")
			if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(token, []byte(caller.Token), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = run(t.Context(), []string{"--url", server.URL, "--ca", ca, "--token", token, "submit", "--width", "16", "--height", "16", "--iterations", "8", "--rows", "16"}, &out)
			var response *api.HTTPError
			if !errors.As(err, &response) || response.Status != http.StatusTooManyRequests || response.Message != message {
				t.Fatalf("expected actionable HTTP 429: %v", err)
			}
			if !strings.Contains(err.Error(), message) || out.Len() != 0 {
				t.Fatalf("CLI error=%v, output=%q", err, out.String())
			}
			jobs, err := db.Jobs(t.Context(), caller.ID)
			if err != nil || len(jobs) != 0 {
				t.Fatalf("caller sees another submitter's jobs: %+v, %v", jobs, err)
			}
		})
	}
}

func TestGPUCLIFixtureReportStaysDisabledAndRedacted(t *testing.T) {
	dir := t.TempDir()
	nvidiaPath := filepath.Join(dir, "nvidia.csv")
	amdPath := filepath.Join(dir, "amd.json")
	if err := os.WriteFile(nvidiaPath, []byte("NVIDIA RTX 4000 Ada, 8.9, 550.90.07, 20480, 19800\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(amdPath, []byte(`{"gpu_data":[{"asic":{"market_name":"AMD Radeon RX 7800 XT","target_graphics_version":"gfx1101","serial":"PRIVATE-SN"},"driver":{"version":"6.8.5"},"vram":{"size":{"value":16,"unit":"GB"}}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), []string{"gpu", "--nvidia-fixture", nvidiaPath, "--amd-fixture", amdPath}, &out); err != nil {
		t.Fatalf("compute gpu failed: %v", err)
	}
	if strings.Contains(out.String(), "PRIVATE-SN") {
		t.Fatalf("CLI leaked hardware serial: %s", out.String())
	}
	var report gpu.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if report.Enabled || len(report.Devices) != 2 || !report.Devices[0].Schedulable || !report.Devices[1].Schedulable {
		t.Fatalf("unexpected GPU report: %+v", report)
	}
}

func TestWorkerStopAndPanelLoopbackGuard(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run(t.Context(), []string{"worker", "stop", dir}, &out); err != nil {
		t.Fatalf("worker stop: %v", err)
	}
	if err := run(t.Context(), []string{"worker", "status", dir}, &out); err != nil {
		t.Fatalf("worker status: %v", err)
	}
	var status worker.Status
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatalf("worker status JSON: %v", err)
	}
	if !status.Stopped {
		t.Fatalf("expected stopped=true, got %+v", status)
	}

	out.Reset()
	if err := run(t.Context(), []string{"panel", "--state", dir, "--listen", "0.0.0.0:8787"}, &out); err == nil {
		t.Fatal("panel accepted non-loopback listen address")
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"panel", "--state", dir, "--listen", "127.0.0.1:0"}, io.Discard)
	}()
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("panel clean shutdown failed: %v", err)
	}
}
