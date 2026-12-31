package store

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/scoifa/compute/internal/work"
)

func TestExperimentalAndroidPlatformAdmission(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, tc := range []struct {
			os, arch       string
			slots          int
			linux, android bool
		}{
			{"linux", "amd64", 1, true, false}, {"linux", "arm64", 2, true, false},
			{"android", "arm64", 1, false, true}, {"android", "arm64", 2, false, false},
			{"android", "amd64", 1, false, false}, {"android", "arm", 1, false, false},
			{"darwin", "arm64", 1, false, false}, {"linux", "386", 1, false, false},
		} {
			t.Run(fmt.Sprintf("%s/%s/slots=%d/enabled=%t", tc.os, tc.arch, tc.slots, enabled), func(t *testing.T) {
				var options []Option
				if enabled {
					options = append(options, WithExperimentalAndroidARM64())
				}
				s, err := Open(t.Context(), filepath.Join(t.TempDir(), "db"), testLease, options...)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				worker := issue(t, s, "worker")
				_, err = s.Sync(t.Context(), worker.ID, Heartbeat{OS: tc.os, Arch: tc.arch, Slots: tc.slots, MemoryMiB: 64, Available: true})
				want := tc.linux || enabled && tc.android
				if want && err != nil {
					t.Fatal(err)
				}
				if !want && !errors.Is(err, ErrInput) {
					t.Fatalf("unexpected platform admission: %v", err)
				}
			})
		}
	}
}

// This models protocol behavior on Linux. It is not an Android runtime test.
func TestAndroidProtocolSimulationSharesWorkAndRejectsExpiredAttempt(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "db"), testLease, WithExperimentalAndroidARM64())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Unix(1720000000, 0)
	s.now = func() time.Time { return now }
	owner, phone, linux := issue(t, s, "submitter"), issue(t, s, "worker"), issue(t, s, "worker")
	job := submit(t, s, owner.ID, 4)
	heartbeat := Heartbeat{OS: "android", Arch: "arm64", Slots: 1, MemoryMiB: 64, Available: true}
	phoneSync := func() Work {
		t.Helper()
		result, err := s.Sync(t.Context(), phone.ID, heartbeat)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := phoneSync()
	if len(first.Assignments) != 1 {
		t.Fatalf("missing phone assignment: %+v", first)
	}
	a := first.Assignments[0]
	if err := s.Complete(t.Context(), phone.ID, a.Attempt, render(t, a)); err != nil {
		t.Fatal(err)
	}
	b := assignment(t, s, linux.ID)
	if err := s.Complete(t.Context(), linux.ID, b.Attempt, render(t, b)); err != nil {
		t.Fatal(err)
	}
	heartbeat.Available = false
	paused := phoneSync()
	if len(paused.Assignments) != 0 {
		t.Fatal("paused Android worker received queued work")
	}
	heartbeat.Available = true
	next := phoneSync()
	if len(next.Assignments) != 1 {
		t.Fatalf("missing resumed phone assignment: %+v", next)
	}
	interrupted := next.Assignments[0]
	now = now.Add(testLease)
	replacement := assignment(t, s, linux.ID)
	if replacement.Tile.Start != interrupted.Tile.Start || replacement.Attempt == interrupted.Attempt {
		t.Fatal("lost phone tile was not reassigned")
	}
	if err := s.Complete(t.Context(), phone.ID, interrupted.Attempt, render(t, interrupted)); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted stale phone submission: %v", err)
	}
	if err := s.Complete(t.Context(), linux.ID, replacement.Attempt, render(t, replacement)); err != nil {
		t.Fatal(err)
	}
	final := assignment(t, s, linux.ID)
	if err := s.Complete(t.Context(), linux.ID, final.Attempt, render(t, final)); err != nil {
		t.Fatal(err)
	}
	result, err := s.Result(t.Context(), owner.ID, job)
	if err != nil {
		t.Fatal(err)
	}
	var full []byte
	for start := 0; start < 16; start += 4 {
		pixels, err := work.Render(t.Context(), work.Tile{Spec: result.Spec, Start: start, End: start + 4})
		if err != nil {
			t.Fatal(err)
		}
		full = append(full, pixels...)
	}
	if !bytes.Equal(result.Pixels, full) {
		t.Fatal("combined output differs from local rendering")
	}
	nodes, err := s.Nodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, node := range nodes {
		if node.ID == phone.ID {
			found = true
		}
		if node.ID == phone.ID && (node.OS != "android" || node.Arch != "arm64" || node.Slots != 1) {
			t.Fatalf("inaccurate Android platform: %+v", node)
		}
	}
	if !found {
		t.Fatal("Android node disappeared")
	}
	if err := s.Revoke(t.Context(), phone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(t.Context(), phone.ID, heartbeat); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked Android worker admitted: %v", err)
	}
}
