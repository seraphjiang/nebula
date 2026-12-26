package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// TaskState is the checkpoint entry of one (stream, window) task.
type TaskState struct {
	Status  string           `json:"status"` // done or failed
	Records map[Signal]int64 `json:"records,omitempty"`
	Error   string           `json:"error,omitempty"`
	At      time.Time        `json:"at"`
}

// Checkpoint is the resumable state of a run, kept in a JSON file written atomically. It holds no secrets.
type Checkpoint struct {
	Version     int                   `json:"version"`
	Job         string                `json:"job"`
	Fingerprint string                `json:"fingerprint"`
	Created     time.Time             `json:"created"`
	Tasks       map[string]*TaskState `json:"tasks"`

	mu   sync.Mutex
	path string
}

// OpenCheckpoint loads or creates the checkpoint at path. An existing file needs resume (or restart to discard it) and
// the same job fingerprint.
func OpenCheckpoint(path, fingerprint, job string, resume, restart bool) (*Checkpoint, error) {
	cp := &Checkpoint{Version: 1, Job: job, Fingerprint: fingerprint, Created: time.Now().UTC(), Tasks: map[string]*TaskState{}, path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if resume {
			return nil, fmt.Errorf("no checkpoint at %s to resume; use run", path)
		}
	case err != nil:
		return nil, err
	case restart:
	default:
		var old Checkpoint
		if err := json.Unmarshal(b, &old); err != nil {
			return nil, fmt.Errorf("checkpoint %s is unreadable: %w", path, err)
		}
		if !resume {
			return nil, fmt.Errorf("checkpoint %s exists; use `migrate resume` to continue or --restart to start over", path)
		}
		if old.Fingerprint != fingerprint {
			return nil, fmt.Errorf("checkpoint %s belongs to a different job definition (selection, mapping, window or endpoints changed); use --restart", path)
		}
		old.path = path
		if old.Tasks == nil {
			old.Tasks = map[string]*TaskState{}
		}
		return &old, nil
	}
	return cp, cp.Save()
}

// Done reports whether the task finished in an earlier run.
func (c *Checkpoint) Done(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.Tasks[key]
	return t != nil && t.Status == "done"
}

// Mark records a task outcome (the caller saves).
func (c *Checkpoint) Mark(key string, s *TaskState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s.At = time.Now().UTC()
	c.Tasks[key] = s
}

// Save writes the file atomically (temp file in the same directory, then rename), mode 0600.
func (c *Checkpoint) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".checkpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.path)
}
