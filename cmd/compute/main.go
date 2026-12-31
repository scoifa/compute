package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"syscall"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/gpu"
	"github.com/scoifa/compute/internal/panel"
	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
	"github.com/scoifa/compute/internal/worker"
)

const usage = `compute [--url URL --ca PATH --token PATH] COMMAND
  init [--url URL --ca PATH --token PATH --state DIR]  save local defaults (paths only, no secrets)
  config                           show resolved coordinator URL and local paths
  run [--cpu N --concurrency N --memory MiB ...]       run volunteer worker using saved config
  issue worker|submitter|reader    issue one credential (JSON, includes secret)
  revoke PRINCIPAL_ID
  nodes                            enrolled worker status (operators)
  metrics                          aggregate metrics (operators/readers)
  submit [--width N --height N --iterations N --rows N]
  jobs
  status JOB
  watch [--interval 1s] JOB        stream JSON progress until terminal or Ctrl-C
  cancel JOB
  delete JOB                       remove terminal job history and result
  download JOB FILE                write a new PNG file
  local [--width N --height N --iterations N --rows N] FILE
  worker pause|resume|stop|status [STATE_DIRECTORY]
  gpu [--nvidia-fixture FILE] [--amd-fixture FILE]     read-only GPU capability report (disabled by default)
  panel [--state DIR] [--listen 127.0.0.1:0] [--fixture FILE]
`

func main() {
	worker.RestrictUmask()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("compute", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() { fmt.Fprint(out, usage) }
	base := flags.String("url", defaultCoordinatorURL, "HTTPS coordinator")
	ca := flags.String("ca", "", "CA certificate")
	tokenFile := flags.String("token", "", "credential file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	setFlags := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	args = flags.Args()
	if len(args) == 0 {
		flags.Usage()
		return nil
	}
	cfg, err := resolveCLIConfig(*base, *ca, *tokenFile, "", setFlags)
	if err != nil {
		return err
	}
	command, rest := args[0], args[1:]
	emit := func(v any) error { e := json.NewEncoder(out); e.SetIndent("", "  "); return e.Encode(v) }
	if command == "init" {
		f := flag.NewFlagSet("init", flag.ContinueOnError)
		f.SetOutput(out)
		initURL := f.String("url", cfg.URL, "HTTPS coordinator origin")
		initCA := f.String("ca", cfg.CA, "CA certificate file path")
		initToken := f.String("token", cfg.Token, "credential file path")
		initState := f.String("state", cfg.State, "local worker state directory")
		if err := f.Parse(rest); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return fmt.Errorf("init accepts flags only")
		}
		savedPath, saved, err := saveCLIConfig(cliConfig{
			URL:   *initURL,
			CA:    *initCA,
			Token: *initToken,
			State: *initState,
		})
		if err != nil {
			return err
		}
		return emit(map[string]any{"config_file": savedPath, "config": saved})
	}
	if command == "config" {
		if len(rest) != 0 {
			return fmt.Errorf("config accepts no arguments")
		}
		return emit(cfg)
	}
	if command == "run" {
		return runEmbeddedWorker(ctx, cfg, rest, out)
	}
	if command == "worker" {
		if len(rest) < 1 || len(rest) > 2 {
			return fmt.Errorf("use compute worker pause|resume|stop|status [STATE_DIRECTORY]")
		}
		stateDir := cfg.State
		if len(rest) == 2 {
			stateDir = rest[1]
		}
		switch rest[0] {
		case "pause":
			return worker.SetPaused(stateDir, true)
		case "resume":
			return errors.Join(worker.ClearStop(stateDir), worker.SetPaused(stateDir, false))
		case "stop":
			return worker.RequestStop(stateDir)
		case "status":
			status, err := worker.ReadStatus(stateDir)
			if err != nil {
				return err
			}
			return emit(status)
		default:
			return fmt.Errorf("unknown worker control")
		}
	}
	if command == "gpu" {
		f := flag.NewFlagSet("gpu", flag.ContinueOnError)
		f.SetOutput(out)
		nvidiaFixture := f.String("nvidia-fixture", "", "synthetic nvidia-smi CSV fixture file")
		amdFixture := f.String("amd-fixture", "", "synthetic amd-smi JSON fixture file")
		if err := f.Parse(rest); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return fmt.Errorf("gpu accepts no positional arguments")
		}
		opt := gpu.ProbeOptions{Live: *nvidiaFixture == "" && *amdFixture == ""}
		if *nvidiaFixture != "" {
			file, err := os.Open(*nvidiaFixture)
			if err != nil {
				return err
			}
			defer file.Close()
			opt.NVIDIAFixture = file
		}
		if *amdFixture != "" {
			file, err := os.Open(*amdFixture)
			if err != nil {
				return err
			}
			defer file.Close()
			opt.AMDFixture = file
		}
		report, err := gpu.Inspect(ctx, opt)
		if err != nil {
			return err
		}
		return emit(report)
	}
	if command == "panel" {
		f := flag.NewFlagSet("panel", flag.ContinueOnError)
		f.SetOutput(out)
		stateDir := f.String("state", cfg.State, "private local worker state directory")
		listen := f.String("listen", "127.0.0.1:0", "loopback listen address")
		fixturePath := f.String("fixture", "", "optional JSON status fixture file")
		if err := f.Parse(rest); err != nil {
			return err
		}
		if f.NArg() != 0 || *stateDir == "" {
			return fmt.Errorf("use compute panel [--state STATE_DIRECTORY] [--listen 127.0.0.1:0] [--fixture FILE]")
		}
		if err := panel.ValidateLoopbackAddress(*listen); err != nil {
			return err
		}
		var fixture *worker.Status
		if *fixturePath != "" {
			raw, err := os.ReadFile(*fixturePath)
			if err != nil {
				return err
			}
			var parsed worker.Status
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return fmt.Errorf("parse --fixture: %w", err)
			}
			fixture = &parsed
		}
		handler, err := panel.NewHandler(panel.Options{StateDir: *stateDir, Fixture: fixture})
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", *listen)
		if err != nil {
			return err
		}
		defer listener.Close()
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 3 * time.Second,
			ReadTimeout:       5 * time.Second,
			WriteTimeout:      5 * time.Second,
			IdleTimeout:       15 * time.Second,
			MaxHeaderBytes:    8192,
		}
		tcpAddr, ok := listener.Addr().(*net.TCPAddr)
		if ok && tcpAddr.IP.To4() != nil {
			fmt.Fprintf(out, "http://127.0.0.1:%d/\n", tcpAddr.Port)
		} else if ok {
			fmt.Fprintf(out, "http://[::1]:%d/\n", tcpAddr.Port)
		} else {
			fmt.Fprintf(out, "http://localhost/\n")
		}
		done := make(chan error, 1)
		go func() { done <- srv.Serve(listener) }()
		select {
		case err := <-done:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := srv.Shutdown(shutdown)
			cancel()
			if err != nil {
				_ = srv.Close()
			}
			return err
		}
	}
	watchInterval := time.Second
	if command == "watch" {
		f := flag.NewFlagSet("watch", flag.ContinueOnError)
		f.SetOutput(out)
		f.DurationVar(&watchInterval, "interval", time.Second, "poll interval, 100ms–1m")
		if err := f.Parse(rest); err != nil {
			return err
		}
		if watchInterval < 100*time.Millisecond || watchInterval > time.Minute {
			return fmt.Errorf("watch interval must be 100ms–1m")
		}
		rest = f.Args()
	}
	var spec work.Spec
	if command == "submit" || command == "local" {
		f := flag.NewFlagSet(command, flag.ContinueOnError)
		f.SetOutput(out)
		f.IntVar(&spec.Width, "width", 1024, "image width")
		f.IntVar(&spec.Height, "height", 768, "image height")
		f.IntVar(&spec.Iterations, "iterations", 2048, "iteration bound")
		f.IntVar(&spec.Rows, "rows", 32, "rows per tile")
		spec.Kind = work.Kind
		if err := f.Parse(rest); err != nil {
			return err
		}
		if err := spec.Validate(); err != nil {
			return err
		}
		rest = f.Args()
		if command == "local" {
			if len(rest) != 1 {
				return fmt.Errorf("local requires an output path")
			}
			var pixels []byte
			for y := 0; y < spec.Height; y += spec.Rows {
				p, err := work.Render(ctx, work.Tile{Spec: spec, Start: y, End: min(y+spec.Rows, spec.Height)})
				if err != nil {
					return err
				}
				pixels = append(pixels, p...)
			}
			return pngFile(rest[0], store.Result{Spec: spec, Pixels: pixels})
		}
	}
	token, err := api.Token(cfg.Token)
	if err != nil {
		return fmt.Errorf("read --token: %w", err)
	}
	c, err := api.NewClient(cfg.URL, token, cfg.CA)
	if err != nil {
		return err
	}
	call := func(method, p string, in, v any) error { return c.Call(ctx, method, p, in, v) }
	count := map[string]int{"issue": 1, "revoke": 1, "nodes": 0, "metrics": 0, "submit": 0, "jobs": 0, "status": 1, "watch": 1, "cancel": 1, "delete": 1, "download": 2}
	n, ok := count[command]
	if !ok || len(rest) != n {
		return fmt.Errorf("invalid command or arguments; use compute --help")
	}
	var job string
	if n > 0 && command != "issue" {
		first := rest[0]
		if len(first) != 26 || path.Clean(first) != first {
			return fmt.Errorf("invalid identifier")
		}
		for _, ch := range first {
			if !(ch >= 'A' && ch <= 'Z' || ch >= '2' && ch <= '7') {
				return fmt.Errorf("invalid identifier")
			}
		}
		job = "/v1/jobs/" + first
	}
	var result any
	method, endpoint := http.MethodGet, ""
	var body any
	switch command {
	case "issue":
		method, endpoint, body, result = http.MethodPost, "/v1/credentials", map[string]string{"role": rest[0]}, &store.Credential{}
	case "revoke":
		return call(http.MethodDelete, "/v1/credentials/"+rest[0], nil, nil)
	case "nodes":
		endpoint, result = "/v1/nodes", &[]store.Node{}
	case "metrics":
		endpoint, result = "/v1/metrics", &store.Metrics{}
	case "jobs":
		endpoint, result = "/v1/jobs", &[]store.Job{}
	case "submit":
		method, endpoint, body, result = http.MethodPost, "/v1/jobs", spec, &map[string]string{}
	case "status":
		endpoint, result = job, &store.Job{}
	case "watch":
		return watchJob(ctx, c, job, rest[0], watchInterval, out)
	case "cancel":
		return call(http.MethodPost, job+"/cancel", nil, nil)
	case "delete":
		return call(http.MethodDelete, job, nil, nil)
	case "download":
		var p store.Result
		if err := call(http.MethodGet, job+"/result", nil, &p); err != nil {
			return err
		}
		return pngFile(rest[1], p)
	}
	if err := call(method, endpoint, body, result); err != nil {
		return err
	}
	return emit(result)
}

func pngFile(path string, r store.Result) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = errors.Join(work.PNG(f, r.Spec, r.Pixels), f.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
