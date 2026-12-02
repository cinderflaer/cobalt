package mod

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// stateStore persists enabled/disabled overrides. Failures to read or write
// the file never surface: in-memory state remains authoritative.
type stateStore struct {
	mu      sync.Mutex
	path    string
	enabled map[string]bool
}

type stateFile struct {
	Enabled map[string]bool `json:"enabled"`
}

func defaultStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "cobalt", "mods_state.json")
}

func newStateStore(path string) *stateStore {
	s := &stateStore{path: path, enabled: map[string]bool{}}
	s.load()
	return s
}

func (s *stateStore) load() {
	if s.path == "" {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var f stateFile
	if json.Unmarshal(data, &f) == nil && f.Enabled != nil {
		s.mu.Lock()
		for k, v := range f.Enabled {
			s.enabled[k] = v
		}
		s.mu.Unlock()
	}
}

func (s *stateStore) get(id string) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.enabled[id]
	return v, ok
}

// set updates memory and best-effort persists. Returns the persistence error (informational).
func (s *stateStore) set(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled[id] = enabled
	return s.saveLocked()
}

func (s *stateStore) saveLocked() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = os.ErrInvalid
		}
	}()
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(stateFile{Enabled: s.enabled}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
