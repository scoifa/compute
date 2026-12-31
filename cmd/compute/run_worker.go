package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/worker"
)

func runEmbeddedWorker(ctx context.Context, cfg cliConfig, args []string, out io.Writer) error {
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	f.SetOutput(out)
	state := f.String("state", cfg.State, "private local control directory")
	cpu := f.Int("cpu", 1, "maximum CPU parallelism in cores")
	concurrent := f.Int("concurrency", 1, "maximum active tiles")
	memory := f.Int("memory", 64, "built-in workload memory budget in MiB")
	policy := f.String("policy", "manual", "availability policy (manual or schedule)")
	window := f.String("schedule", "", "daily availability window, HH:MM-HH:MM")
	zone := f.String("schedule-zone", "UTC", "IANA timezone for the daily schedule")
	requireAC := f.Bool("require-ac", false, "detach automatically when AC power is unplugged (Linux sysfs)")
	maxTempC := f.Int("max-temp-c", 0, "detach automatically above this CPU temperature in Celsius (0=disabled, 40-95)")
	poll := f.Duration("poll", 500*time.Millisecond, "heartbeat interval, 100ms–1s")
	if err := f.Parse(args); err != nil {
		return err
	}
	var schedule *worker.DailySchedule
	var err error
	switch *policy {
	case "manual":
		if *window != "" || *zone != "UTC" {
			return fmt.Errorf("schedule flags require --policy schedule")
		}
	case "schedule":
		schedule, err = worker.ParseDailySchedule(*window, *zone)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported availability policy %q", *policy)
	}
	hostPolicy := &worker.HostPolicy{RequireAC: *requireAC, MaxTempC: *maxTempC}
	if err := hostPolicy.Validate(); err != nil {
		return err
	}
	if f.NArg() != 0 || *cpu < 1 || *cpu > runtime.GOMAXPROCS(0) || *concurrent < 1 ||
		*concurrent > *cpu || *concurrent > 16 || *memory < 32**concurrent || *memory > 1024*1024 ||
		*poll < 100*time.Millisecond || *poll > time.Second || cfg.Token == "" {
		return fmt.Errorf("invalid CPU, memory, concurrency, poll, or credential settings (run `compute init` first)")
	}
	runtime.GOMAXPROCS(*cpu)
	debug.SetMemoryLimit(int64(*memory) << 20)
	token, err := api.Token(cfg.Token)
	if err != nil {
		return fmt.Errorf("read token: %w", err)
	}
	client, err := api.NewClient(cfg.URL, token, cfg.CA)
	if err != nil {
		return err
	}
	slog.Info("worker starting", "url", cfg.URL, "cpu", *cpu, "concurrency", *concurrent, "memory_budget_mib", *memory, "policy", *policy)
	return worker.Run(ctx, client, worker.Options{
		State:     *state,
		Slots:     *concurrent,
		MemoryMiB: *memory,
		Poll:      *poll,
		Schedule:  schedule,
		Host:      hostPolicy,
	})
}
