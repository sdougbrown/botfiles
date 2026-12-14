package botfiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// HomeToken is the literal placeholder expanded in composed string values when
// a ComposeSpec sets expand_home.
const HomeToken = "{HOME}"

// composeFormat names the document format of one composed target.
type composeFormat int

const (
	composeJSON composeFormat = iota
	composeTOML
)

func (f composeFormat) String() string {
	if f == composeTOML {
		return "toml"
	}
	return "json"
}

// resolveComposeFormat turns a manifest format value and destination into a
// concrete format. An explicit json or toml wins; auto (or empty) infers from
// the destination extension and fails closed on anything else.
func resolveComposeFormat(spec, dest string) (composeFormat, error) {
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "json":
		return composeJSON, nil
	case "toml":
		return composeTOML, nil
	case "", "auto":
		switch strings.ToLower(path.Ext(dest)) {
		case ".json":
			return composeJSON, nil
		case ".toml":
			return composeTOML, nil
		}
		return 0, fmt.Errorf("dest %q: cannot infer a format from its extension; set format = \"json\" or format = \"toml\"", dest)
	}
	return 0, fmt.Errorf("dest %q: unknown format %q (want auto, json, or toml)", dest, spec)
}

// MergeJSON deep-merges JSON layers in order and returns a deterministic,
// indented document. Later layers win for objects; arrays and scalars are
// replaced, except at the given dotted paths, where arrays are unioned in
// order without duplicates. An empty layer is an empty object.
func MergeJSON(layers [][]byte, unionPaths []string) ([]byte, error) {
	return renderMerged(layers, unionPaths, composeJSON, false, "")
}

// MergeTOML deep-merges TOML layers in order and returns a deterministic
// document with a trailing newline. Tables merge recursively; arrays and
// scalars are replaced, except at the given dotted paths, where arrays are
// unioned in order without duplicates. An empty layer contributes no keys.
func MergeTOML(layers [][]byte, unionPaths []string) ([]byte, error) {
	return renderMerged(layers, unionPaths, composeTOML, false, "")
}

// renderMerged merges layers in the given format, optionally expanding the
// {HOME} token in every string value, and encodes the result.
func renderMerged(layers [][]byte, unionPaths []string, format composeFormat, expandHome bool, targetHome string) ([]byte, error) {
	merged, err := mergeLayers(layers, unionPaths, format)
	if err != nil {
		return nil, err
	}
	if expandHome {
		if strings.TrimSpace(targetHome) == "" {
			return nil, errors.New("expand_home needs a target home to substitute")
		}
		merged = expandHomeToken(merged, targetHome).(map[string]any)
	}
	return encodeDoc(merged, format)
}

// mergeLayers decodes and deep-merges the layers of one format.
func mergeLayers(layers [][]byte, unionPaths []string, format composeFormat) (map[string]any, error) {
	unions := map[string]bool{}
	for _, p := range unionPaths {
		segs, err := splitDottedPath(p)
		if err != nil {
			return nil, err
		}
		unions[strings.Join(segs, ".")] = true
	}
	key := canonicalJSONKey
	if format == composeTOML {
		key = canonicalTOMLKey
	}
	merged := map[string]any{}
	for i, raw := range layers {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		doc, err := decodeLayer(i, raw, format)
		if err != nil {
			return nil, err
		}
		if doc == nil {
			continue
		}
		deepMerge(merged, doc, nil, unions, key)
	}
	return merged, nil
}

func decodeLayer(i int, raw []byte, format composeFormat) (map[string]any, error) {
	if format == composeTOML {
		var doc map[string]any
		if err := toml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("layer %d: invalid TOML: %w", i+1, err)
		}
		return doc, nil
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("layer %d: invalid JSON: %w", i+1, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("layer %d: trailing data after JSON value", i+1)
	}
	if doc == nil {
		return nil, nil
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("layer %d: top-level JSON value must be an object", i+1)
	}
	return obj, nil
}

// encodeDoc renders a merged document in one format. JSON is indented and TOML
// is canonical; both end with a newline when they hold anything.
func encodeDoc(doc map[string]any, format composeFormat) ([]byte, error) {
	if format == composeTOML {
		out, err := toml.Marshal(doc)
		if err != nil {
			return nil, fmt.Errorf("encode merged TOML: %w", err)
		}
		out = bytes.TrimRight(out, "\n")
		if len(out) == 0 {
			return []byte{}, nil
		}
		return append(out, '\n'), nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode merged JSON: %w", err)
	}
	return append(out, '\n'), nil
}

func deepMerge(dst, src map[string]any, prefix []string, unions map[string]bool, key func(any) string) {
	for k, value := range src {
		path := append(append([]string(nil), prefix...), k)
		if unions[strings.Join(path, ".")] {
			dst[k] = unionValues(dst[k], value, key)
			continue
		}
		srcObj, srcIsObj := value.(map[string]any)
		if !srcIsObj {
			dst[k] = value
			continue
		}
		if dstObj, ok := dst[k].(map[string]any); ok {
			deepMerge(dstObj, srcObj, path, unions, key)
			continue
		}
		fresh := map[string]any{}
		deepMerge(fresh, srcObj, path, unions, key)
		dst[k] = fresh
	}
}

// unionValues appends values of add that are not already present in base,
// preserving order. Non-array values replace base.
func unionValues(base, add any, key func(any) string) any {
	addList, ok := add.([]any)
	if !ok {
		return add
	}
	baseList, ok := base.([]any)
	if !ok {
		return addList
	}
	out := make([]any, 0, len(baseList)+len(addList))
	seen := make(map[string]bool, len(baseList)+len(addList))
	for _, item := range append(append([]any{}, baseList...), addList...) {
		k := key(item)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	return out
}

// canonicalJSONKey identifies one JSON value for union de-duplication.
func canonicalJSONKey(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%T:%#v", v, v)
	}
	return string(data)
}

// canonicalTOMLKey identifies one TOML value for union de-duplication. The Go
// syntax rendering keeps types apart (1 is not 1.0) and sorts map keys.
func canonicalTOMLKey(v any) string {
	return fmt.Sprintf("%T:%#v", v, v)
}

// expandHomeToken replaces the literal {HOME} token in every object key and
// string value of a decoded document, recursing through objects and arrays.
// Keys without {HOME} are placed before keys that contain {HOME} so a template
// key overrides an already-expanded key deterministically.
func expandHomeToken(v any, home string) any {
	switch doc := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(doc))
		for k := range doc {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			hi := strings.Contains(keys[i], HomeToken)
			hj := strings.Contains(keys[j], HomeToken)
			if hi != hj {
				return !hi
			}
			return keys[i] < keys[j]
		})
		out := make(map[string]any, len(doc))
		for _, k := range keys {
			out[strings.ReplaceAll(k, HomeToken, home)] = expandHomeToken(doc[k], home)
		}
		return out
	case []any:
		for i, item := range doc {
			doc[i] = expandHomeToken(item, home)
		}
		return doc
	case string:
		return strings.ReplaceAll(doc, HomeToken, home)
	}
	return v
}

// splitDottedPath splits and validates a union path such as
// "permissions.additionalDirectories".
func splitDottedPath(p string) ([]string, error) {
	if strings.TrimSpace(p) == "" {
		return nil, errors.New("union path is empty")
	}
	segs := strings.Split(p, ".")
	for _, s := range segs {
		if s == "" {
			return nil, fmt.Errorf("union path %q has an empty segment", p)
		}
		if strings.TrimSpace(s) != s {
			return nil, fmt.Errorf("union path %q has a segment with surrounding space", p)
		}
	}
	return segs, nil
}

// composeLayers collects the documents one Compose target merges, lowest layer
// first. existing is the current target content, read by the caller in link
// mode only.
//
// With recorded manifest layers, each layer contributes its sources followed by
// its host overlay, so overlays accumulate in layer order. A Compose built by
// hand (no records) falls back to Sources then LocalOverlay.
func composeLayers(c Compose, existing []byte, mode Mode) ([][]byte, error) {
	layers := make([][]byte, 0, len(c.Sources)+len(c.LocalOverlays)+2)
	switch mode {
	case ModeLink:
		if c.PreserveExisting && len(existing) > 0 {
			layers = append(layers, existing)
		}
	case ModeCopy:
		// Copy mode is stateless: no preserved target, no host overlay.
	default:
		return nil, fmt.Errorf("compose %s: unknown mode %v", c.Dest, mode)
	}

	var ordered []composeLayer
	if len(c.layers) > 0 {
		ordered = c.layers
	} else {
		ordered = []composeLayer{{sources: c.Sources, overlay: c.LocalOverlay}}
	}
	for _, l := range ordered {
		for _, src := range l.sources {
			data, err := os.ReadFile(src)
			if err != nil {
				return nil, fmt.Errorf("compose %s: read %s: %w", c.Dest, src, err)
			}
			layers = append(layers, data)
		}
		if mode == ModeCopy || l.overlay == "" {
			continue
		}
		data, err := os.ReadFile(l.overlay)
		switch {
		case err == nil:
			layers = append(layers, data)
		case errors.Is(err, os.ErrNotExist):
			// A gitignored host overlay that is not present is a clean skip.
		default:
			return nil, fmt.Errorf("compose %s: read local overlay %s: %w", c.Dest, l.overlay, err)
		}
	}
	return layers, nil
}

// renderCompose assembles one composed target for the given mode. existing is
// the current target content, read by the caller in link mode only.
// targetHome substitutes {HOME} when the spec asks for it.
func renderCompose(c Compose, existing []byte, mode Mode, targetHome string) ([]byte, error) {
	format, err := resolveComposeFormat(c.Format, c.Dest)
	if err != nil {
		return nil, fmt.Errorf("compose %s: %w", c.Dest, err)
	}
	layers, err := composeLayers(c, existing, mode)
	if err != nil {
		return nil, err
	}
	out, err := renderMerged(layers, c.Union, format, c.ExpandHome, targetHome)
	if err != nil {
		return nil, fmt.Errorf("compose %s: %w", c.Dest, err)
	}
	return out, nil
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory, then renames it into place. The temporary file starts private so
// the finished file never appears with wider permissions than requested.
func writeFileAtomic(path string, data []byte, perm, dirPerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
