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
// Version 2 replaced the single `variant` field with an ordered `variants`
// list; a version 1 file that only holds `variant` still loads, and its value
// is normalized into Variants.
const StateVersion = 2

// State is the persisted workstation selection. It is written by `botfiles
// install` in link mode and read by a bare `botfiles install` and by
// `botfiles status`. Copy mode never touches it.
type State struct {
	Version   int      `json:"version"`
	Source    string   `json:"source"`
	Harnesses []string `json:"harnesses"`
	// Variants are the selected variants, applied in this order.
	Variants   []string `json:"variants,omitempty"`
	SkillSets  []string `json:"skill_sets,omitempty"`
	Mode       string   `json:"mode"`
	TargetHome string   `json:"target_home,omitempty"`

	// legacyVariant is the version 1 single-variant field. It is read for
	// compatibility and never written.
	legacyVariant string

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
	var wire stateWire
	if err := dec.Decode(&wire); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	st := State{
		Version:       wire.Version,
		Source:        wire.Source,
		Harnesses:     wire.Harnesses,
		Variants:      wire.Variants,
		SkillSets:     wire.SkillSets,
		Mode:          wire.Mode,
		TargetHome:    wire.TargetHome,
		legacyVariant: wire.Variant,
		path:          path,
	}
	if err := st.normalize(path); err != nil {
		return nil, err
	}
	return &st, nil
}

// stateWire is the JSON shape of State. The version 1 `variant` field is read
// here so a v1 file upgrades cleanly and a v2 file rejects the stale key.
type stateWire struct {
	Version    int      `json:"version"`
	Source     string   `json:"source"`
	Harnesses  []string `json:"harnesses"`
	Variants   []string `json:"variants,omitempty"`
	Variant    string   `json:"variant,omitempty"`
	SkillSets  []string `json:"skill_sets,omitempty"`
	Mode       string   `json:"mode"`
	TargetHome string   `json:"target_home,omitempty"`
}

// normalize upgrades a decoded file to the current schema. A version 1 file may
// still carry the single `variant` field; version 2 must not.
func (s *State) normalize(path string) error {
	if s.Version > StateVersion {
		return fmt.Errorf("state %s: unsupported version %d (want %d)", path, s.Version, StateVersion)
	}
	if s.legacyVariant != "" {
		if s.Version >= 2 {
			return fmt.Errorf("state %s: version %d must use variants, not variant", path, s.Version)
		}
		s.Variants = []string{s.legacyVariant}
		s.legacyVariant = ""
	}
	s.Version = StateVersion
	if err := s.validate(); err != nil {
		return fmt.Errorf("state %s: %w", path, err)
	}
	return nil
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
	if st.legacyVariant != "" {
		if len(st.Variants) == 0 {
			st.Variants = []string{st.legacyVariant}
		}
		st.legacyVariant = ""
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
	for _, v := range s.Variants {
		if strings.TrimSpace(v) == "" {
			return errors.New("variants contains an empty name")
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
	fmt.Fprintf(&b, "variants:   %s\n", orDash(strings.Join(s.Variants, ", ")))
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
