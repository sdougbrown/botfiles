package botfiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeJSONDeepMergesObjects(t *testing.T) {
	out, err := MergeJSON([][]byte{
		[]byte(`{"a":{"x":1,"y":2},"b":"keep"}`),
		[]byte(`{"a":{"y":3,"z":4},"b":"replace"}`),
		[]byte(`{"c":true}`),
	}, nil)
	if err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	a, _ := got["a"].(map[string]any)
	if a["x"] != float64(1) || a["y"] != float64(3) || a["z"] != float64(4) {
		t.Errorf("a = %v", a)
	}
	if got["b"] != "replace" {
		t.Errorf("b = %v, want later layer to win", got["b"])
	}
	if got["c"] != true {
		t.Errorf("c = %v", got["c"])
	}
	if !strings.HasSuffix(string(out), "}\n") {
		t.Errorf("output should end with a newline: %q", out)
	}
}

func TestMergeJSONReplacesArraysWithoutUnion(t *testing.T) {
	out, err := MergeJSON([][]byte{
		[]byte(`{"list":["a","b"]}`),
		[]byte(`{"list":["c"]}`),
	}, nil)
	if err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	if strings.Contains(string(out), `"a"`) {
		t.Errorf("arrays should be replaced: %s", out)
	}
}

func TestMergeJSONUnionsDottedArrayPaths(t *testing.T) {
	out, err := MergeJSON([][]byte{
		[]byte(`{"permissions":{"additionalDirectories":["/a","/b"]}}`),
		[]byte(`{"permissions":{"additionalDirectories":["/b","/c"]}}`),
	}, []string{"permissions.additionalDirectories"})
	if err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	var got struct {
		Permissions struct {
			AdditionalDirectories []string `json:"additionalDirectories"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	want := "/a,/b,/c"
	if strings.Join(got.Permissions.AdditionalDirectories, ",") != want {
		t.Errorf("union = %v, want %s", got.Permissions.AdditionalDirectories, want)
	}
}

func TestMergeJSONRejectsNonObjects(t *testing.T) {
	for _, raw := range []string{`[]`, `"text"`, `5`, `{"a":1} {"b":2}`, `{`, `null`} {
		t.Run(raw, func(t *testing.T) {
			out, err := MergeJSON([][]byte{[]byte(raw)}, nil)
			if raw == "null" {
				if err != nil {
					t.Fatalf("MergeJSON(null): %v", err)
				}
				if strings.TrimSpace(string(out)) != "{}" {
					t.Errorf("null layer produced %s", out)
				}
				return
			}
			if err == nil {
				t.Fatalf("MergeJSON(%s) accepted a non-object layer", raw)
			}
		})
	}
}

func TestMergeJSONTreatsEmptyLayerAsObject(t *testing.T) {
	out, err := MergeJSON([][]byte{nil, []byte("  \n"), []byte(`{"a":1}`)}, nil)
	if err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	if !strings.Contains(string(out), `"a": 1`) {
		t.Errorf("out = %s", out)
	}
}

func TestMergeJSONRejectsBadUnionPath(t *testing.T) {
	if _, err := MergeJSON(nil, []string{"a..b"}); err == nil {
		t.Fatal("MergeJSON accepted an empty union segment")
	}
}

func TestRenderComposeLinkModeUsesExistingAndOverlay(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.json")
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(base, []byte(`{"theme":"dark","model":"sonnet"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte(`{"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Compose{
		Dest:             ".claude/settings.json",
		PreserveExisting: true,
		Sources:          []string{base},
		LocalOverlay:     overlay,
	}
	out, err := renderCompose(c, []byte(`{"hostOnly":true}`), ModeLink, "/home/u")
	if err != nil {
		t.Fatalf("renderCompose: %v", err)
	}
	got := string(out)
	for _, want := range []string{`"hostOnly": true`, `"theme": "dark"`, `"model": "opus"`} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %s:\n%s", want, got)
		}
	}
}

func TestRenderComposeCopyModeIgnoresHostState(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.json")
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(base, []byte(`{"model":"sonnet"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte(`{"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Compose{
		Dest:             ".claude/settings.json",
		PreserveExisting: true,
		Sources:          []string{base},
		LocalOverlay:     overlay,
	}
	out, err := renderCompose(c, []byte(`{"hostOnly":true}`), ModeCopy, "/home/u")
	if err != nil {
		t.Fatalf("renderCompose: %v", err)
	}
	got := string(out)
	if strings.Contains(got, "hostOnly") || strings.Contains(got, "opus") {
		t.Errorf("copy mode leaked host state:\n%s", got)
	}
	if !strings.Contains(got, "sonnet") {
		t.Errorf("copy mode dropped the manifest source:\n%s", got)
	}
}

func TestRenderComposeExpandsHomeInKeysAndValues(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(src, []byte(`{"permission":{"external_directory":{"{HOME}/.botfiles*":"allow"}},"prompt":"file:{HOME}/.pi/prompt.md"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Compose{
		Dest:       ".config/opencode/opencode.json",
		Sources:    []string{src},
		ExpandHome: true,
	}
	out, err := renderCompose(c, nil, ModeCopy, "/home/agent")
	if err != nil {
		t.Fatalf("renderCompose: %v", err)
	}
	got := string(out)
	if strings.Contains(got, "{HOME}") {
		t.Fatalf("unexpanded {HOME} remained:\n%s", got)
	}
	for _, want := range []string{`"/home/agent/.botfiles*": "allow"`, `"file:/home/agent/.pi/prompt.md"`} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %s:\n%s", want, got)
		}
	}
}
