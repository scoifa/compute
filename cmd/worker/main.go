package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/worker"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("worker stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	base := flag.String("url", "https://localhost:8443", "coordinator origin")
	ca := flag.String("ca", "", "optional CA certificate file")
	tokenFile := flag.String("token", "", "worker credential file")
	state := flag.String("state", ".compute-worker", "private local control directory")
	cpu := flag.Int("cpu", 1, "maximum CPU parallelism in cores")
	concurrent := flag.Int("concurrency", 1, "maximum active tiles")
	memory := flag.Int("memory", 64, "built-in workload memory budget in MiB")
	policy := flag.String("policy", "manual", "availability policy (manual or schedule)")
	window := flag.String("schedule", "", "daily availability window, HH:MM-HH:MM")
	zone := flag.String("schedule-zone", "UTC", "IANA timezone for the daily schedule")
	requireAC := flag.Bool("require-ac", false, "detach automatically when AC power is unplugged (fails closed if unreadable)")
	maxTempC := flag.Int("max-temp-c", 0, "detach automatically above this CPU temperature in Celsius (0=disabled, 40-95)")
	poll := flag.Duration("poll", 500*time.Millisecond, "heartbeat interval, 100ms–1s")
	flag.Parse()
	schedule, err := availabilitySchedule(*policy, *window, *zone)
	if err != nil {
		return err
	}
	hostPolicy := &worker.HostPolicy{RequireAC: *requireAC, MaxTempC: *maxTempC}
	if err := hostPolicy.Validate(); err != nil {
		return err
	}
	if flag.NArg() != 0 || *cpu < 1 || *cpu > runtime.GOMAXPROCS(0) || *concurrent < 1 ||
		*concurrent > *cpu || *concurrent > 16 || *memory < 32**concurrent || *memory > 1024*1024 || *tokenFile == "" {
		return fmt.Errorf("invalid CPU, memory, concurrency or credential settings")
	}
	worker.RestrictUmask()
	runtime.GOMAXPROCS(*cpu)
	debug.SetMemoryLimit(int64(*memory) << 20)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token, err := api.Token(*tokenFile)
	if err != nil {
		return err
	}
	c, err := api.NewClient(*base, token, *ca)
	if err != nil {
		return err
	}
	slog.Info("worker starting", "cpu", *cpu, "concurrency", *concurrent, "memory_budget_mib", *memory, "policy", *policy, "require_ac", *requireAC, "max_temp_c", *maxTempC)
	return worker.Run(ctx, c, worker.Options{State: *state, Slots: *concurrent, MemoryMiB: *memory, Poll: *poll, Schedule: schedule, Host: hostPolicy})
}

func availabilitySchedule(policy, window, zone string) (*worker.DailySchedule, error) {
	switch policy {
	case "manual":
		if window != "" || zone != "UTC" {
			return nil, fmt.Errorf("schedule flags require --policy schedule")
		}
		return nil, nil
	case "schedule":
		return worker.ParseDailySchedule(window, zone)
	default:
		return nil, fmt.Errorf("unsupported availability policy %q", policy)
	}
}
