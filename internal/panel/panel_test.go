package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/scoifa/compute/internal/worker"
)

func TestValidateLoopbackAddress(t *testing.T) {
	for _, valid := range []string{"127.0.0.1:0", "127.0.0.1:8787", "[::1]:8787", "localhost:8787"} {
		if err := ValidateLoopbackAddress(valid); err != nil {
			t.Errorf("expected loopback address %q to pass: %v", valid, err)
		}
	}
	for _, invalid := range []string{"0.0.0.0:8787", "10.0.0.5:8787", "example.com:8787", "bad-addr"} {
		if err := ValidateLoopbackAddress(invalid); err == nil {
			t.Errorf("expected non-loopback address %q to fail", invalid)
		}
	}
}

func TestPanelFixtureDisplayAndOfflineControls(t *testing.T) {
	dir := t.TempDir()
	h, err := NewHandler(Options{
		StateDir: dir,
		Token:    "test-csrf-token",
		Fixture: &worker.Status{
			Available:   true,
			Policy:      "schedule",
			Slots:       2,
			MemoryMiB:   256,
			ActiveTasks: 1,
			CurrentTask: "mandelbrot-v1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Available", "schedule", "2 tile(s)", "256 MiB", "mandelbrot-v1", `role="status"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET / missing %q in %s", want, body)
		}
	}

	// Reject missing or wrong CSRF token.
	badForm := url.Values{"action": {"pause"}, "token": {"wrong"}}
	badReq := httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad token, got %d", badRec.Code)
	}

	postAction := func(action string) string {
		form := url.Values{"action": {action}, "token": {"test-csrf-token"}}
		r := httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /action %q status=%d body=%s", action, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	if out := postAction("pause"); !strings.Contains(out, "Paused locally") || !worker.Paused(dir) {
		t.Fatalf("pause did not take effect: %s", out)
	}
	if out := postAction("stop"); !strings.Contains(out, "Stopped") || !worker.Stopped(dir) {
		t.Fatalf("stop did not take effect: %s", out)
	}
	if out := postAction("resume"); !strings.Contains(out, "Available") || worker.Paused(dir) || worker.Stopped(dir) {
		t.Fatalf("resume did not clear pause/stop: %s", out)
	}

	apiRec := httptest.NewRecorder()
	h.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var status worker.Status
	if err := json.Unmarshal(apiRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("invalid /api/status JSON: %v", err)
	}
	if !status.Available || status.Slots != 2 || status.MemoryMiB != 256 || status.CurrentTask != "mandelbrot-v1" {
		t.Fatalf("unexpected /api/status payload: %+v", status)
	}
}
