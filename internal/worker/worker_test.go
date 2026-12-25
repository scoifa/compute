package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLocalPauseInvalidatesScopeBeforeResume(t *testing.T) {
	dir := t.TempDir()
	g := &gate{}
	update := func() { g.update(t.Context(), !Paused(dir)) }
	update()
	before := g.current()
	if before == nil {
		t.Fatal("manual worker did not start available")
	}
	if err := SetPaused(dir, true); err != nil {
		t.Fatal(err)
	}
	update()
	if g.current() != nil || !errors.Is(before.Err(), context.Canceled) {
		t.Fatal("pause did not cancel existing local work")
	}
	if err := SetPaused(dir, false); err != nil {
		t.Fatal(err)
	}
	update()
	after := g.current()
	if after == nil || after == before || after.Err() != nil {
		t.Fatal("resume did not create a fresh rendering scope")
	}
}

func TestRejectCapacityBeforeOpeningWorkerState(t *testing.T) {
	opt := Options{State: t.TempDir(), Slots: 1, MemoryMiB: 1, Poll: 500 * time.Millisecond}
	if err := Run(t.Context(), nil, opt); err == nil {
		t.Fatal("accepted an inadequate local memory limit")
	}
}

func TestLocalStatusSnapshotAndStopMarker(t *testing.T) {
	dir := t.TempDir()
	if err := WriteStatus(dir, Status{
		Available:   true,
		Policy:      "manual",
		Slots:       2,
		MemoryMiB:   128,
		ActiveTasks: 1,
		CurrentTask: "mandelbrot-v1",
	}); err != nil {
		t.Fatalf("WriteStatus: %v", err)
	}
	if err := RequestStop(dir); err != nil {
		t.Fatalf("RequestStop: %v", err)
	}
	got, err := ReadStatus(dir)
	if err != nil {
		t.Fatalf("ReadStatus: %v", err)
	}
	if !got.Stopped || got.Available || got.Slots != 2 || got.MemoryMiB != 128 || got.CurrentTask != "mandelbrot-v1" {
		t.Fatalf("unexpected status after stop: %+v", got)
	}
	if err := ClearStop(dir); err != nil {
		t.Fatalf("ClearStop: %v", err)
	}
	got, err = ReadStatus(dir)
	if err != nil {
		t.Fatalf("ReadStatus after ClearStop: %v", err)
	}
	if got.Stopped || !got.Available {
		t.Fatalf("expected stop cleared and available restored: %+v", got)
	}
}
