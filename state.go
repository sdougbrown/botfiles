package botfiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// StateVersion is the schema version written to the workstation state file.
const StateVersion = 1

// State is the persisted workstation selection. It is written by `botfiles
// install` in link mode and read by a bare `botfiles install` and by
// `botfiles status`. Copy mode never touches it.
type State struct {
	Version    int      `json:"version"`
	Source     string   `json:"source"`
	Harnesses  []string `json:"harnesses"`
	Variant    string   `json:"variant,omitempty"`
	SkillSets  []string `json:"skill_sets,omitempty"`
	Mode       string   `json:"mode"`
	TargetHome string   `json:"target_home,omitempty"`

	path string
}

// Path is the file the state was read from; empty for a hand-built State.
func (s *State) Path() string { return s.path }

// StatePath returns the default state file: $XDG_STATE_HOME/botfiles/state.json
// when that variable is set, else ~/.local/state/botfiles/state.json.
func StatePath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", fmt.Errorf("XDG_STATE_HOME %q must be an absolute path", dir)
		}
		return filepath.Join(dir, "botfiles", "state.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory for state file: %w", err)
	}
	return filepath.Join(home, ".local", "state", "botfiles", "state.json"), nil
}

// LoadState reads a state file. A missing file yields (nil, nil) so callers can
// tell "no saved selection" from a real failure.
func LoadState(path string) (*State, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = StatePath()
		if err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read state %s: %w", path, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var st State
	if err := dec.Decode(&st); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	if st.Version != StateVersion {
		return nil, fmt.Errorf("state %s: unsupported version %d (want %d)", path, st.Version, StateVersion)
	}
	st.path = path
	if err := st.validate(); err != nil {
		return nil, fmt.Errorf("state %s: %w", path, err)
	}
	return &st, nil
}

// SaveState writes the state file atomically with 0600, to the path it was
// loaded from or the default state path.
func SaveState(st *State) error {
	if st == nil {
		return errors.New("botfiles: nil state")
	}
	return SaveStateAt(st.path, st)
}

// SaveStateAt writes st to path (or the default state path when empty).
func SaveStateAt(path string, st *State) error {
	if st == nil {
		return errors.New("botfiles: nil state")
	}
	if strings.TrimSpace(path) == "" {
		path = st.path
	}
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = StatePath()
		if err != nil {
			return err
		}
	}
	if st.Version == 0 {
		st.Version = StateVersion
	}
	if err := st.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(path, data, 0o600, 0o700); err != nil {
		return fmt.Errorf("write state %s: %w", path, err)
	}
	st.path = path
	return nil
}

func (s *State) validate() error {
	if s.Version != StateVersion {
		return fmt.Errorf("unsupported version %d (want %d)", s.Version, StateVersion)
	}
	if strings.TrimSpace(s.Source) == "" {
		return errors.New("source is empty")
	}
	for _, h := range s.Harnesses {
		if strings.TrimSpace(h) == "" {
			return errors.New("harnesses contains an empty name")
		}
	}
	for _, ss := range s.SkillSets {
		if strings.TrimSpace(ss) == "" {
			return errors.New("skill_sets contains an empty name")
		}
	}
	if s.Mode != "" {
		if _, err := ParseMode(s.Mode); err != nil {
			return err
		}
	}
	return nil
}

// Summary renders the saved selection for `botfiles status`.
func (s *State) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "source:     %s\n", s.Source)
	fmt.Fprintf(&b, "mode:       %s\n", orDash(s.Mode))
	fmt.Fprintf(&b, "harnesses:  %s\n", orDash(strings.Join(s.Harnesses, ", ")))
	fmt.Fprintf(&b, "variant:    %s\n", orDash(s.Variant))
	fmt.Fprintf(&b, "skill sets: %s\n", orDash(strings.Join(s.SkillSets, ", ")))
	fmt.Fprintf(&b, "target:     %s\n", orDash(s.TargetHome))
	if s.path != "" {
		fmt.Fprintf(&b, "state file: %s\n", s.path)
	}
	return b.String()
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
