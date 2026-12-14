package botfiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadStateV1NormalizesSingleVariant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	// A real version 1 file: schema 1 with the single `variant` key.
	body := `{
  "version": 1,
  "source": "/home/u/.botfiles",
  "harnesses": ["poo", "claude"],
  "variant": "work",
  "skill_sets": ["core"],
  "mode": "link",
  "target_home": "/home/u"
}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st == nil {
		t.Fatal("LoadState returned nil")
	}
	if strings.Join(st.Variants, ",") != "work" {
		t.Errorf("Variants = %v, want the v1 variant normalized in", st.Variants)
	}
	if st.Version != StateVersion {
		t.Errorf("Version = %d, want the upgraded %d", st.Version, StateVersion)
	}
	if st.legacyVariant != "" {
		t.Errorf("legacyVariant = %q, want it cleared", st.legacyVariant)
	}
}

func TestLoadStateV1WithoutVariantStaysEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"source":"/x","harnesses":["poo"],"mode":"link"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if len(st.Variants) != 0 {
		t.Errorf("Variants = %v, want empty", st.Variants)
	}
}

func TestSaveStateWritesVariantsNotVariant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := &State{
		Version:   StateVersion,
		Source:    "/x/.botfiles",
		Harnesses: []string{"poo"},
		Variants:  []string{"work", "team"},
		Mode:      "link",
	}
	if err := SaveStateAt(path, st); err != nil {
		t.Fatalf("SaveStateAt: %v", err)
	}
	data := mustRead(t, path)
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["variant"]; ok {
		t.Errorf("state wrote a stale variant key: %s", data)
	}
	list, ok := raw["variants"].([]any)
	if !ok || len(list) != 2 || list[0] != "work" || list[1] != "team" {
		t.Errorf("variants = %v", raw["variants"])
	}
	if raw["version"] != float64(StateVersion) {
		t.Errorf("version = %v, want %d", raw["version"], StateVersion)
	}
}

func TestLoadStateV2RejectsStaleVariantKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	body := `{"version":2,"source":"/x","variant":"work"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadState(path); err == nil || !strings.Contains(err.Error(), "must use variants") {
		t.Fatalf("LoadState error = %v, want a stale-key rejection", err)
	}
}

func TestLoadStateV2RoundTripsVariants(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := &State{
		Version:   StateVersion,
		Source:    "/x",
		Harnesses: []string{"claude"},
		Variants:  []string{"a", "b"},
		Mode:      "link",
	}
	if err := SaveStateAt(path, st); err != nil {
		t.Fatalf("SaveStateAt: %v", err)
	}
	loaded, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if strings.Join(loaded.Variants, ",") != "a,b" {
		t.Errorf("Variants = %v", loaded.Variants)
	}
}

func TestLoadStateRejectsFutureVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"source":"/x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadState(path); err == nil || !strings.Contains(err.Error(), "unsupported version") {
		t.Fatalf("LoadState error = %v, want a version rejection", err)
	}
}

func TestLoadStateV1NormalizesBeforeValidation(t *testing.T) {
	// An empty variant value in a v1 file must not become an empty Variants
	// entry that fails validation.
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"source":"/x","variant":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if len(st.Variants) != 0 {
		t.Errorf("Variants = %v, want empty", st.Variants)
	}
}

func TestSaveStateIgnoresLegacyVariantField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := &State{
		Version:       StateVersion,
		Source:        "/x",
		legacyVariant: "",
		Variants:      []string{"work"},
		Mode:          "link",
	}
	if err := SaveStateAt(path, st); err != nil {
		t.Fatalf("SaveStateAt: %v", err)
	}
	loaded, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if strings.Join(loaded.Variants, ",") != "work" {
		t.Errorf("Variants = %v", loaded.Variants)
	}
}

func TestV1StateUpgradesOnNextSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(`{
  "version": 1,
  "source": "/x",
  "harnesses": ["poo"],
  "variant": "work",
  "mode": "link"
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	// The CLI writes a fresh State after a link install; simulate that path.
	next := &State{
		Version:   StateVersion,
		Source:    st.Source,
		Harnesses: st.Harnesses,
		Variants:  st.Variants,
		Mode:      st.Mode,
	}
	if err := SaveStateAt(path, next); err != nil {
		t.Fatalf("SaveStateAt: %v", err)
	}
	data := string(mustRead(t, path))
	if strings.Contains(data, `"variant"`) {
		t.Errorf("upgraded state kept the v1 key:\n%s", data)
	}
	if !strings.Contains(data, `"variants"`) {
		t.Errorf("upgraded state lost the selection:\n%s", data)
	}
	if !strings.Contains(data, `"work"`) {
		t.Errorf("upgraded state lost the variant value:\n%s", data)
	}
}

func TestStateSummaryShowsVariants(t *testing.T) {
	st := &State{
		Version:   StateVersion,
		Source:    "/x",
		Harnesses: []string{"poo"},
		Variants:  []string{"work", "team"},
		Mode:      "link",
	}
	if got := st.Summary(); !strings.Contains(got, "variants:   work, team") {
		t.Errorf("Summary = %q", got)
	}
}
