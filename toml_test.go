package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// decodeTOML is a test helper that parses merged output back into a map.
func decodeTOML(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode TOML %q: %v", data, err)
	}
	return doc
}

func TestMergeTOMLDeepMergesNestedTables(t *testing.T) {
	out, err := MergeTOML([][]byte{
		[]byte("title = \"base\"\n[server]\nport = 8080\nhost = \"a\"\n"),
		[]byte("n = 3\n[server]\nhost = \"b\"\n[server.tls]\nenabled = true\n"),
	}, nil)
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	doc := decodeTOML(t, out)
	if doc["title"] != "base" || doc["n"] != int64(3) {
		t.Errorf("top level = %v", doc)
	}
	server, ok := doc["server"].(map[string]any)
	if !ok {
		t.Fatalf("server = %T", doc["server"])
	}
	if server["host"] != "b" {
		t.Errorf("server.host = %v, want the later layer", server["host"])
	}
	if server["port"] != int64(8080) {
		t.Errorf("server.port = %v, want the earlier layer kept", server["port"])
	}
	tls, ok := server["tls"].(map[string]any)
	if !ok || tls["enabled"] != true {
		t.Errorf("server.tls = %v", server["tls"])
	}
}

func TestMergeTOMLReplacesArraysWithoutUnion(t *testing.T) {
	out, err := MergeTOML([][]byte{
		[]byte("list = [\"a\", \"b\"]\n"),
		[]byte("list = [\"c\"]\n"),
	}, nil)
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	doc := decodeTOML(t, out)
	list, ok := doc["list"].([]any)
	if !ok || len(list) != 1 || list[0] != "c" {
		t.Errorf("list = %v, want the later array to replace", doc["list"])
	}
}

func TestMergeTOMLUnionsDottedPaths(t *testing.T) {
	out, err := MergeTOML([][]byte{
		[]byte("[permissions]\nadditionalDirectories = [\"/a\", \"/b\"]\n"),
		[]byte("[permissions]\nadditionalDirectories = [\"/b\", \"/c\"]\n"),
	}, []string{"permissions.additionalDirectories"})
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	doc := decodeTOML(t, out)
	perms := doc["permissions"].(map[string]any)
	list := perms["additionalDirectories"].([]any)
	got := make([]string, 0, len(list))
	for _, v := range list {
		got = append(got, v.(string))
	}
	if strings.Join(got, ",") != "/a,/b,/c" {
		t.Errorf("union = %v, want /a,/b,/c", got)
	}
}

func TestMergeTOMLUnionRespectsTypes(t *testing.T) {
	out, err := MergeTOML([][]byte{
		[]byte("nums = [1, 1.0]\n"),
		[]byte("nums = [1.0, 2]\n"),
	}, []string{"nums"})
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	doc := decodeTOML(t, out)
	list := doc["nums"].([]any)
	// 1 (int64) and 1.0 (float64) are distinct; 1.0 already present, 2 appended.
	if len(list) != 3 {
		t.Errorf("nums = %v, want three distinct values", list)
	}
}

func TestMergeTOMLRejectsInvalidInput(t *testing.T) {
	if _, err := MergeTOML([][]byte{[]byte("= bad")}, nil); err == nil {
		t.Fatal("MergeTOML accepted invalid TOML")
	}
	if _, err := MergeTOML(nil, []string{"a..b"}); err == nil {
		t.Fatal("MergeTOML accepted an empty union segment")
	}
}

func TestMergeTOMLEmptyInputIsEmpty(t *testing.T) {
	out, err := MergeTOML(nil, nil)
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	if len(out) != 0 {
		t.Errorf("MergeTOML(nil) = %q, want empty", out)
	}
	out, err = MergeTOML([][]byte{[]byte("  \n")}, nil)
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	if len(out) != 0 {
		t.Errorf("MergeTOML(blank) = %q, want empty", out)
	}
}

func TestMergeTOMLIsDeterministicAndEndsWithNewline(t *testing.T) {
	layers := [][]byte{
		[]byte("[b]\ny = 2\nx = 1\n"),
		[]byte("[a]\nz = 3\n"),
	}
	first, err := MergeTOML(layers, nil)
	if err != nil {
		t.Fatalf("MergeTOML: %v", err)
	}
	if !strings.HasSuffix(string(first), "\n") {
		t.Errorf("output does not end with a newline: %q", first)
	}
	for i := 0; i < 10; i++ {
		again, err := MergeTOML(layers, nil)
		if err != nil {
			t.Fatalf("MergeTOML: %v", err)
		}
		if string(again) != string(first) {
			t.Fatalf("output varies between runs:\n%s\n%s", first, again)
		}
	}
}

// composeTree builds a root with a JSON and a TOML source carrying {HOME}.
func composeTree(t *testing.T) string {
	t.Helper()
	return newTree(t, map[string]string{
		"config/opencode.json":  `{"agent":{"dir":"{HOME}/.agents"},"paths":["{HOME}/bin","/usr/bin"]}`,
		"config/pi-agent.toml":  "dir = \"{HOME}/.pi\"\n\n[storage]\nroot = \"{HOME}/.pi/store\"\n",
		"config/opencode2.json": `{"theme":"dark"}`,
	})
}

func TestExpandHomeInJSONBothModes(t *testing.T) {
	root := composeTree(t)
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/opencode.json"
expand_home = true
sources = ["config/opencode.json"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, mode := range []Mode{ModeLink, ModeCopy} {
		t.Run(mode.String(), func(t *testing.T) {
			home := t.TempDir()
			if _, err := res.Apply(home, mode, ApplyOptions{}); err != nil {
				t.Fatalf("Apply: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(home, ".config", "opencode.json"))
			if err != nil {
				t.Fatalf("read composed: %v", err)
			}
			got := string(data)
			if strings.Contains(got, HomeToken) {
				t.Errorf("{HOME} survived expansion:\n%s", got)
			}
			if !strings.Contains(got, home) {
				t.Errorf("output does not carry the target home %q:\n%s", home, got)
			}
			if !strings.Contains(got, filepath.Join(home, "bin")) {
				t.Errorf("array element was not expanded:\n%s", got)
			}
			// A literal path with no token must survive untouched.
			if !strings.Contains(got, "/usr/bin") {
				t.Errorf("literal path was disturbed:\n%s", got)
			}
		})
	}
}

func TestExpandHomeInTOMLBothModes(t *testing.T) {
	root := composeTree(t)
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/pi-agent.toml"
format = "toml"
expand_home = true
sources = ["config/pi-agent.toml"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, mode := range []Mode{ModeLink, ModeCopy} {
		t.Run(mode.String(), func(t *testing.T) {
			home := t.TempDir()
			if _, err := res.Apply(home, mode, ApplyOptions{}); err != nil {
				t.Fatalf("Apply: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(home, ".config", "pi-agent.toml"))
			if err != nil {
				t.Fatalf("read composed: %v", err)
			}
			doc := decodeTOML(t, data)
			if doc["dir"] != filepath.Join(home, ".pi") {
				t.Errorf("dir = %v, want the expanded home", doc["dir"])
			}
			storage := doc["storage"].(map[string]any)
			if storage["root"] != filepath.Join(home, ".pi", "store") {
				t.Errorf("storage.root = %v", storage["root"])
			}
			if strings.Contains(string(data), HomeToken) {
				t.Errorf("{HOME} survived: %q", data)
			}
		})
	}
}

func TestExpandHomeAutoInfersTOML(t *testing.T) {
	root := composeTree(t)
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/pi-agent.toml"
expand_home = true
sources = ["config/pi-agent.toml"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "pi-agent.toml"))
	if err != nil {
		t.Fatalf("read composed: %v", err)
	}
	if !strings.Contains(string(data), filepath.Join(home, ".pi")) {
		t.Errorf("auto-inferred TOML did not expand the token: %q", data)
	}
}

func TestExpandHomeIsOredAcrossLayers(t *testing.T) {
	root := newTree(t, map[string]string{
		"a.json": `{"a":"{HOME}/a"}`,
		"b.json": `{"b":"{HOME}/b"}`,
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/x.json"
sources = ["a.json"]

[harnesses.claude]

[[harnesses.claude.compose]]
dest = ".config/x.json"
expand_home = true
sources = ["b.json"]
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !res.Composed[0].ExpandHome {
		t.Fatal("expand_home from the later layer was dropped")
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "x.json"))
	if err != nil {
		t.Fatalf("read composed: %v", err)
	}
	if strings.Contains(string(data), HomeToken) {
		t.Errorf("both layers should expand:\n%s", data)
	}
}

func TestExpandHomeWithoutTokenIsByteIdentical(t *testing.T) {
	root := newTree(t, map[string]string{"a.json": `{"theme":"dark"}`})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/x.json"
expand_home = true
sources = ["a.json"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "x.json"))
	if err != nil {
		t.Fatalf("read composed: %v", err)
	}
	if string(data) != "{\n  \"theme\": \"dark\"\n}\n" {
		t.Errorf("composed = %q", data)
	}
}

func TestComposeTOMLPreserveExistingAndOverlay(t *testing.T) {
	root := newTree(t, map[string]string{
		"base.toml":    "[server]\nport = 8080\n",
		"overlay.toml": "[server]\nport = 9000\n[feature]\non = true\n",
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/app.toml"
preserve_existing = true
sources = ["base.toml"]
local_overlay = "overlay.toml"
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	dest := filepath.Join(home, ".config", "app.toml")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("[host]\nname = \"mine\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	doc := decodeTOML(t, mustRead(t, dest))
	if doc["host"].(map[string]any)["name"] != "mine" {
		t.Errorf("preserve_existing lost the host table: %v", doc)
	}
	if doc["server"].(map[string]any)["port"] != int64(9000) {
		t.Errorf("overlay did not win: %v", doc)
	}
	if doc["feature"].(map[string]any)["on"] != true {
		t.Errorf("overlay table missing: %v", doc)
	}
}

func TestComposeTOMLCopyModeIsStateless(t *testing.T) {
	root := newTree(t, map[string]string{
		"base.toml":    "[server]\nport = 8080\n",
		"overlay.toml": "[server]\nport = 9000\n",
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/app.toml"
preserve_existing = true
sources = ["base.toml"]
local_overlay = "overlay.toml"
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	dest := filepath.Join(home, ".config", "app.toml")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("[host]\nname = \"mine\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data := string(mustRead(t, dest))
	if strings.Contains(data, "mine") || strings.Contains(data, "9000") {
		t.Errorf("copy mode leaked host state:\n%s", data)
	}
	if !strings.Contains(data, "8080") {
		t.Errorf("copy mode dropped the manifest source:\n%s", data)
	}
	if info, err := os.Stat(dest); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("copy mode composed perm = %v (%v), want 0600", info.Mode().Perm(), err)
	}
}

func TestComposeExpandHomeUsesHomeDirOverride(t *testing.T) {
	root := newTree(t, map[string]string{
		"cfg.json": `{"prompt": "{HOME}/.agents/AGENTS.md"}`,
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/app.json"
sources = ["cfg.json"]
expand_home = true
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	stage := t.TempDir()
	if _, err := res.Apply(stage, ModeCopy, ApplyOptions{HomeDir: "/home/agent"}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got := string(mustRead(t, filepath.Join(stage, ".config", "app.json")))
	if !strings.Contains(got, `"/home/agent/.agents/AGENTS.md"`) || strings.Contains(got, stage) {
		t.Fatalf("expand_home with HomeDir override produced:\n%s", got)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
