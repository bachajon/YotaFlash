package vecu

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Store keeps the user's profiles and the active profile's name as JSON in
// the state directory (virtual-ecu/profiles.json).
type Store struct {
	path string
	mu   sync.Mutex
}

type storeFile struct {
	Active   string    `json:"active,omitempty"`
	Profiles []Profile `json:"profiles"`
}

// OpenStore uses the profiles file under stateDir; it is created on first save.
func OpenStore(stateDir string) *Store {
	return &Store{path: filepath.Join(stateDir, "virtual-ecu", "profiles.json")}
}

// Path is the profiles file.
func (s *Store) Path() string { return s.path }

func (s *Store) read() (storeFile, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return storeFile{}, nil
	}
	if err != nil {
		return storeFile{}, err
	}
	var f storeFile
	if err := json.Unmarshal(data, &f); err != nil {
		return storeFile{}, fmt.Errorf("%s: %w", s.path, err)
	}
	return f, nil
}

func (s *Store) write(f storeFile) error {
	if f.Profiles == nil {
		f.Profiles = []Profile{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".profiles-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// Profiles lists the user's profiles. An unreadable file reports its error.
func (s *Store) Profiles() ([]Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	return f.Profiles, err
}

// Find returns a profile by name, built-in or saved, and whether it is built in.
func (s *Store) Find(name string) (Profile, bool, error) {
	if p, ok := Builtin(name); ok {
		return p, true, nil
	}
	saved, err := s.Profiles()
	if err != nil {
		return Profile{}, false, err
	}
	for _, p := range saved {
		if strings.EqualFold(p.Name, name) {
			return p, false, nil
		}
	}
	return Profile{}, false, fmt.Errorf("no profile named %q", name)
}

// Save adds a profile or replaces the saved one of the same name. Built-in
// names are taken.
func (s *Store) Save(p Profile) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if _, ok := Builtin(p.Name); ok {
		return fmt.Errorf("%q is a built-in profile; save your changes under another name", p.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Profiles, func(q Profile) bool { return strings.EqualFold(q.Name, p.Name) })
	if i >= 0 {
		if f.Active != "" && strings.EqualFold(f.Active, f.Profiles[i].Name) {
			f.Active = p.Name
		}
		f.Profiles[i] = p
	} else {
		if len(f.Profiles) >= 100 {
			return fmt.Errorf("at most 100 saved profiles")
		}
		f.Profiles = append(f.Profiles, p)
	}
	return s.write(f)
}

// Delete removes a saved profile; the active one falls back to the default.
func (s *Store) Delete(name string) error {
	if _, ok := Builtin(name); ok {
		return fmt.Errorf("%q is a built-in profile and cannot be deleted", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Profiles, func(q Profile) bool { return strings.EqualFold(q.Name, name) })
	if i < 0 {
		return fmt.Errorf("no saved profile named %q", name)
	}
	f.Profiles = slices.Delete(f.Profiles, i, i+1)
	if strings.EqualFold(f.Active, name) {
		f.Active = ""
	}
	return s.write(f)
}

// Active is the name of the profile sim:// presents.
func (s *Store) Active() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil || f.Active == "" {
		return DefaultName
	}
	return f.Active
}

// SetActive records the profile sim:// presents.
func (s *Store) SetActive(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	if strings.EqualFold(name, DefaultName) {
		name = ""
	}
	f.Active = name
	return s.write(f)
}
