package worker

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	stopMarker = "stop"
	statusFile = "status.json"
)

// Status is the user-scoped local status snapshot written by a worker into its
// private state directory so local tools and the desktop control panel can show
// availability, selected limits, and the current approved task offline.
type Status struct {
	Available   bool   `json:"available"`
	Paused      bool   `json:"paused"`
	Stopped     bool   `json:"stopped"`
	Policy      string `json:"policy"`
	Slots       int    `json:"slots"`
	MemoryMiB   int    `json:"memory_mib"`
	ActiveTasks int    `json:"active_tasks"`
	CurrentTask string `json:"current_task,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

func Stopped(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, stopMarker))
	return !errors.Is(err, os.ErrNotExist)
}

func RequestStop(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, stopMarker), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func ClearStop(dir string) error {
	err := os.Remove(filepath.Join(dir, stopMarker))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func WriteStatus(dir string, s Status) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if s.UpdatedAt == "" {
		s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".status-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, statusFile))
}

// ReadStatus reads status.json if present and overlays the live local pause and
// stop markers so offline controls always reflect the current filesystem state.
func ReadStatus(dir string) (Status, error) {
	var s Status
	data, err := os.ReadFile(filepath.Join(dir, statusFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &s); err != nil {
			return s, err
		}
	}
	s.Paused = Paused(dir)
	s.Stopped = Stopped(dir)
	if s.Paused || s.Stopped {
		s.Available = false
	}
	if s.Policy == "" {
		s.Policy = "manual"
	}
	return s, nil
}
