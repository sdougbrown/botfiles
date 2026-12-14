package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatePathHonoursXDG(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg-state")
	got, err := StatePath()
	if err != nil {
		t.Fatalf("StatePath: %v", err)
	}
	if got != filepath.Join("/tmp/xdg-state", "botfiles", "state.json") {
		t.Errorf("StatePath = %q", got)
	}

	t.Setenv("XDG_STATE_HOME", "relative/dir")
	if _, err := StatePath(); err == nil {
		t.Error("StatePath accepted a relative XDG_STATE_HOME")
	}

	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "/tmp/home-dir")
	got, err = StatePath()
	if err != nil {
		t.Fatalf("StatePath: %v", err)
	}
	if got != filepath.Join("/tmp/home-dir", ".local", "state", "botfiles", "state.json") {
		t.Errorf("StatePath = %q", got)
	}
}

func TestSaveAndLoadStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	st := &State{
		Version:    StateVersion,
		Source:     "/home/u/.botfiles",
		Harnesses:  []string{"poo", "claude"},
		Variants:   []string{"work"},
		SkillSets:  []string{"core"},
		Mode:       "link",
		TargetHome: "/home/u",
	}
	if err := SaveStateAt(path, st); err != nil {
		t.Fatalf("SaveStateAt: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("state perm = %v, want 0600", info.Mode().Perm())
	}
	loaded, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if loaded == nil {
		t.Fatal("LoadState returned nil for an existing file")
	}
	if strings.Join(loaded.Harnesses, ",") != "poo,claude" || strings.Join(loaded.Variants, ",") != "work" || loaded.Source != st.Source {
		t.Errorf("round trip = %+v", loaded)
	}
	if loaded.Path() != path {
		t.Errorf("Path() = %q", loaded.Path())
	}
}

func TestLoadStateMissingFileIsNotAnError(t *testing.T) {
	st, err := LoadState(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st != nil {
		t.Errorf("LoadState = %+v, want nil", st)
	}
}

func TestSaveStateRoundTripsThroughDefaultPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	st := &State{Version: StateVersion, Source: "/x", Mode: "link"}
	if err := SaveState(st); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	if _, err := os.Stat(st.Path()); err != nil {
		t.Fatalf("state file not written at %s: %v", st.Path(), err)
	}
	again, err := LoadState("")
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if again == nil || again.Source != "/x" {
		t.Fatalf("LoadState = %+v", again)
	}
}

func TestLoadStateRejectsUnknownFieldsAndBadVersions(t *testing.T) {
	cases := map[string]string{
		"unknown field": `{"version":1,"source":"/x","mode":"link","extra":1}`,
		"bad version":   `{"version":9,"source":"/x"}`,
		"no source":     `{"version":1}`,
		"bad mode":      `{"version":1,"source":"/x","mode":"move"}`,
		"bad shape":     `[]`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadState(path); err == nil {
				t.Fatalf("LoadState accepted %s", name)
			}
		})
	}
}

func TestSaveStateRejectsInvalidState(t *testing.T) {
	if err := SaveStateAt(filepath.Join(t.TempDir(), "s.json"), &State{Version: StateVersion}); err == nil {
		t.Error("SaveStateAt accepted an empty source")
	}
	if err := SaveState(nil); err == nil {
		t.Error("SaveState accepted nil")
	}
}

func TestStateSummary(t *testing.T) {
	st := &State{
		Version:    StateVersion,
		Source:     "/x/.botfiles",
		Harnesses:  []string{"poo"},
		Variants:   []string{"work"},
		Mode:       "link",
		TargetHome: "/x",
	}
	out := st.Summary()
	for _, want := range []string{"source:     /x/.botfiles", "mode:       link", "harnesses:  poo", "variants:   work", "skill sets: -"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary missing %q:\n%s", want, out)
		}
	}
}
