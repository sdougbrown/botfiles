package botfiles

import (
	"bytes"
	"strconv"
)

// MiseTOML renders the merged [tools] table as a mise.toml document. Tools are
// sorted by name so the bytes are stable across runs. Layers merge in
// resolution order, so a harness or variant version wins over [tools]. It
// returns nil when the resolved plan declares no tools.
func (r *Resolved) MiseTOML() []byte {
	if r == nil || len(r.Tools) == 0 {
		return nil
	}
	var b bytes.Buffer
	b.WriteString("[tools]\n")
	for _, name := range sortedKeys(r.Tools) {
		b.WriteString(quoteTOMLKey(name))
		b.WriteString(" = ")
		b.WriteString(strconv.Quote(r.Tools[name]))
		b.WriteString("\n")
	}
	return b.Bytes()
}

// MiseTOML renders the manifest's own [tools] table, without harnesses or a
// variant.
func (m *Manifest) MiseTOML() []byte {
	if m == nil || len(m.Tools) == 0 {
		return nil
	}
	return (&Resolved{Tools: m.Tools}).MiseTOML()
}

// quoteTOMLKey renders a key bare when TOML allows it, and quoted otherwise
// (tool names like "github:sdougbrown/avenor" need quotes).
func quoteTOMLKey(key string) string {
	if isBareKey(key) {
		return key
	}
	return strconv.Quote(key)
}

func isBareKey(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
