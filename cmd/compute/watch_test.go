package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/scoifa/compute/internal/api"
)

const watchedID = "AAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestWatchProgressRecoversAndStopsAtCompletion(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != "GET" || r.URL.Path != "/v1/jobs/"+watchedID {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		switch requests {
		case 2:
			http.Error(w, `{"error":"storage unavailable"}`, 503)
		default:
			state, done := "active", 0
			if requests == 4 {
				state, done = "completed", 2
			}
			fmt.Fprintf(w, `{"id":%q,"state":%q,"tiles":2,"done":%d}`, watchedID, state, done)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	err := watchJob(t.Context(), &api.Client{Base: server.URL, HTTP: server.Client()}, "/v1/jobs/"+watchedID, watchedID, time.Millisecond, &out)
	if err != nil || requests != 4 {
		t.Fatalf("requests=%d, err=%v", requests, err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("missing progress/recovery events: %s", out.String())
	}
	for i, want := range []string{"progress", "unavailable", "progress", "progress"} {
		var event struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &event); err != nil || event.Event != want {
			t.Fatalf("line=%s, err=%v", lines[i], err)
		}
	}
}

func TestWatchTerminalAndPermanentFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body       string
		status, requests int
		wantError        bool
	}{
		{"cancelled", `{"id":"` + watchedID + `","state":"cancelled","tiles":1}`, 200, 1, true},
		{"failed", `{"id":"` + watchedID + `","state":"failed","tiles":1}`, 200, 1, true},
		{"forbidden", `{"error":"denied"}`, 403, 1, true},
		{"missing", `{"error":"not found"}`, 404, 1, true},
		{"unavailable", `{"error":"unavailable"}`, 503, 3, true},
		{"invalid", `{}`, 200, 1, true},
		{"completed", `{"id":"` + watchedID + `","state":"completed","tiles":1,"done":1}`, 200, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count++
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			var out bytes.Buffer
			err := watchJob(t.Context(), &api.Client{Base: server.URL, HTTP: server.Client()}, "/v1/jobs/"+watchedID, watchedID, time.Millisecond, &out)
			if (err != nil) != tc.wantError || count != tc.requests {
				t.Fatalf("requests=%d, error=%v, output=%s", count, err, out.String())
			}
		})
	}
}

func TestWatchCancellationInterruptsInflightRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { cancel(); <-r.Context().Done() }))
	defer server.Close()
	var out bytes.Buffer
	err := watchJob(ctx, &api.Client{Base: server.URL, HTTP: server.Client()}, "/v1/jobs/"+watchedID, watchedID, time.Hour, &out)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("error=%v, output=%s", err, out.String())
	}
}

func TestWatchRejectsInvalidPollIntervalBeforeCredentials(t *testing.T) {
	var out bytes.Buffer
	err := run(t.Context(), []string{"watch", "--interval", "0s", watchedID}, &out)
	if err == nil || !strings.Contains(err.Error(), "watch interval") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWatchBoundsTransportFailureRetries(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	client := &api.Client{Base: server.URL, HTTP: server.Client()}
	server.Close()
	var out bytes.Buffer
	err := watchJob(t.Context(), client, "/v1/jobs/"+watchedID, watchedID, time.Millisecond, &out)
	if err == nil || strings.Count(out.String(), `"event":"unavailable"`) != 2 || strings.Contains(out.String(), `"event":"progress"`) {
		t.Fatalf("unexpected transport retry behavior: err=%v output=%s", err, out.String())
	}
}
