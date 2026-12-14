package botfiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MergeJSON deep-merges JSON layers in order and returns a deterministic,
// indented document. Later layers win for objects; arrays and scalars are
// replaced, except at the given dotted paths, where arrays are unioned in
// order without duplicates. An empty layer is an empty object.
func MergeJSON(layers [][]byte, unionPaths []string) ([]byte, error) {
	unions := map[string]bool{}
	for _, p := range unionPaths {
		segs, err := splitDottedPath(p)
		if err != nil {
			return nil, err
		}
		unions[strings.Join(segs, ".")] = true
	}
	merged := map[string]any{}
	for i, raw := range layers {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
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
			continue
		}
		obj, ok := doc.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("layer %d: top-level JSON value must be an object", i+1)
		}
		deepMerge(merged, obj, nil, unions)
	}
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode merged JSON: %w", err)
	}
	return append(out, '\n'), nil
}

func deepMerge(dst, src map[string]any, prefix []string, unions map[string]bool) {
	for key, value := range src {
		path := append(append([]string(nil), prefix...), key)
		if unions[strings.Join(path, ".")] {
			dst[key] = unionJSON(dst[key], value)
			continue
		}
		srcObj, srcIsObj := value.(map[string]any)
		if !srcIsObj {
			dst[key] = value
			continue
		}
		if dstObj, ok := dst[key].(map[string]any); ok {
			deepMerge(dstObj, srcObj, path, unions)
			continue
		}
		fresh := map[string]any{}
		deepMerge(fresh, srcObj, path, unions)
		dst[key] = fresh
	}
}

// unionJSON appends values of add that are not already present in base,
// preserving order. Non-array values replace base.
func unionJSON(base, add any) any {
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
		key, err := json.Marshal(item)
		if err != nil {
			out = append(out, item)
			continue
		}
		if seen[string(key)] {
			continue
		}
		seen[string(key)] = true
		out = append(out, item)
	}
	return out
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

// renderCompose assembles one composed JSON target for the given mode. existing
// is the current target content, read by the caller in link mode only.
func renderCompose(c Compose, existing []byte, mode Mode) ([]byte, error) {
	layers := make([][]byte, 0, len(c.Sources)+2)
	switch mode {
	case ModeLink:
		if c.PreserveExisting && len(existing) > 0 {
			layers = append(layers, existing)
		}
		for _, src := range c.Sources {
			data, err := os.ReadFile(src)
			if err != nil {
				return nil, fmt.Errorf("compose %s: read %s: %w", c.Dest, src, err)
			}
			layers = append(layers, data)
		}
		if c.LocalOverlay != "" {
			data, err := os.ReadFile(c.LocalOverlay)
			switch {
			case err == nil:
				layers = append(layers, data)
			case errors.Is(err, os.ErrNotExist):
				// A gitignored host overlay that is not present is a clean skip.
			default:
				return nil, fmt.Errorf("compose %s: read local overlay %s: %w", c.Dest, c.LocalOverlay, err)
			}
		}
	case ModeCopy:
		// Copy mode is stateless: no preserved target, no host overlay.
		for _, src := range c.Sources {
			data, err := os.ReadFile(src)
			if err != nil {
				return nil, fmt.Errorf("compose %s: read %s: %w", c.Dest, src, err)
			}
			layers = append(layers, data)
		}
	default:
		return nil, fmt.Errorf("compose %s: unknown mode %v", c.Dest, mode)
	}
	out, err := MergeJSON(layers, c.Union)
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
