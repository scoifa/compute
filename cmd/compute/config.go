package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const defaultCoordinatorURL = "https://localhost:8443"

// cliConfig stores non-secret local paths and defaults for the unified compute
// CLI so users do not need shell or PowerShell wrapper scripts.
type cliConfig struct {
	URL   string `json:"url,omitempty"`
	CA    string `json:"ca,omitempty"`
	Token string `json:"token,omitempty"`
	State string `json:"state,omitempty"`
}

func configFilePath() (string, error) {
	if override := os.Getenv("SCOIFA_COMPUTE_CONFIG"); override != "" {
		return filepath.Abs(override)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "scoifa-compute", "config.json"), nil
}

func defaultWorkerStateDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ".compute-worker"
	}
	return filepath.Join(base, "scoifa-compute", "worker-state")
}

func loadCLIConfig() (cliConfig, error) {
	var cfg cliConfig
	p, err := configFilePath()
	if err != nil {
		return cfg, nil
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cliConfig{}, fmt.Errorf("read config %s: %w", p, err)
	}
	return cfg, nil
}

func saveCLIConfig(cfg cliConfig) (string, cliConfig, error) {
	p, err := configFilePath()
	if err != nil {
		return "", cfg, err
	}
	if cfg.CA != "" {
		cfg.CA, err = filepath.Abs(cfg.CA)
		if err != nil {
			return "", cfg, err
		}
	}
	if cfg.Token != "" {
		cfg.Token, err = filepath.Abs(cfg.Token)
		if err != nil {
			return "", cfg, err
		}
	}
	if cfg.State != "" {
		cfg.State, err = filepath.Abs(cfg.State)
		if err != nil {
			return "", cfg, err
		}
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", cfg, err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", cfg, err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return "", cfg, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", cfg, err
	}
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return "", cfg, err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return "", cfg, err
	}
	return p, cfg, nil
}

func resolveCLIConfig(flagURL, flagCA, flagToken, flagState string, set map[string]bool) (cliConfig, error) {
	saved, err := loadCLIConfig()
	if err != nil {
		return cliConfig{}, err
	}
	pick := func(flagName, flagVal, envName, savedVal, fallback string) string {
		if set[flagName] {
			return flagVal
		}
		if v := os.Getenv(envName); v != "" {
			return v
		}
		if savedVal != "" {
			return savedVal
		}
		return fallback
	}
	return cliConfig{
		URL:   pick("url", flagURL, "SCOIFA_COMPUTE_URL", saved.URL, defaultCoordinatorURL),
		CA:    pick("ca", flagCA, "SCOIFA_COMPUTE_CA", saved.CA, ""),
		Token: pick("token", flagToken, "SCOIFA_COMPUTE_TOKEN", saved.Token, ""),
		State: pick("state", flagState, "SCOIFA_COMPUTE_STATE", saved.State, defaultWorkerStateDir()),
	}, nil
}
