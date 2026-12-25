package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
)

const marker = "paused"

func Paused(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, marker))
	return !errors.Is(err, os.ErrNotExist)
}

func SetPaused(dir string, on bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, marker)
	if on {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return f.Close()
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type gate struct {
	mu     sync.Mutex
	active context.Context
	cancel context.CancelFunc
}

func (g *gate) update(root context.Context, on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if on && g.active == nil {
		g.active, g.cancel = context.WithCancel(root)
	}
	if !on && g.active != nil {
		g.cancel()
		g.active = nil
		g.cancel = nil
	}
}
func (g *gate) current() context.Context {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active
}

type Options struct {
	State     string
	Slots     int
	MemoryMiB int
	Poll      time.Duration
	Schedule  *DailySchedule
	Host      *HostPolicy
	now       func() time.Time
}

type completed struct {
	attempt string
	pixels  []byte
	err     error
}
type running struct {
	ctx     context.Context
	cancel  context.CancelFunc
	pending []byte
	lease   *time.Timer
}

func Run(ctx context.Context, c *api.Client, opt Options) error {
	if opt.Slots < 1 || opt.Slots > store.MaxSlots || opt.Slots > runtime.GOMAXPROCS(0) ||
		opt.MemoryMiB < opt.Slots*work.TaskMemoryMiB || opt.MemoryMiB > 1024*1024 || opt.Poll < 100*time.Millisecond || opt.Poll > time.Second {
		return fmt.Errorf("unsupported worker capacity or poll interval")
	}
	if err := opt.Host.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(opt.State, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(opt.State, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("worker state already in use: %w", err)
	}
	if err := ClearStop(opt.State); err != nil {
		return err
	}
	rt, stop := context.WithCancel(ctx)
	defer stop()
	policyName := "manual"
	if opt.Schedule != nil {
		policyName = "schedule"
	}
	g := &gate{}
	if opt.now == nil {
		opt.now = time.Now
	}
	available := func() bool {
		return !Paused(opt.State) && !Stopped(opt.State) &&
			(opt.Schedule == nil || opt.Schedule.Allows(opt.now())) &&
			(opt.Host == nil || opt.Host.Allows())
	}
	g.update(rt, available())
	var watchers sync.WaitGroup
	watchers.Go(func() {
		t := time.NewTicker(75 * time.Millisecond)
		defer t.Stop()
		defer g.update(rt, false)
		for {
			select {
			case <-rt.Done():
				return
			case <-t.C:
				if Stopped(opt.State) {
					stop()
					return
				}
				g.update(rt, available())
			}
		}
	})
	defer func() { stop(); watchers.Wait() }()

	finished := make(chan completed, opt.Slots)
	slots := make(chan struct{}, opt.Slots)
	tasks := map[string]*running{}
	var renders sync.WaitGroup
	defer func() { stop(); renders.Wait() }()
	clear := func(attempt string) {
		if t := tasks[attempt]; t != nil {
			t.lease.Stop()
			t.cancel()
			delete(tasks, attempt)
		}
	}
	discard := func() {
		for id := range tasks {
			clear(id)
		}
	}
	defer discard()
	tick := time.NewTicker(opt.Poll)
	defer tick.Stop()
	h := store.Heartbeat{OS: runtime.GOOS, Arch: runtime.GOARCH, Slots: opt.Slots, MemoryMiB: opt.MemoryMiB}

	syncWork := func() error {
		h.Available = g.current() != nil && available()
		h.Active = nil
		for id, t := range tasks {
			if t.ctx.Err() != nil {
				clear(id)
				continue
			}
			h.Active = append(h.Active, id)
		}
		var reply store.Work
		// Limit each heartbeat call to the minimum configured lease. A failed
		// heartbeat makes the worker stop local work rather than trust stale authority.
		requestedAt := time.Now()
		call, cancel := context.WithTimeout(rt, 1300*time.Millisecond)
		err := c.Call(call, http.MethodPost, "/v1/work/sync", h, &reply)
		cancel()
		if err != nil {
			discard()
			var response *api.HTTPError
			if errors.As(err, &response) && (response.Status == 401 || response.Status == 403 || response.Status == 400) {
				return fmt.Errorf("worker enrollment or capacity rejected: %w", response)
			}
			if rt.Err() == nil {
				slog.Warn("heartbeat unavailable; local work stopped")
			}
			return nil
		}
		if reply.LeaseMillis < 2000 || reply.LeaseMillis > 30000 ||
			len(reply.Keep)+len(reply.Assignments) > opt.Slots {
			return fmt.Errorf("coordinator returned invalid lease capacity")
		}
		leaseUntil := requestedAt.Add(time.Duration(reply.LeaseMillis) * time.Millisecond)
		kept := map[string]bool{}
		for _, id := range reply.Keep {
			kept[id] = true
		}
		for id, t := range tasks {
			if !kept[id] || t.ctx.Err() != nil {
				clear(id)
				continue
			}
			t.lease.Reset(time.Until(leaseUntil))
		}
		for _, a := range reply.Assignments {
			local := g.current()
			if local == nil || !available() {
				break
			}
			if len(a.Attempt) != 26 || tasks[a.Attempt] != nil || len(tasks) >= opt.Slots {
				return fmt.Errorf("coordinator returned invalid assignment")
			}
			if err := a.Tile.Validate(); err != nil {
				return fmt.Errorf("coordinator returned unsupported tile: %w", err)
			}
			select {
			case slots <- struct{}{}:
			default:
				// A cancelled render is still unwinding. Leave this lease unacknowledged.
				continue
			}
			jobCtx, jobCancel := context.WithTimeout(local, store.TaskTimeout-2*time.Second)
			tasks[a.Attempt] = &running{ctx: jobCtx, cancel: jobCancel, lease: time.AfterFunc(time.Until(leaseUntil), jobCancel)}
			renders.Go(func() {
				defer func() { <-slots }()
				p, err := work.Render(jobCtx, a.Tile)
				select {
				case finished <- completed{a.Attempt, p, err}:
				case <-rt.Done():
				}
			})
		}
		// Bound network work between heartbeats even when many tiles finish together.
		for id, task := range tasks {
			if task.pending == nil || !available() {
				continue
			}
			if err := send(c, task.ctx, id, task.pending); terminal(err) {
				clear(id)
			}
			break
		}
		currentTask := ""
		if len(tasks) > 0 {
			currentTask = work.Kind
		}
		_ = WriteStatus(opt.State, Status{
			Available:   h.Available,
			Paused:      Paused(opt.State),
			Stopped:     Stopped(opt.State),
			Policy:      policyName,
			Slots:       opt.Slots,
			MemoryMiB:   opt.MemoryMiB,
			ActiveTasks: len(tasks),
			CurrentTask: currentTask,
		})
		return nil
	}
	if err := syncWork(); err != nil {
		return err
	}
	for {
		select {
		case <-rt.Done():
			g.update(rt, false)
			discard()
			_ = WriteStatus(opt.State, Status{
				Available: false,
				Paused:    Paused(opt.State),
				Stopped:   true,
				Policy:    policyName,
				Slots:     opt.Slots,
				MemoryMiB: opt.MemoryMiB,
			})
			grace, cancel := context.WithTimeout(context.Background(), time.Second)
			h.Available = false
			h.Active = nil
			_ = c.Call(grace, http.MethodPost, "/v1/work/sync", h, nil)
			cancel()
			return nil
		case <-tick.C:
			if err := syncWork(); err != nil {
				return err
			}
		case result := <-finished:
			t := tasks[result.attempt]
			if t == nil {
				continue
			}
			if result.err != nil || t.ctx.Err() != nil || !available() {
				clear(result.attempt)
				continue
			}
			t.pending = result.pixels

		}
	}
}

func send(c *api.Client, ctx context.Context, attempt string, pixels []byte) error {
	call, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	return c.Call(call, http.MethodPut, "/v1/work/attempts/"+attempt, map[string][]byte{"pixels": pixels}, nil)
}
func terminal(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return true
	}
	var e *api.HTTPError
	return errors.As(err, &e) && (e.Status == 400 || e.Status == 401 || e.Status == 403 || e.Status == 409)
}
