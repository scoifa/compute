package panel

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strings"

	"github.com/scoifa/compute/internal/worker"
)

// Options configures the user-scoped local worker control panel.
type Options struct {
	StateDir string
	// Fixture, when non-nil, seeds initial limits and task metadata when no live
	// status.json exists in StateDir so the panel can be exercised offline.
	Fixture *worker.Status
	// Token overrides the generated per-session CSRF token (for deterministic tests).
	Token string
}

type viewData struct {
	Status  worker.Status
	Token   string
	Message string
}

var pageTemplate = template.Must(template.New("panel").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>SCOIFA Compute Worker Control</title>
  <style>
    :root { color-scheme: light dark; font-family: system-ui, sans-serif; }
    body { max-width: 44rem; margin: 2rem auto; padding: 0 1rem; line-height: 1.5; }
    .skip { position: absolute; left: -9999px; }
    .skip:focus { position: static; display: inline-block; margin-bottom: 1rem; }
    dl { display: grid; grid-template-columns: max-content 1fr; gap: 0.4rem 1.2rem; }
    dt { font-weight: 600; }
    dd { margin: 0; }
    .actions { display: flex; flex-wrap: wrap; gap: 0.75rem; margin-top: 1.25rem; }
    button { padding: 0.55rem 1rem; font: inherit; font-weight: 600; cursor: pointer; }
    button:focus-visible, a:focus-visible { outline: 3px solid currentColor; outline-offset: 2px; }
    .status-msg { min-height: 1.5em; font-weight: 600; }
  </style>
</head>
<body>
  <a class="skip" href="#main">Skip to controls</a>
  <main id="main" tabindex="-1">
    <h1>SCOIFA Compute Worker</h1>
    <p>Local, user-scoped controls. Your pause, resume, and stop actions stay on this device and override coordinator requests immediately.</p>
    <p id="panel-status" class="status-msg" role="status" aria-live="polite">{{.Message}}</p>
    <section aria-labelledby="state-heading">
      <h2 id="state-heading">Current status</h2>
      <dl>
        <dt>Availability</dt>
        <dd>{{if .Status.Stopped}}Stopped (local stop requested){{else if .Status.Paused}}Paused locally{{else if .Status.Available}}Available{{else}}Unavailable{{end}}</dd>
        <dt>Policy</dt>
        <dd>{{.Status.Policy}}</dd>
        <dt>Concurrency limit</dt>
        <dd>{{.Status.Slots}} tile(s)</dd>
        <dt>Memory budget</dt>
        <dd>{{.Status.MemoryMiB}} MiB</dd>
        <dt>Active tasks</dt>
        <dd>{{.Status.ActiveTasks}}</dd>
        <dt>Current approved task</dt>
        <dd>{{if .Status.CurrentTask}}{{.Status.CurrentTask}}{{else}}None{{end}}</dd>
      </dl>
    </section>
    <section aria-labelledby="controls-heading">
      <h2 id="controls-heading">Local controls</h2>
      <form class="actions" method="post" action="/action">
        <input type="hidden" name="token" value="{{.Token}}">
        <button type="submit" name="action" value="pause">Pause worker</button>
        <button type="submit" name="action" value="resume">Resume worker</button>
        <button type="submit" name="action" value="stop">Stop worker</button>
      </form>
    </section>
  </main>
</body>
</html>
`))

// ValidateLoopbackAddress rejects non-loopback listen addresses so the local
// control panel is never accidentally exposed on LAN or public interfaces.
func ValidateLoopbackAddress(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("control panel must bind to a loopback address, got %q", host)
	}
	return nil
}

// NewHandler returns an HTTP handler serving the local desktop worker control
// panel and its JSON status endpoint with strict security headers and CSRF checks.
func NewHandler(opt Options) (http.Handler, error) {
	if opt.StateDir == "" {
		return nil, errors.New("state directory is required")
	}
	token := opt.Token
	if token == "" {
		token = rand.Text()
	}
	mux := http.NewServeMux()
	setHeaders := func(w http.ResponseWriter, contentType string) {
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
	}
	load := func() (worker.Status, error) {
		s, err := worker.ReadStatus(opt.StateDir)
		if err != nil {
			return s, err
		}
		if opt.Fixture != nil && s.Slots == 0 && s.MemoryMiB == 0 && s.CurrentTask == "" {
			s.Policy = opt.Fixture.Policy
			if s.Policy == "" {
				s.Policy = "manual"
			}
			s.Slots = opt.Fixture.Slots
			s.MemoryMiB = opt.Fixture.MemoryMiB
			s.ActiveTasks = opt.Fixture.ActiveTasks
			s.CurrentTask = opt.Fixture.CurrentTask
			s.Available = opt.Fixture.Available && !s.Paused && !s.Stopped
		}
		if s.Paused || s.Stopped {
			s.Available = false
		}
		return s, nil
	}
	render := func(w http.ResponseWriter, statusCode int, msg string) {
		s, err := load()
		if err != nil {
			http.Error(w, "unable to read worker state", http.StatusInternalServerError)
			return
		}
		setHeaders(w, "text/html; charset=utf-8")
		w.WriteHeader(statusCode)
		_ = pageTemplate.Execute(w, viewData{Status: s, Token: token, Message: msg})
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		render(w, http.StatusOK, "")
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		s, err := load()
		if err != nil {
			http.Error(w, "unable to read worker state", http.StatusInternalServerError)
			return
		}
		setHeaders(w, "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(s)
	})
	mux.HandleFunc("POST /action", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form submission", http.StatusBadRequest)
			return
		}
		gotToken := r.PostFormValue("token")
		if subtle.ConstantTimeCompare([]byte(gotToken), []byte(token)) != 1 {
			http.Error(w, "invalid session token", http.StatusForbidden)
			return
		}
		action := strings.TrimSpace(r.PostFormValue("action"))
		var err error
		var message string
		switch action {
		case "pause":
			err = worker.SetPaused(opt.StateDir, true)
			message = "Worker paused locally."
		case "resume":
			err = errors.Join(worker.ClearStop(opt.StateDir), worker.SetPaused(opt.StateDir, false))
			message = "Worker resumed locally."
		case "stop":
			err = worker.RequestStop(opt.StateDir)
			message = "Local stop requested."
		default:
			http.Error(w, "unsupported control action", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, "failed to update local worker control", http.StatusInternalServerError)
			return
		}
		render(w, http.StatusOK, message)
	})
	return mux, nil
}
