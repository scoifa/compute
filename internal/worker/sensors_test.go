package worker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostPolicyPowerAndThermalGuardrails(t *testing.T) {
	if err := (&HostPolicy{MaxTempC: 30}).Validate(); err == nil {
		t.Fatal("accepted max-temp-c below minimum")
	}
	if err := (&HostPolicy{MaxTempC: 110}).Validate(); err == nil {
		t.Fatal("accepted max-temp-c above maximum")
	}
	if err := (&HostPolicy{RequireAC: true, MaxTempC: 75}).Validate(); err != nil {
		t.Fatalf("rejected valid host policy: %v", err)
	}

	emptyRoot := t.TempDir()
	if (&HostPolicy{RequireAC: true, SysRoot: emptyRoot}).Allows() {
		t.Fatal("RequireAC must fail closed when power_supply sensors are missing")
	}
	if (&HostPolicy{MaxTempC: 75, SysRoot: emptyRoot}).Allows() {
		t.Fatal("MaxTempC must fail closed when thermal_zone sensors are missing")
	}

	sys := t.TempDir()
	acDir := filepath.Join(sys, "class", "power_supply", "AC0")
	tzDir := filepath.Join(sys, "class", "thermal", "thermal_zone0")
	if err := os.MkdirAll(acDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tzDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acDir, "type"), []byte("Mains\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acDir, "online"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tzDir, "temp"), []byte("62000\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	policy := &HostPolicy{RequireAC: true, MaxTempC: 75, SysRoot: sys}
	if !policy.Allows() {
		t.Fatal("expected policy to allow work on AC at 62C")
	}

	// Simulate laptop unplugged -> immediate detach.
	if err := os.WriteFile(filepath.Join(acDir, "online"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if policy.Allows() {
		t.Fatal("expected policy to detach when AC power is unplugged")
	}

	// Restore AC, simulate thermal spike above 75C -> immediate detach.
	if err := os.WriteFile(filepath.Join(acDir, "online"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tzDir, "temp"), []byte("81000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if policy.Allows() {
		t.Fatal("expected policy to detach when temperature exceeds MaxTempC")
	}
}
