package gpu

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseNVIDIACompatibilityAndUnschedulableCases(t *testing.T) {
	fixture := strings.Join([]string{
		"NVIDIA GeForce RTX 4090, 8.9, 550.90.07, 24564, 23800",
		"NVIDIA GeForce GTX 1080, 6.1, 550.90.07, 8192, 7900",
		"NVIDIA GeForce RTX 3050, 8.6, 550.90.07, 4096, 512",
		"Unknown, N/A, N/A, N/A, N/A",
		"broken-row",
	}, "\n")

	devices, err := ParseNVIDIA(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("ParseNVIDIA: %v", err)
	}
	if len(devices) != 5 {
		t.Fatalf("got %d devices, want 5", len(devices))
	}

	if !devices[0].Schedulable || devices[0].Runtime != RuntimeCUDA || devices[0].Architecture != "cuda-8.9" ||
		devices[0].UsableVRAMMiB != 23800 || devices[0].DriverVersion != "550.90.07" || !devices[0].Available {
		t.Fatalf("unexpected compatible NVIDIA device: %+v", devices[0])
	}
	if devices[1].Schedulable || devices[1].Runtime != RuntimeUnsupported || devices[1].Architecture != "cuda-6.1" {
		t.Fatalf("pre-Volta NVIDIA device must stay unschedulable: %+v", devices[1])
	}
	if devices[2].Schedulable || devices[2].UnschedulableWhy == "" {
		t.Fatalf("low-VRAM NVIDIA device must stay unschedulable: %+v", devices[2])
	}
	if devices[3].Schedulable || devices[3].Vendor != VendorUnknown {
		t.Fatalf("unknown NVIDIA device must stay unschedulable: %+v", devices[3])
	}
	if devices[4].Schedulable || devices[4].Vendor != VendorUnknown {
		t.Fatalf("malformed record must stay unschedulable: %+v", devices[4])
	}
}

func TestParseAMDCompatibilityAndRedactsIdentifiers(t *testing.T) {
	fixture := `{
		"gpu_data": [
			{
				"gpu": 0,
				"asic": {
					"market_name": "AMD Radeon RX 7900 XTX",
					"target_graphics_version": "gfx1100",
					"serial": "SECRET-SERIAL-999999",
					"guid": "SECRET-GUID-123456"
				},
				"bus": {
					"bdf": "0000:03:00.0"
				},
				"driver": {
					"version": "6.8.5"
				},
				"vram": {
					"size": {
						"value": 24,
						"unit": "GB"
					}
				}
			},
			{
				"gpu": 1,
				"asic": {
					"market_name": "AMD Radeon RX 580",
					"target_graphics_version": "gfx803",
					"serial": "SECRET-SERIAL-OLD"
				},
				"driver": {
					"version": "6.8.5"
				},
				"vram": {
					"size": {
						"value": 8192,
						"unit": "MB"
					}
				}
			},
			{
				"gpu": 2,
				"asic": {
					"market_name": "Unknown",
					"target_graphics_version": "not-a-target"
				},
				"driver": {
					"version": ""
				},
				"vram": {
					"size": {
						"value": 0,
						"unit": "MB"
					}
				}
			}
		]
	}`

	devices, err := ParseAMD(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("ParseAMD: %v", err)
	}
	if len(devices) != 3 {
		t.Fatalf("got %d devices, want 3", len(devices))
	}
	if !devices[0].Schedulable || devices[0].Runtime != RuntimeROCm || devices[0].Architecture != "gfx1100" ||
		devices[0].UsableVRAMMiB != 24576 || devices[0].DriverVersion != "6.8.5" {
		t.Fatalf("unexpected compatible AMD device: %+v", devices[0])
	}
	if devices[1].Schedulable || devices[1].Runtime != RuntimeUnsupported || devices[1].Architecture != "gfx803" {
		t.Fatalf("unsupported ROCm target must stay unschedulable: %+v", devices[1])
	}
	if devices[2].Schedulable || devices[2].Vendor != VendorUnknown || devices[2].Architecture != "unknown" {
		t.Fatalf("unknown AMD device must stay unschedulable: %+v", devices[2])
	}

	encoded, err := json.Marshal(devices)
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, secret := range []string{"SECRET-SERIAL", "SECRET-GUID", "0000:03:00.0"} {
		if strings.Contains(body, secret) {
			t.Fatalf("serialized GPU report leaked %q: %s", secret, body)
		}
	}
}

func TestInspectDefaultsDisabledAndAssignsOpaqueIDs(t *testing.T) {
	nvidia := "NVIDIA L4, 8.9, 550.54.15, 23034, 22500\n"
	amd := `[{"asic":{"market_name":"AMD Instinct MI210","target_graphics_version":"gfx90a"},"driver":{"version":"6.7.0"},"vram":{"size":{"value":65536,"unit":"MiB"}}}]`

	report, err := Inspect(t.Context(), ProbeOptions{
		NVIDIAFixture: strings.NewReader(nvidia),
		AMDFixture:    strings.NewReader(amd),
	})
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if report.Enabled {
		t.Fatal("GPU participation must be disabled by default")
	}
	if len(report.Devices) != 2 {
		t.Fatalf("got %d devices, want 2", len(report.Devices))
	}
	if report.Devices[0].ID != "gpu-0" || report.Devices[1].ID != "gpu-1" {
		t.Fatalf("unexpected opaque IDs: %+v", report.Devices)
	}

	req := Requirement{Runtime: RuntimeCUDA, MinVRAMMiB: 16384, Architectures: []string{"cuda-8.9"}}
	if ok, why := Match(report.Enabled, report.Devices[0], req); ok || why != "GPU participation is disabled" {
		t.Fatalf("disabled report matched: ok=%v why=%q", ok, why)
	}
	if ok, why := Match(true, report.Devices[0], req); !ok || why != "" {
		t.Fatalf("expected compatible device to match when enabled: ok=%v why=%q", ok, why)
	}
	if ok, _ := Match(true, report.Devices[1], req); ok {
		t.Fatal("ROCm device must not match CUDA requirement")
	}
	if ok, _ := Match(true, report.Devices[0], Requirement{Runtime: RuntimeCUDA, MinVRAMMiB: 32768}); ok {
		t.Fatal("device with 22500 MiB must not match 32768 MiB requirement")
	}
}
