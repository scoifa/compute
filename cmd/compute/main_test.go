package main

import (
	"bytes"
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
	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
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
