package gpu

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	VendorNVIDIA  = "nvidia"
	VendorAMD     = "amd"
	VendorUnknown = "unknown"

	RuntimeCUDA        = "cuda"
	RuntimeROCm        = "rocm"
	RuntimeUnsupported = "unsupported"

	MinSchedulableVRAMMiB = 1024
	MaxVRAMMiB            = 1024 * 1024
	maxInventoryBytes     = 1 << 20
	maxDevices            = 32
	probeTimeout          = 3 * time.Second
)

var (
	versionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,3}([-+][A-Za-z0-9.]+)?$`)
	gfxPattern     = regexp.MustCompile(`^gfx[0-9a-f]{3,4}$`)
	// Conservative allowlist of ROCm architectures with published Linux runtime support.
	supportedROCmTargets = map[string]bool{
		"gfx90a":  true,
		"gfx942":  true,
		"gfx1030": true,
		"gfx1100": true,
		"gfx1101": true,
		"gfx1102": true,
		"gfx1200": true,
		"gfx1201": true,
	}
)

// Report describes GPU compatibility metadata discovered on a Linux host without
// exposing hardware serial numbers, UUIDs, PCI addresses, or enabling device access.
type Report struct {
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	Enabled bool     `json:"enabled"`
	Devices []Device `json:"devices"`
}

// Device captures only the compatibility fields required to evaluate whether a
// reviewed workload could run on a local GPU once GPU participation is opted in.
type Device struct {
	ID               string `json:"id"`
	Vendor           string `json:"vendor"`
	Family           string `json:"family"`
	Architecture     string `json:"architecture"`
	Runtime          string `json:"runtime"`
	DriverVersion    string `json:"driver_version"`
	UsableVRAMMiB    int    `json:"usable_vram_mib"`
	Available        bool   `json:"available"`
	Schedulable      bool   `json:"schedulable"`
	UnschedulableWhy string `json:"unschedulable_reason,omitempty"`
}

// Requirement specifies the minimum compatibility constraints for a reviewed GPU workload.
type Requirement struct {
	Runtime       string   `json:"runtime"`
	MinVRAMMiB    int      `json:"min_vram_mib"`
	Architectures []string `json:"architectures,omitempty"`
}

// ProbeOptions controls read-only inventory discovery.
type ProbeOptions struct {
	Live          bool
	NVIDIAFixture io.Reader
	AMDFixture    io.Reader
}

// Inspect builds a read-only GPU capability report. GPU participation is always
// disabled by default (Report.Enabled == false) and no device nodes are opened.
func Inspect(ctx context.Context, opt ProbeOptions) (Report, error) {
	report := Report{
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Enabled: false,
		Devices: []Device{},
	}
	var devices []Device
	if opt.NVIDIAFixture != nil {
		parsed, err := ParseNVIDIA(opt.NVIDIAFixture)
		if err != nil {
			return report, fmt.Errorf("parse NVIDIA fixture: %w", err)
		}
		devices = append(devices, parsed...)
	} else if opt.Live && (runtime.GOOS == "linux" || runtime.GOOS == "windows") {
		if parsed, err := probeNVIDIA(ctx); err == nil {
			devices = append(devices, parsed...)
		}
	}
	if opt.AMDFixture != nil {
		parsed, err := ParseAMD(opt.AMDFixture)
		if err != nil {
			return report, fmt.Errorf("parse AMD fixture: %w", err)
		}
		devices = append(devices, parsed...)
	} else if opt.Live && runtime.GOOS == "linux" {
		if parsed, err := probeAMD(ctx); err == nil {
			devices = append(devices, parsed...)
		}
	}
	if len(devices) > maxDevices {
		devices = devices[:maxDevices]
	}
	for i := range devices {
		devices[i].ID = fmt.Sprintf("gpu-%d", i)
	}
	report.Devices = devices
	return report, nil
}

// Match reports whether an individual device satisfies a reviewed workload's
// compatibility requirements when GPU sharing is explicitly enabled.
func Match(enabled bool, d Device, req Requirement) (bool, string) {
	if !enabled {
		return false, "GPU participation is disabled"
	}
	if !d.Available {
		return false, "device is not available"
	}
	if !d.Schedulable {
		if d.UnschedulableWhy != "" {
			return false, d.UnschedulableWhy
		}
		return false, "device is unschedulable"
	}
	if req.Runtime == "" || d.Runtime != req.Runtime {
		return false, "incompatible GPU runtime"
	}
	if req.MinVRAMMiB <= 0 || d.UsableVRAMMiB < req.MinVRAMMiB {
		return false, "insufficient usable VRAM"
	}
	if len(req.Architectures) > 0 && !slices.Contains(req.Architectures, d.Architecture) {
		return false, "unsupported GPU architecture for workload"
	}
	return true, ""
}

// ParseNVIDIA parses the CSV output of:
//
//	nvidia-smi --query-gpu=name,compute_cap,driver_version,memory.total,memory.free --format=csv,noheader,nounits
//
// Rows with unsupported architectures, missing compatibility metadata, or
// insufficient VRAM are returned as unschedulable rather than silently accepted.
func ParseNVIDIA(r io.Reader) ([]Device, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxInventoryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInventoryBytes {
		return nil, errors.New("NVIDIA inventory exceeds size limit")
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	var devices []Device
	for _, rec := range records {
		if len(rec) == 0 || (len(rec) == 1 && strings.TrimSpace(rec[0]) == "") {
			continue
		}
		if len(devices) >= maxDevices {
			break
		}
		d := Device{
			Vendor:  VendorNVIDIA,
			Runtime: RuntimeUnsupported,
		}
		if len(rec) < 5 {
			d.Vendor = VendorUnknown
			d.Family = "unknown"
			d.Architecture = "unknown"
			d.UnschedulableWhy = "incomplete NVIDIA inventory record"
			devices = append(devices, d)
			continue
		}
		d.Family = sanitizeFamily(rec[0])
		arch, cudaOK := parseCUDAComputeCap(rec[1])
		d.Architecture = arch
		driver := strings.TrimSpace(rec[2])
		if versionPattern.MatchString(driver) {
			d.DriverVersion = driver
		}
		totalMiB, totalOK := parsePositiveMiB(rec[3])
		freeMiB, freeOK := parsePositiveMiB(rec[4])
		usable := freeMiB
		if totalOK && (!freeOK || usable > totalMiB) {
			usable = totalMiB
		}
		if freeOK {
			d.UsableVRAMMiB = usable
		}
		d.Available = d.Family != "unknown" && d.DriverVersion != "" && totalOK && freeOK

		switch {
		case d.Family == "unknown":
			d.Vendor = VendorUnknown
			d.UnschedulableWhy = "unknown GPU model family"
		case !cudaOK:
			d.UnschedulableWhy = "unsupported or unknown CUDA compute capability"
		case d.DriverVersion == "":
			d.UnschedulableWhy = "missing or invalid host driver version"
		case !totalOK || !freeOK || d.UsableVRAMMiB < MinSchedulableVRAMMiB:
			d.UnschedulableWhy = "insufficient or unreadable usable VRAM"
		default:
			d.Runtime = RuntimeCUDA
			d.Schedulable = true
		}
		devices = append(devices, d)
	}
	return devices, nil
}

type amdSMIEntry struct {
	ASIC struct {
		MarketName            string `json:"market_name"`
		TargetGraphicsVersion string `json:"target_graphics_version"`
	} `json:"asic"`
	Driver struct {
		Version string `json:"version"`
	} `json:"driver"`
	VRAM struct {
		Size amdValueUnit `json:"size"`
	} `json:"vram"`
}

type amdValueUnit struct {
	Value json.RawMessage `json:"value"`
	Unit  string          `json:"unit"`
}

// ParseAMD parses the JSON output of `amd-smi static --json` (either a top-level
// array or an object with a `gpu_data` array). Serial numbers, GUIDs, and PCI bus
// identifiers are ignored and never retained.
func ParseAMD(r io.Reader) ([]Device, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxInventoryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInventoryBytes {
		return nil, errors.New("AMD inventory exceeds size limit")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var entries []amdSMIEntry
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, err
		}
	} else {
		var wrapper struct {
			GPUData []amdSMIEntry `json:"gpu_data"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, err
		}
		entries = wrapper.GPUData
	}
	var devices []Device
	for _, entry := range entries {
		if len(devices) >= maxDevices {
			break
		}
		d := Device{
			Vendor:  VendorAMD,
			Family:  sanitizeFamily(entry.ASIC.MarketName),
			Runtime: RuntimeUnsupported,
		}
		target := strings.ToLower(strings.TrimSpace(entry.ASIC.TargetGraphicsVersion))
		if gfxPattern.MatchString(target) {
			d.Architecture = target
		} else {
			d.Architecture = "unknown"
		}
		driver := strings.TrimSpace(entry.Driver.Version)
		if versionPattern.MatchString(driver) {
			d.DriverVersion = driver
		}
		vramMiB, vramOK := parseAMDVRAMMiB(entry.VRAM.Size)
		if vramOK {
			d.UsableVRAMMiB = vramMiB
		}
		d.Available = d.Family != "unknown" && d.DriverVersion != "" && vramOK

		switch {
		case d.Family == "unknown":
			d.Vendor = VendorUnknown
			d.UnschedulableWhy = "unknown GPU model family"
		case !supportedROCmTargets[d.Architecture]:
			d.UnschedulableWhy = "unsupported or unknown ROCm target architecture"
		case d.DriverVersion == "":
			d.UnschedulableWhy = "missing or invalid host driver version"
		case !vramOK || d.UsableVRAMMiB < MinSchedulableVRAMMiB:
			d.UnschedulableWhy = "insufficient or unreadable usable VRAM"
		default:
			d.Runtime = RuntimeROCm
			d.Schedulable = true
		}
		devices = append(devices, d)
	}
	return devices, nil
}

func probeNVIDIA(ctx context.Context) ([]Device, error) {
	path, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return nil, err
	}
	call, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(call, path,
		"--query-gpu=name,compute_cap,driver_version,memory.total,memory.free",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil, err
	}
	return ParseNVIDIA(bytes.NewReader(out))
}

func probeAMD(ctx context.Context) ([]Device, error) {
	path, err := exec.LookPath("amd-smi")
	if err != nil {
		return nil, err
	}
	call, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(call, path, "static", "--json").Output()
	if err != nil {
		return nil, err
	}
	return ParseAMD(bytes.NewReader(out))
}

func sanitizeFamily(raw string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if s == "" || strings.EqualFold(s, "n/a") || strings.EqualFold(s, "unknown") {
		return "unknown"
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

func parseCUDAComputeCap(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	majorStr, minorStr, ok := strings.Cut(s, ".")
	if !ok {
		return "unknown", false
	}
	major, err1 := strconv.Atoi(majorStr)
	minor, err2 := strconv.Atoi(minorStr)
	if err1 != nil || err2 != nil || major < 0 || minor < 0 || minor > 9 {
		return "unknown", false
	}
	arch := fmt.Sprintf("cuda-%d.%d", major, minor)
	// Require Volta (7.0) or newer for modern CUDA runtime compatibility.
	return arch, major >= 7
}

func parsePositiveMiB(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > MaxVRAMMiB {
		return 0, false
	}
	return v, true
}

func parseAMDVRAMMiB(v amdValueUnit) (int, bool) {
	raw := strings.TrimSpace(string(v.Value))
	if raw == "" || raw == "null" {
		return 0, false
	}
	var num float64
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return 0, false
		}
		num = parsed
	} else {
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, false
		}
		num = parsed
	}
	if num < 0 {
		return 0, false
	}
	var mib float64
	switch strings.ToLower(strings.TrimSpace(v.Unit)) {
	case "mib", "mb", "":
		mib = num
	case "gib", "gb":
		mib = num * 1024
	case "kib", "kb":
		mib = num / 1024
	case "b", "bytes":
		mib = num / (1024 * 1024)
	default:
		return 0, false
	}
	if mib > MaxVRAMMiB {
		return 0, false
	}
	return int(mib), true
}
