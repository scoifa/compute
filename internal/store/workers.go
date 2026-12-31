package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	"github.com/scoifa/compute/internal/work"
)

type Heartbeat struct {
	OS        string   `json:"os"`
	Arch      string   `json:"arch"`
	Slots     int      `json:"slots"`
	MemoryMiB int      `json:"memory_mib"`
	Available bool     `json:"available"`
	Active    []string `json:"active"`
}

type Assignment struct {
	Job     string    `json:"job"`
	Attempt string    `json:"attempt"`
	Tile    work.Tile `json:"tile"`
}

type Work struct {
	Keep        []string     `json:"keep"`
	Assignments []Assignment `json:"assignments"`
	LeaseMillis int64        `json:"lease_ms"`
}

func (s *Store) Sync(ctx context.Context, id string, h Heartbeat) (Work, error) {
	out := Work{LeaseMillis: s.lease.Milliseconds()}
	supported := (h.OS == "linux" || h.OS == "windows") && (h.Arch == "amd64" || h.Arch == "arm64")
	if s.androidARM64 && h.OS == "android" && h.Arch == "arm64" && h.Slots == 1 {
		supported = true
	}
	if !supported ||
		h.Slots < 1 || h.Slots > MaxSlots || h.MemoryMiB < work.TaskMemoryMiB*h.Slots || h.MemoryMiB > 1024*1024 || len(h.Active) > MaxSlots {
		return out, ErrInput
	}
	requested := map[string]bool{}
	for _, a := range h.Active {
		if len(a) != 26 || requested[a] {
			return out, ErrInput
		}
		requested[a] = true
	}
	err := s.tx(ctx, func(t *sql.Tx) error {
		if err := check(ctx, t, id, "worker"); err != nil {
			return err
		}
		now := s.now()
		if err := expire(ctx, t, now.UnixMilli()); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `INSERT INTO workers(id,os,arch,slots,memory,available,seen) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET os=excluded.os,arch=excluded.arch,slots=excluded.slots,
		memory=excluded.memory,available=excluded.available,seen=excluded.seen`,
			id, h.OS, h.Arch, h.Slots, h.MemoryMiB, h.Available, now.UnixMilli())
		if err != nil {
			return err
		}
		rows, err := t.QueryContext(ctx, "SELECT attempt FROM tiles WHERE worker=? AND state IN ('leased','running') ORDER BY hard_until,attempt", id)
		if err != nil {
			return err
		}
		var existing []string
		for rows.Next() {
			var a string
			if err := rows.Scan(&a); err != nil {
				rows.Close()
				return err
			}
			existing = append(existing, a)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, a := range existing {
			if h.Available && requested[a] && len(out.Keep) < h.Slots {
				_, err = t.ExecContext(ctx, "UPDATE tiles SET state='running',expires=min(?,hard_until) WHERE attempt=?", now.Add(s.lease).UnixMilli(), a)
				out.Keep = append(out.Keep, a)
			} else {
				_, err = t.ExecContext(ctx, "UPDATE tiles SET expires=0 WHERE attempt=?", a)
			}
			if err != nil {
				return err
			}
		}
		if err := expire(ctx, t, now.UnixMilli()); err != nil {
			return err
		}
		if !h.Available {
			return nil
		}
		for i := len(out.Keep); i < h.Slots; i++ {
			var a Assignment
			w := &a.Tile.Spec
			err := t.QueryRowContext(ctx, `SELECT j.id,j.kind,j.width,j.height,j.iterations,j.rows,t.start,t.end
			FROM jobs j JOIN tiles t ON t.job=j.id WHERE j.state='active' AND t.state='queued' AND j.kind=?
			ORDER BY j.dispatch,j.created,j.id,t.start LIMIT 1`, work.Kind).
				Scan(&a.Job, &w.Kind, &w.Width, &w.Height, &w.Iterations, &w.Rows, &a.Tile.Start, &a.Tile.End)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			a.Attempt = rand.Text()
			if _, err := t.ExecContext(ctx, `UPDATE tiles SET state='leased',worker=?,attempt=?,tries=tries+1,expires=?,hard_until=?
				WHERE job=? AND start=?`, id, a.Attempt, now.Add(s.lease).UnixMilli(), now.Add(TaskTimeout).UnixMilli(), a.Job, a.Tile.Start); err != nil {
				return err
			}
			if _, err := t.ExecContext(ctx, "UPDATE jobs SET dispatch=(SELECT max(dispatch)+1 FROM jobs) WHERE id=?", a.Job); err != nil {
				return err
			}
			out.Assignments = append(out.Assignments, a)
		}
		return nil
	})
	return out, err
}

func (s *Store) Complete(ctx context.Context, id, attempt string, pixels []byte) error {
	return s.tx(ctx, func(t *sql.Tx) error {
		if err := check(ctx, t, id, "worker"); err != nil {
			return err
		}
		var job, state, jobState string
		var start, end, width, iterations int
		var expires, hard int64
		var accepted []byte
		err := t.QueryRowContext(ctx, `SELECT t.job,t.start,t.end,t.state,t.expires,t.hard_until,t.pixels,j.width,j.iterations,j.state
			FROM tiles t JOIN jobs j ON j.id=t.job WHERE t.attempt=? AND t.worker=?`, attempt, id).
			Scan(&job, &start, &end, &state, &expires, &hard, &accepted, &width, &iterations, &jobState)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if state == "completed" && (jobState == "active" || jobState == "completed") && bytes.Equal(accepted, pixels) {
			return nil
		}
		now := s.now().UnixMilli()
		if (state != "leased" && state != "running") || jobState != "active" || now >= expires || now >= hard {
			return ErrConflict
		}
		if len(pixels) != (end-start)*width {
			return ErrInput
		}
		for _, p := range pixels {
			if int(p) > 255*(iterations-1)/iterations {
				return ErrInput
			}
		}
		if _, err := t.ExecContext(ctx, "UPDATE tiles SET state='completed',pixels=? WHERE attempt=?", pixels, attempt); err != nil {
			return err
		}
		_, err = t.ExecContext(ctx, `UPDATE jobs SET state='completed' WHERE id=? AND NOT EXISTS
			(SELECT 1 FROM tiles WHERE job=? AND state<>'completed')`, job, job)
		return err
	})
}

type Node struct {
	ID        string    `json:"id"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	Kind      string    `json:"kind"`
	Slots     int       `json:"slots"`
	MemoryMiB int       `json:"memory_mib"`
	Available bool      `json:"available"`
	LastSeen  time.Time `json:"last_seen"`
	Active    int       `json:"active"`
}

func (s *Store) Nodes(ctx context.Context) ([]Node, error) {
	now := s.now().UnixMilli()
	rows, err := s.db.QueryContext(ctx, `SELECT w.id,w.os,w.arch,w.slots,w.memory,
		w.available AND w.seen>? AND p.revoked=0,w.seen,
		(SELECT count(*) FROM tiles WHERE worker=w.id AND state IN ('leased','running') AND expires>?)
		FROM workers w JOIN principals p ON p.id=w.id ORDER BY w.id`, now-s.lease.Milliseconds(), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		var n Node
		var seen int64
		if err := rows.Scan(&n.ID, &n.OS, &n.Arch, &n.Slots, &n.MemoryMiB, &n.Available, &seen, &n.Active); err != nil {
			return nil, err
		}
		n.Kind, n.LastSeen = work.Kind, time.UnixMilli(seen).UTC()
		out = append(out, n)
	}
	return out, rows.Err()
}

type Metrics struct {
	ObservedAt   time.Time `json:"observed_at"`
	Workers      int       `json:"workers_available"`
	ActiveJobs   int       `json:"jobs_active"`
	QueuedTiles  int       `json:"tiles_queued"`
	RunningTiles int       `json:"tiles_running"`
}

func (s *Store) Metrics(ctx context.Context) (Metrics, error) {
	observed := s.now().UTC()
	now := observed.UnixMilli()
	m := Metrics{ObservedAt: observed}
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM workers w JOIN principals p ON w.id=p.id WHERE p.revoked=0 AND w.available=1 AND w.seen>?),
		(SELECT count(*) FROM jobs WHERE state='active'),
		(SELECT count(*) FROM tiles WHERE state='queued'),
		(SELECT count(*) FROM tiles WHERE state IN ('leased','running') AND expires>?)`, now-s.lease.Milliseconds(), now).
		Scan(&m.Workers, &m.ActiveJobs, &m.QueuedTiles, &m.RunningTiles)
	return m, err
}
