package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	MinMaxTempC = 40
	MaxMaxTempC = 95
)

// HostPolicy enforces optional local power and thermal guardrails. Per the
// volunteer availability contract, missing or unreadable sensors fail closed
// (returning false) when a guardrail is enabled.
type HostPolicy struct {
	RequireAC bool
	MaxTempC  int
	SysRoot   string
}

func (p *HostPolicy) Validate() error {
	if p == nil {
		return nil
	}
	if p.MaxTempC != 0 && (p.MaxTempC < MinMaxTempC || p.MaxTempC > MaxMaxTempC) {
		return fmt.Errorf("max-temp-c must be 0 (disabled) or between %d and %d", MinMaxTempC, MaxMaxTempC)
	}
	return nil
}

func (p *HostPolicy) Allows() bool {
	if p == nil || (!p.RequireAC && p.MaxTempC == 0) {
		return true
	}
	root := p.SysRoot
	if root == "" {
		root = "/sys"
	}
	if p.RequireAC && !acPowerOnline(root) {
		return false
	}
	if p.MaxTempC > 0 && !temperatureWithinLimit(root, p.MaxTempC) {
		return false
	}
	return true
}

func acPowerOnline(sysRoot string) bool {
	supplies, err := filepath.Glob(filepath.Join(sysRoot, "class", "power_supply", "*"))
	if err != nil || len(supplies) == 0 {
		return false
	}
	for _, supply := range supplies {
		kind, err := os.ReadFile(filepath.Join(supply, "type"))
		if err != nil || strings.TrimSpace(string(kind)) != "Mains" {
			continue
		}
		online, err := os.ReadFile(filepath.Join(supply, "online"))
		if err == nil && strings.TrimSpace(string(online)) == "1" {
			return true
		}
	}
	return false
}

func temperatureWithinLimit(sysRoot string, maxTempC int) bool {
	zones, err := filepath.Glob(filepath.Join(sysRoot, "class", "thermal", "thermal_zone*", "temp"))
	if err != nil || len(zones) == 0 {
		return false
	}
	limitMilli := maxTempC * 1000
	readable := 0
	for _, zone := range zones {
		raw, err := os.ReadFile(zone)
		if err != nil {
			continue
		}
		milli, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || milli <= 0 {
			continue
		}
		readable++
		if milli > limitMilli {
			return false
		}
	}
	return readable > 0
}
