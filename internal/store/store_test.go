package store

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/scoifa/compute/internal/work"
)

const testLease = 4 * time.Second

func testStore(t *testing.T) (*Store, *time.Time, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "compute.db")
	s, err := Open(t.Context(), path, testLease)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	now := time.Unix(1720000000, 0)
	s.now = func() time.Time { return now }
	return s, &now, path
}

func issue(t *testing.T, s *Store, role string) Credential {
	t.Helper()
	c, err := s.Issue(t.Context(), role)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func submit(t *testing.T, s *Store, owner string, rows int) string {
	t.Helper()
	id, err := s.Submit(t.Context(), owner, work.Spec{
		Kind: work.Kind, Width: 16, Height: 16, Iterations: 8, Rows: rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func syncWorker(t *testing.T, s *Store, worker string, available bool, active ...string) Work {
	t.Helper()
	result, err := s.Sync(t.Context(), worker, Heartbeat{
		OS: "linux", Arch: "amd64", Slots: 1, MemoryMiB: work.TaskMemoryMiB,
		Available: available, Active: active,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func assignment(t *testing.T, s *Store, worker string) Assignment {
	t.Helper()
	w := syncWorker(t, s, worker, true)
	if len(w.Assignments) != 1 {
		t.Fatalf("expected one assignment, got %+v", w)
	}
	return w.Assignments[0]
}

func render(t *testing.T, a Assignment) []byte {
	t.Helper()
	result, err := work.Render(t.Context(), a.Tile)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestLeaseDeadlineAndRestartPersistence(t *testing.T) {
	ctx := t.Context()
	s, now, path := testStore(t)
	owner := issue(t, s, "submitter")
	otherOwner := issue(t, s, "submitter")
	firstWorker := issue(t, s, "worker")
	nextWorker := issue(t, s, "worker")
	id := submit(t, s, owner.ID, 16)
	first := assignment(t, s, firstWorker.ID)
	pixels := render(t, first)

	if err := s.Complete(ctx, nextWorker.ID, first.Attempt, pixels); !errors.Is(err, ErrConflict) {
		t.Fatalf("different worker completed a live attempt: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, testLease)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.now = func() time.Time { return *now }

	principal, err := s.Authenticate(ctx, firstWorker.Token)
	if err != nil || principal != firstWorker.Principal {
		t.Fatalf("credential lost after restart: %+v, %v", principal, err)
	}
	if j, err := s.Job(ctx, owner.ID, id); err != nil || j.Attempts != 1 || j.Busy != 1 || j.State != "active" {
		t.Fatalf("lease lost after restart: %+v, %v", j, err)
	}
	if j, err := s.Job(ctx, otherOwner.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other submitter read job %+v, %v", j, err)
	}

	*now = now.Add(testLease)
	if err := s.Complete(ctx, firstWorker.ID, first.Attempt, pixels); !errors.Is(err, ErrConflict) {
		t.Fatalf("result accepted exactly at expiry: %v", err)
	}
	next := assignment(t, s, nextWorker.ID)
	if next.Job != id || next.Tile != first.Tile || next.Attempt == first.Attempt {
		t.Fatalf("expired tile not fenced on reschedule: %+v, first %+v", next, first)
	}
	if err := s.Complete(ctx, firstWorker.ID, first.Attempt, pixels); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale attempt accepted after reschedule: %v", err)
	}
	if err := s.Complete(ctx, nextWorker.ID, next.Attempt, pixels[:len(pixels)-1]); !errors.Is(err, ErrInput) {
		t.Fatalf("short tile accepted: %v", err)
	}
	bad := bytes.Clone(pixels)
	bad[0] = 255
	if err := s.Complete(ctx, nextWorker.ID, next.Attempt, bad); !errors.Is(err, ErrInput) {
		t.Fatalf("out-of-range pixel accepted: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.Complete(ctx, nextWorker.ID, next.Attempt, pixels); err != nil {
			t.Fatalf("completion or idempotent replay failed: %v", err)
		}
	}
	bad[0] = pixels[0] ^ 1
	if err := s.Complete(ctx, nextWorker.ID, next.Attempt, bad); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed replay accepted: %v", err)
	}
	if result, err := s.Result(ctx, owner.ID, id); err != nil || !bytes.Equal(result.Pixels, pixels) {
		t.Fatalf("result damaged after replay: %v, %v", result, err)
	}
	if _, err := s.Result(ctx, otherOwner.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("result exposed to another submitter: %v", err)
	}
	if j, err := s.Job(ctx, owner.ID, id); err != nil || j.Attempts != 2 || j.Done != 1 || j.State != "completed" {
		t.Fatalf("unexpected completion count: %+v, %v", j, err)
	}
}

func TestHeartbeatsCannotExtendHardDeadline(t *testing.T) {
	s, now, _ := testStore(t)
	owner := issue(t, s, "submitter")
	worker := issue(t, s, "worker")
	backup := issue(t, s, "worker")
	id := submit(t, s, owner.ID, 16)
	first := assignment(t, s, worker.ID)
	for elapsed := 2 * time.Second; elapsed < TaskTimeout; elapsed += 2 * time.Second {
		*now = now.Add(2 * time.Second)
		w := syncWorker(t, s, worker.ID, true, first.Attempt)
		if len(w.Keep) != 1 || w.Keep[0] != first.Attempt || len(w.Assignments) != 0 {
			t.Fatalf("live heartbeat at %v: %+v", elapsed, w)
		}
	}
	*now = now.Add(2 * time.Second)
	if err := s.Complete(t.Context(), worker.ID, first.Attempt, render(t, first)); !errors.Is(err, ErrConflict) {
		t.Fatalf("heartbeat bypassed hard timeout: %v", err)
	}
	if next := assignment(t, s, backup.ID); next.Job != id || next.Attempt == first.Attempt {
		t.Fatalf("no fresh assignment after hard timeout: %+v", next)
	}
}

func TestRetriesEndAndCancelRemainingTiles(t *testing.T) {
	s, now, _ := testStore(t)
	owner := issue(t, s, "submitter")
	worker := issue(t, s, "worker")
	id := submit(t, s, owner.ID, 8)
	seen := make(map[string]bool)
	for i := 0; i < MaxAttempts; i++ {
		a := assignment(t, s, worker.ID)
		if a.Job != id || a.Tile.Start != 0 || seen[a.Attempt] {
			t.Fatalf("unexpected retry %d: %+v", i, a)
		}
		seen[a.Attempt] = true
		*now = now.Add(testLease)
	}
	if w := syncWorker(t, s, worker.ID, true); len(w.Assignments) != 0 {
		t.Fatalf("terminal job supplied extra work: %+v", w)
	}
	j, err := s.Job(t.Context(), owner.ID, id)
	if err != nil || j.State != "failed" || j.Attempts != MaxAttempts || j.Busy != 0 {
		t.Fatalf("terminal progress: %+v, %v", j, err)
	}
}

func TestRevocationFencesLeasesAndCancellationRacesCompletion(t *testing.T) {
	ctx := t.Context()
	s, _, _ := testStore(t)
	owner := issue(t, s, "submitter")
	worker := issue(t, s, "worker")
	next := issue(t, s, "worker")
	id := submit(t, s, owner.ID, 16)
	first := assignment(t, s, worker.ID)
	if err := s.Revoke(ctx, worker.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, worker.Token); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked token authenticated: %v", err)
	}
	if err := s.Complete(ctx, worker.ID, first.Attempt, render(t, first)); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked worker completed a tile: %v", err)
	}
	reassigned := assignment(t, s, next.ID)
	if reassigned.Tile != first.Tile || reassigned.Attempt == first.Attempt {
		t.Fatalf("revocation didn't release lease: %+v", reassigned)
	}
	pixels := render(t, reassigned)
	start := make(chan struct{})
	cancelled, completed := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		cancelled <- s.Cancel(ctx, owner.ID, id)
	}()
	go func() {
		<-start
		completed <- s.Complete(ctx, next.ID, reassigned.Attempt, pixels)
	}()
	close(start)
	cancelErr, completeErr := <-cancelled, <-completed
	j, err := s.Job(ctx, owner.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case cancelErr == nil && errors.Is(completeErr, ErrConflict):
		if j.State != "cancelled" || j.Done != 0 {
			t.Fatalf("cancelled job accepted a result: %+v", j)
		}
	case errors.Is(cancelErr, ErrConflict) && completeErr == nil:
		if j.State != "completed" || j.Done != 1 {
			t.Fatalf("completion was not committed: %+v", j)
		}
	default:
		t.Fatalf("exactly one terminal mutation must win: cancel %v, completion %v", cancelErr, completeErr)
	}
}

func TestSchedulerRotatesJobs(t *testing.T) {
	s, now, _ := testStore(t)
	a, b := issue(t, s, "submitter"), issue(t, s, "submitter")
	worker := issue(t, s, "worker")
	first := submit(t, s, a.ID, 4)
	*now = now.Add(time.Millisecond)
	second := submit(t, s, b.ID, 4)
	for i, job := range []string{first, second, first, second} {
		got := assignment(t, s, worker.ID)
		if got.Job != job {
			t.Fatalf("dispatch %d chose %s, want %s", i, got.Job, job)
		}
		if err := s.Complete(t.Context(), worker.ID, got.Attempt, render(t, got)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAvailabilityMetricsFollowHeartbeatLifecycle(t *testing.T) {
	s, now, _ := testStore(t)
	worker := issue(t, s, "worker")
	syncWorker(t, s, worker.ID, true)
	seen := *now
	assertAvailability := func(want int) {
		t.Helper()
		metrics, err := s.Metrics(t.Context())
		if err != nil || metrics.Workers != want || !metrics.ObservedAt.Equal(*now) {
			t.Fatalf("metrics=%+v, err=%v, want workers=%d", metrics, err, want)
		}
		nodes, err := s.Nodes(t.Context())
		if err != nil || len(nodes) != 1 {
			t.Fatalf("nodes=%+v, err=%v", nodes, err)
		}
		if nodes[0].ID != worker.ID || nodes[0].Available != (want == 1) || !nodes[0].LastSeen.Equal(seen) {
			t.Fatalf("node disagrees with availability=%d or last heartbeat=%v: %+v", want, seen, nodes[0])
		}
	}
	assertAvailability(1)
	*now = seen.Add(testLease - time.Millisecond)
	assertAvailability(1)
	*now = seen.Add(testLease)
	assertAvailability(0)
	*now = now.Add(time.Millisecond)
	assertAvailability(0)
	syncWorker(t, s, worker.ID, true)
	seen = *now
	assertAvailability(1)
	syncWorker(t, s, worker.ID, false)
	assertAvailability(0)
	syncWorker(t, s, worker.ID, true)
	assertAvailability(1)
	if err := s.Revoke(t.Context(), worker.ID); err != nil {
		t.Fatal(err)
	}
	assertAvailability(0)
	if _, err := s.Sync(t.Context(), worker.ID, Heartbeat{OS: "linux", Arch: "amd64", Slots: 1, MemoryMiB: work.TaskMemoryMiB, Available: true}); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked worker recovered: %v", err)
	}
	assertAvailability(0)
}

func TestSubmissionCapacityLimitsRemainDistinctAndOwnerScoped(t *testing.T) {
	for _, history := range []bool{false, true} {
		name, limit, wantErr := "active", MaxActive, ErrActiveCapacity
		if history {
			name, limit, wantErr = "history", MaxJobs, ErrHistoryCapacity
		}
		t.Run(name, func(t *testing.T) {
			s, _, _ := testStore(t)
			owner, other := issue(t, s, "submitter"), issue(t, s, "submitter")
			ids := make([]string, 0, limit)
			for range limit {
				id := submit(t, s, owner.ID, 16)
				ids = append(ids, id)
				if history {
					if err := s.Cancel(t.Context(), owner.ID, id); err != nil {
						t.Fatal(err)
					}
				}
			}
			spec := work.Spec{Kind: work.Kind, Width: 16, Height: 16, Rows: 16, Iterations: 8}
			_, err := s.Submit(t.Context(), other.ID, spec)
			if !errors.Is(err, wantErr) || !errors.Is(err, ErrCapacity) {
				t.Fatalf("got %v, want %v", err, wantErr)
			}
			jobs, err := s.Jobs(t.Context(), other.ID)
			if err != nil || len(jobs) != 0 {
				t.Fatalf("other submitter sees jobs: %+v, %v", jobs, err)
			}
			jobs, err = s.Jobs(t.Context(), owner.ID)
			if err != nil || len(jobs) != limit {
				t.Fatalf("capacity changed: jobs=%d, err=%v", len(jobs), err)
			}
			if history {
				if err := s.Delete(t.Context(), owner.ID, ids[0]); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := s.Cancel(t.Context(), owner.ID, ids[0]); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Submit(t.Context(), other.ID, spec); err != nil {
				t.Fatalf("capacity did not recover after freeing one slot: %v", err)
			}
		})
	}
}

func TestWindowsWorkerSyncAcceptedAndUnsupportedOSRejected(t *testing.T) {
	ctx := t.Context()
	s, _, _ := testStore(t)
	submitter, err := s.Issue(ctx, "submitter")
	if err != nil {
		t.Fatal(err)
	}
	winWorker, err := s.Issue(ctx, "worker")
	if err != nil {
		t.Fatal(err)
	}
	submit(t, s, submitter.ID, 16)

	workReply, err := s.Sync(ctx, winWorker.ID, Heartbeat{
		OS: "windows", Arch: "amd64", Slots: 1, MemoryMiB: work.TaskMemoryMiB, Available: true,
	})
	if err != nil || len(workReply.Assignments) != 1 {
		t.Fatalf("windows worker sync failed: reply=%+v err=%v", workReply, err)
	}

	if _, err := s.Sync(ctx, winWorker.ID, Heartbeat{
		OS: "plan9", Arch: "amd64", Slots: 1, MemoryMiB: work.TaskMemoryMiB, Available: true,
	}); !errors.Is(err, ErrInput) {
		t.Fatalf("expected ErrInput for unsupported OS, got %v", err)
	}
}
