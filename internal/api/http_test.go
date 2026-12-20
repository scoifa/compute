package api

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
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
