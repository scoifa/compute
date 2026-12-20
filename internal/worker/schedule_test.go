package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/store"
)

func TestDailyScheduleBoundariesAndOvernight(t *testing.T) {
	for _, tc := range []struct {
		window, zone, instant string
		want                  bool
	}{
		{"09:00-17:00", "UTC", "2026-12-20T08:59:59Z", false},
		{"09:00-17:00", "UTC", "2026-12-20T09:00:00Z", true},
		{"09:00-17:00", "UTC", "2026-12-20T16:59:59Z", true},
		{"09:00-17:00", "UTC", "2026-12-20T17:00:00Z", false},
		{"22:00-06:00", "UTC", "2026-12-20T22:00:00Z", true},
		{"22:00-06:00", "UTC", "2026-12-21T00:00:00Z", true},
		{"22:00-06:00", "UTC", "2026-12-21T05:59:59Z", true},
		{"22:00-06:00", "UTC", "2026-12-21T06:00:00Z", false},
		{"09:00-17:00", "Asia/Kolkata", "2026-12-20T03:30:00Z", true},
		{"09:00-17:00", "Asia/Kolkata", "2026-12-20T11:30:00Z", false},
		{"01:00-02:00", "America/New_York", "2026-11-01T05:30:00Z", true},
		{"01:00-02:00", "America/New_York", "2026-11-01T06:30:00Z", true},
		{"02:00-03:00", "America/New_York", "2026-03-08T07:00:00Z", false},
	} {
		t.Run(tc.window+tc.zone+tc.instant, func(t *testing.T) {
			schedule, err := ParseDailySchedule(tc.window, tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			now, err := time.Parse(time.RFC3339, tc.instant)
			if err != nil {
				t.Fatal(err)
			}
			if got := schedule.Allows(now); got != tc.want {
				t.Fatalf("availability=%v, want=%v", got, tc.want)
			}
		})
	}
}
func TestScheduleInvalidInputIsUnavailable(t *testing.T) {
	for _, window := range []string{"", "9:00-17:00", "24:00-06:00", "09:60-17:00", "09:00-09:00", "09:00-17:00-18:00"} {
		if _, err := ParseDailySchedule(window, "UTC"); err == nil {
			t.Errorf("accepted %q", window)
		}
	}
	if _, err := ParseDailySchedule("09:00-17:00", "Missing/Zone"); err == nil {
		t.Fatal("accepted missing timezone")
	}
	if (&DailySchedule{}).Allows(time.Now()) {
		t.Fatal("uninitialized schedule is available")
	}
}
func TestScheduleBoundaryCancelsActiveWorkAndManualPauseWins(t *testing.T) {
	schedule, err := ParseDailySchedule("09:00-17:00", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 16, 59, 59, 0, time.UTC)
	dir := t.TempDir()
	g := &gate{}
	update := func() { g.update(t.Context(), !Paused(dir) && schedule.Allows(now)) }
	update()
	active := g.current()
	if active == nil {
		t.Fatal("scheduled window did not open")
	}
	now = now.Add(time.Second)
	update()
	if g.current() != nil || !errors.Is(active.Err(), context.Canceled) {
		t.Fatal("window close did not cancel work")
	}
	now = now.Add(16 * time.Hour)
	if err := SetPaused(dir, true); err != nil {
		t.Fatal(err)
	}
	update()
	if g.current() != nil {
		t.Fatal("schedule overrode manual pause")
	}
	if err := SetPaused(dir, false); err != nil {
		t.Fatal(err)
	}
	update()
	if g.current() == nil || g.current() == active {
		t.Fatal("resume did not use a fresh scope")
	}
}

func TestRunningWorkerReportsScheduleAndManualPauseTransitions(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC).UnixNano())
	heartbeats := make(chan bool, 16)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/work/sync" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var heartbeat store.Heartbeat
		if err := json.NewDecoder(r.Body).Decode(&heartbeat); err != nil {
			t.Error(err)
		}
		select {
		case heartbeats <- heartbeat.Available:
		default:
		}
		if err := json.NewEncoder(w).Encode(store.Work{LeaseMillis: 2000}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	schedule, err := ParseDailySchedule("09:00-17:00", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, &api.Client{Base: server.URL, HTTP: server.Client()}, Options{State: dir, Slots: 1, MemoryMiB: 64, Poll: 100 * time.Millisecond, Schedule: schedule, now: func() time.Time { return time.Unix(0, clock.Load()) }})
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("worker did not stop")
		}
	}()
	await := func(want bool) {
		t.Helper()
		timeout := time.NewTimer(3 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case got := <-heartbeats:
				if got == want {
					return
				}
			case <-timeout.C:
				t.Fatalf("worker did not report available=%v", want)
			}
		}
	}
	await(false)
	clock.Store(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC).UnixNano())
	await(true)
	if err := SetPaused(dir, true); err != nil {
		t.Fatal(err)
	}
	await(false)
	if err := SetPaused(dir, false); err != nil {
		t.Fatal(err)
	}
	await(true)
	clock.Store(time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC).UnixNano())
	await(false)
}
