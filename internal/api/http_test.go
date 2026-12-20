package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
)

func TestScopesAndRequestBoundsOverTLS(t *testing.T) {
	const admin = "synthetic-admin-token-for-tests-only"
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "db"), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := httptest.NewTLSServer(Serve(db, admin, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer server.Close()
	call := func(ctx context.Context, token, method, p string, in, out any) error {
		return (&Client{Base: server.URL, token: token, HTTP: server.Client()}).Call(ctx, method, p, in, out)
	}
	code := func(token, method, p string, in any, want int) {
		t.Helper()
		err := call(t.Context(), token, method, p, in, nil)
		e, ok := err.(*HTTPError)
		if !ok || e.Status != want {
			t.Fatalf("%s %s: got %v, want %d", method, p, err, want)
		}
	}
	var wk, sub, reader store.Credential
	for role, c := range map[string]*store.Credential{"worker": &wk, "submitter": &sub, "reader": &reader} {
		if err := call(t.Context(), admin, "POST", "/v1/credentials", map[string]string{"role": role}, c); err != nil {
			t.Fatal(err)
		}
	}
	code("", "GET", "/v1/jobs", nil, 401)
	code(wk.Token, "POST", "/v1/credentials", map[string]string{"role": "worker"}, 403)
	code(wk.Token, "GET", "/v1/jobs", nil, 403)
	code(sub.Token, "GET", "/v1/nodes", nil, 403)
	code(reader.Token, "GET", "/v1/nodes", nil, 403)
	code(reader.Token, "GET", "/v1/jobs", nil, 403)
	code(sub.Token, "POST", "/v1/jobs", map[string]string{"kind": "command"}, 400)
	code(sub.Token, "POST", "/v1/jobs", map[string]string{"kind": strings.Repeat("x", 8192)}, 400)
	var result map[string]string
	if err := call(t.Context(), sub.Token, "POST", "/v1/jobs", work.Spec{Kind: work.Kind, Width: 16, Height: 16, Rows: 16, Iterations: 64}, &result); err != nil || result["id"] == "" {
		t.Fatalf("submit: %v, %v", result, err)
	}
	var m store.Metrics
	if err := call(t.Context(), reader.Token, "GET", "/v1/metrics", nil, &m); err != nil || m.QueuedTiles != 1 {
		t.Fatalf("metrics: %+v, %v", m, err)
	}
	var aggregate map[string]json.RawMessage
	if err := call(t.Context(), reader.Token, "GET", "/v1/metrics", nil, &aggregate); err != nil {
		t.Fatal(err)
	}
	if len(aggregate) != 5 {
		t.Fatalf("unexpected aggregate fields: %v", aggregate)
	}
	for _, key := range []string{"workers_available", "jobs_active", "tiles_queued", "tiles_running", "observed_at"} {
		if _, ok := aggregate[key]; !ok {
			t.Fatalf("missing aggregate field %q", key)
		}
	}
	if m.ObservedAt.IsZero() {
		t.Fatal("missing observation time")
	}
	code(reader.Token, "POST", "/v1/credentials", map[string]string{"role": "worker"}, 403)
	code(reader.Token, "POST", "/v1/work/sync", nil, 403)

	if err := call(t.Context(), admin, "DELETE", "/v1/credentials/"+wk.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	code(wk.Token, "POST", "/v1/work/sync", nil, 401)
	if _, err := NewClient("http://example.test", admin, ""); err == nil {
		t.Fatal("accepted insecure HTTP")
	}
	client, err := NewClient(server.URL, admin, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Call(t.Context(), "GET", "/healthz", nil, nil); err == nil {
		t.Fatal("accepted untrusted certificate")
	}
}

func TestHealthReadinessGETAndHEAD(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "health.db"), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := httptest.NewTLSServer(Serve(db, "synthetic-admin-token-for-tests-only", slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer server.Close()
	for _, unavailable := range []bool{false, true} {
		name, want := "ready", http.StatusOK
		if unavailable {
			name, want = "datastore-unavailable", http.StatusServiceUnavailable
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
		}
		t.Run(name, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				req, err := http.NewRequestWithContext(t.Context(), method, server.URL+"/healthz", nil)
				if err != nil {
					t.Fatal(err)
				}
				res, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
					t.Fatalf("%s: status=%d headers=%v", method, res.StatusCode, res.Header)
				}
				if method == http.MethodHead {
					if len(body) != 0 {
						t.Fatalf("HEAD returned body: %q", body)
					}
					continue
				}
				var got map[string]string
				if err := json.Unmarshal(body, &got); err != nil {
					t.Fatal(err)
				}
				expected := map[string]string{"status": "ok"}
				if unavailable {
					expected = map[string]string{"error": "database unavailable"}
				}
				if !reflect.DeepEqual(got, expected) {
					t.Fatalf("unexpected readiness response: %s", body)
				}
			}
			for _, path := range []string{"/v1/metrics", "/v1/nodes"} {
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
					if err != nil {
						t.Fatal(err)
					}
					res, err := server.Client().Do(req)
					if err != nil {
						t.Fatal(err)
					}
					res.Body.Close()
					if res.StatusCode != http.StatusUnauthorized {
						t.Fatalf("anonymous %s %s: HTTP %d", method, path, res.StatusCode)
					}
				}
			}
		})
	}
}
