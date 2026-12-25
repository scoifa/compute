package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/scoifa/compute/internal/work"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

const (
	MaxJobs       = 48
	MaxActive     = 12
	MaxPrincipals = 256
	MaxAttempts   = 4
	MaxSlots      = 16
	TaskTimeout   = 60 * time.Second
)

var (
	ErrNotFound        = errors.New("resource not found")
	ErrDenied          = errors.New("credential is inactive")
	ErrConflict        = errors.New("operation conflicts with current state")
	ErrCapacity        = errors.New("capacity reached")
	ErrInput           = errors.New("invalid request")
	ErrActiveCapacity  = fmt.Errorf("%w: active queue full", ErrCapacity)
	ErrHistoryCapacity = fmt.Errorf("%w: retained job history full", ErrCapacity)
)

type Principal struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}
type Credential struct {
	Principal
	Token string `json:"token"`
}

type Store struct {
	db           *sql.DB
	lease        time.Duration
	now          func() time.Time
	androidARM64 bool
}

// Option configures a store before it begins serving requests.
type Option func(*Store)

// WithExperimentalAndroidARM64 enables single-slot native Android ARM64 workers.
// It is intended only for an explicitly approved, disposable prototype.
func WithExperimentalAndroidARM64() Option {
	return func(s *Store) { s.androidARM64 = true }
}

func Open(ctx context.Context, path string, lease time.Duration, options ...Option) (*Store, error) {
	if lease < 2*time.Second || lease > 30*time.Second {
		return nil, fmt.Errorf("lease must be 2–30 seconds")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(3000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, lease: lease, now: time.Now}
	for _, option := range options {
		option(s)
	}
	err = s.tx(ctx, func(t *sql.Tx) error {
		var version int
		if err := t.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		switch version {
		case 0:
			_, err := t.ExecContext(ctx, schema)
			return err
		case 1:
			return nil
		default:
			return fmt.Errorf("database schema version %d is unsupported", version)
		}
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	t, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err := f(t); err != nil {
		return err
	}
	return t.Commit()
}

func (s *Store) Issue(ctx context.Context, role string) (Credential, error) {
	if role != "worker" && role != "submitter" && role != "reader" {
		return Credential{}, ErrInput
	}
	c := Credential{Principal: Principal{ID: rand.Text(), Role: role}, Token: rand.Text() + rand.Text()}
	digest := sha256.Sum256([]byte(c.Token))
	err := s.tx(ctx, func(t *sql.Tx) error {
		var n int
		if err := t.QueryRowContext(ctx, "SELECT count(*) FROM principals").Scan(&n); err != nil {
			return err
		}
		if n >= MaxPrincipals {
			return ErrCapacity
		}
		_, err := t.ExecContext(ctx, "INSERT INTO principals(id,role,digest) VALUES(?,?,?)", c.ID, role, digest[:])
		return err
	})
	return c, err
}

func (s *Store) Authenticate(ctx context.Context, token string) (Principal, error) {
	hash := sha256.Sum256([]byte(token))
	var p Principal
	err := s.db.QueryRowContext(ctx, "SELECT id,role FROM principals WHERE digest=? AND revoked=0", hash[:]).Scan(&p.ID, &p.Role)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrDenied
	}
	return p, err
}

func check(ctx context.Context, t *sql.Tx, id, role string) error {
	var found bool
	err := t.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM principals WHERE id=? AND role=? AND revoked=0)", id, role).Scan(&found)
	if err == nil && !found {
		return ErrDenied
	}
	return err
}

func (s *Store) Revoke(ctx context.Context, id string) error {
	return s.tx(ctx, func(t *sql.Tx) error {
		res, err := t.ExecContext(ctx, "UPDATE principals SET revoked=1 WHERE id=?", id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrNotFound
		}
		if _, err := t.ExecContext(ctx, "UPDATE workers SET available=0 WHERE id=?", id); err != nil {
			return err
		}
		if _, err := t.ExecContext(ctx, "UPDATE tiles SET expires=0 WHERE worker=? AND state IN ('leased','running')", id); err != nil {
			return err
		}
		return expire(ctx, t, s.now().UnixMilli())
	})
}

func expire(ctx context.Context, t *sql.Tx, now int64) error {
	_, err := t.ExecContext(ctx, `UPDATE tiles SET state=CASE WHEN tries>=? THEN 'failed' ELSE 'queued' END,
		worker=NULL,attempt=NULL,expires=0,hard_until=0 WHERE state IN ('leased','running') AND (expires<=? OR hard_until<=?)`, MaxAttempts, now, now)
	if err != nil {
		return err
	}
	if _, err = t.ExecContext(ctx, `UPDATE jobs SET state='failed' WHERE state='active' AND EXISTS(SELECT 1 FROM tiles WHERE job=jobs.id AND state='failed')`); err != nil {
		return err
	}
	_, err = t.ExecContext(ctx, `UPDATE tiles SET state='cancelled' WHERE state IN ('queued','leased','running') AND job IN (SELECT id FROM jobs WHERE state='failed')`)
	return err
}

func (s *Store) Expire(ctx context.Context) error {
	return s.tx(ctx, func(t *sql.Tx) error { return expire(ctx, t, s.now().UnixMilli()) })
}

type Job struct {
	ID       string    `json:"id"`
	Spec     work.Spec `json:"spec"`
	State    string    `json:"state"`
	Created  time.Time `json:"created"`
	Tiles    int       `json:"tiles"`
	Done     int       `json:"done"`
	Attempts int       `json:"attempts"`
	Busy     int       `json:"busy"`
}

func (s *Store) Submit(ctx context.Context, owner string, spec work.Spec) (string, error) {
	if err := spec.Validate(); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInput, err)
	}
	id := rand.Text()
	err := s.tx(ctx, func(t *sql.Tx) error {
		if err := check(ctx, t, owner, "submitter"); err != nil {
			return err
		}
		if err := expire(ctx, t, s.now().UnixMilli()); err != nil {
			return err
		}
		var n, active int
		if err := t.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(state='active'),0) FROM jobs").Scan(&n, &active); err != nil {
			return err
		}
		if active >= MaxActive {
			return ErrActiveCapacity
		}
		if n >= MaxJobs {
			return ErrHistoryCapacity
		}
		if _, err := t.ExecContext(ctx, `INSERT INTO jobs(id,owner,kind,width,height,iterations,rows,state,created)
			VALUES(?,?,?,?,?,?,?,'active',?)`, id, owner, spec.Kind, spec.Width, spec.Height, spec.Iterations, spec.Rows, s.now().UnixMilli()); err != nil {
			return err
		}
		for start := 0; start < spec.Height; start += spec.Rows {
			if _, err := t.ExecContext(ctx, "INSERT INTO tiles(job,start,end,state) VALUES(?,?,?,'queued')", id, start, min(start+spec.Rows, spec.Height)); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

const jobQuery = `SELECT j.id,j.kind,j.width,j.height,j.iterations,j.rows,j.state,j.created,
 count(t.start),sum(t.state='completed'),sum(t.tries),sum(t.state IN ('leased','running'))
 FROM jobs j JOIN tiles t ON j.id=t.job WHERE j.owner=?`

type scanner interface{ Scan(...any) error }

func scanJob(row scanner) (Job, error) {
	var j Job
	var created int64
	err := row.Scan(&j.ID, &j.Spec.Kind, &j.Spec.Width, &j.Spec.Height, &j.Spec.Iterations, &j.Spec.Rows, &j.State, &created, &j.Tiles, &j.Done, &j.Attempts, &j.Busy)
	j.Created = time.UnixMilli(created).UTC()
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return j, err
}

func (s *Store) Jobs(ctx context.Context, owner string) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, jobQuery+" GROUP BY j.id ORDER BY j.created DESC,j.id", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) Job(ctx context.Context, owner, id string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, jobQuery+" AND j.id=? GROUP BY j.id", owner, id))
}

func (s *Store) Cancel(ctx context.Context, owner, id string) error {
	return s.tx(ctx, func(t *sql.Tx) error {
		if err := check(ctx, t, owner, "submitter"); err != nil {
			return err
		}
		res, err := t.ExecContext(ctx, "UPDATE jobs SET state='cancelled' WHERE id=? AND owner=? AND state='active'", id, owner)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrConflict
		}
		_, err = t.ExecContext(ctx, "UPDATE tiles SET state='cancelled' WHERE job=? AND state IN ('queued','leased','running')", id)
		return err
	})
}

func (s *Store) Delete(ctx context.Context, owner, id string) error {
	return s.tx(ctx, func(t *sql.Tx) error {
		if err := check(ctx, t, owner, "submitter"); err != nil {
			return err
		}
		res, err := t.ExecContext(ctx, "DELETE FROM jobs WHERE id=? AND owner=? AND state<>'active'", id, owner)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrConflict
		}
		return nil
	})
}

type Result struct {
	Spec   work.Spec `json:"spec"`
	Pixels []byte    `json:"pixels"`
}

func (s *Store) Result(ctx context.Context, owner, id string) (Result, error) {
	var result Result
	err := s.tx(ctx, func(t *sql.Tx) error {
		j, err := scanJob(t.QueryRowContext(ctx, jobQuery+" AND j.id=? GROUP BY j.id", owner, id))
		if err != nil {
			return err
		}
		if j.State != "completed" {
			return ErrConflict
		}
		result.Spec = j.Spec
		result.Pixels = make([]byte, 0, j.Spec.Width*j.Spec.Height)
		rows, err := t.QueryContext(ctx, "SELECT pixels FROM tiles WHERE job=? ORDER BY start", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p []byte
			if err := rows.Scan(&p); err != nil {
				return err
			}
			result.Pixels = append(result.Pixels, p...)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(result.Pixels) != j.Spec.Width*j.Spec.Height {
			return fmt.Errorf("inconsistent result size")
		}
		return nil
	})
	return result, err
}
