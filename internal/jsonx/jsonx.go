package jsonx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// DecodeObject decodes JSON bytes into a map[string]any using json.Number so
// integers retain exact precision.
func DecodeObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("JSON value must be an object")
	}
	return obj, nil
}

// ReadObject reads and decodes a JSON object from disk.
func ReadObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return DecodeObject(data)
}

// ReadObjectOrEmpty reads a JSON object from path, returning an empty map if the
// file does not exist or cannot be decoded as an object.
func ReadObjectOrEmpty(path string) map[string]any {
	obj, err := ReadObject(path)
	if err != nil {
		return map[string]any{}
	}
	return obj
}

// MarshalPretty serializes v with 2-space indentation and trailing newline.
func MarshalPretty(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MarshalCompact serializes v without indentation or trailing newline.
func MarshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// WriteFileAtomic writes data to a temporary file in the same directory, sets
// mode, optionally chowns (pass -1 to skip), and renames atomically to target.
func WriteFileAtomic(target string, data []byte, mode os.FileMode, uid, gid int) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp.*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		cleanup()
		return err
	}
	if uid >= 0 || gid >= 0 {
		_ = os.Chown(tmpName, uid, gid)
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

// WriteObjectAtomic marshals obj prettily and writes it atomically.
func WriteObjectAtomic(target string, obj map[string]any, mode os.FileMode) error {
	data, err := MarshalPretty(obj)
	if err != nil {
		return err
	}
	return WriteFileAtomic(target, data, mode, -1, -1)
}

// Clone deep-copies a JSON-compatible value.
func Clone[T any](v T) T {
	data, err := json.Marshal(v)
	if err != nil {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out T
	if err := dec.Decode(&out); err != nil {
		return v
	}
	return out
}

// Equal compares two JSON-compatible values structurally.
func Equal(a, b any) bool {
	ba, err1 := MarshalCompact(a)
	bb, err2 := MarshalCompact(b)
	if err1 != nil || err2 != nil {
		return false
	}
	// Canonicalize key ordering via json.Marshal (Go sorts map keys deterministically).
	var va, vb any
	if json.Unmarshal(ba, &va) != nil || json.Unmarshal(bb, &vb) != nil {
		return false
	}
	ca, err1 := json.Marshal(va)
	cb, err2 := json.Marshal(vb)
	if err1 != nil || err2 != nil {
		return false
	}
	return bytes.Equal(ca, cb)
}

// Map returns m[key] as map[string]any, or nil if absent/wrong type.
func Map(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, ok := m[key].(map[string]any)
	if !ok {
		return nil
	}
	return v
}

// EnsureMap returns m[key] as map[string]any, creating it if absent.
func EnsureMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok && v != nil {
		return v
	}
	sub := map[string]any{}
	m[key] = sub
	return sub
}

// Slice returns m[key] as []any, or nil.
func Slice(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	v, ok := m[key].([]any)
	if !ok {
		return nil
	}
	return v
}

// String returns m[key] as string, or "".
func String(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// StringOr returns m[key] as string, or fallback if empty/absent.
func StringOr(m map[string]any, key, fallback string) string {
	if s := String(m, key); s != "" {
		return s
	}
	return fallback
}

// Bool returns m[key] as bool.
func Bool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

// Int returns m[key] as int (handling json.Number, float64, int, int64).
func Int(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	return ToInt(m[key])
}

// Int64 returns m[key] as int64.
func Int64(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	return ToInt64(m[key])
}

// ToInt converts a decoded JSON numeric value to int.
func ToInt(v any) (int, bool) {
	n, ok := ToInt64(v)
	return int(n), ok
}

// ToInt64 converts a decoded JSON numeric value to int64.
func ToInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, true
		}
		if f, err := x.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(x), true
	case int:
		return int64(x), true
	case int64:
		return x, true
	case string:
		if i, err := strconv.ParseInt(x, 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

// StringSlice extracts string elements from a slice value.
func StringSlice(m map[string]any, key string) []string {
	raw := Slice(m, key)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// MapAt navigates nested maps, returning nil if any key is missing.
func MapAt(root map[string]any, keys ...string) map[string]any {
	cur := root
	for _, k := range keys {
		cur = Map(cur, k)
		if cur == nil {
			return nil
		}
	}
	return cur
}

// FindInbound locates an inbound object by tag inside config.
func FindInbound(cfg map[string]any, tag string) (int, map[string]any) {
	inbounds := Slice(cfg, "inbounds")
	for i, raw := range inbounds {
		if inb, ok := raw.(map[string]any); ok && String(inb, "tag") == tag {
			return i, inb
		}
	}
	return -1, nil
}

// FindOutbound locates an outbound object by tag inside config.
func FindOutbound(cfg map[string]any, tag string) (int, map[string]any) {
	outbounds := Slice(cfg, "outbounds")
	for i, raw := range outbounds {
		if out, ok := raw.(map[string]any); ok && String(out, "tag") == tag {
			return i, out
		}
	}
	return -1, nil
}

// InboundMeta returns meta.inbounds[tag] or nil.
func InboundMeta(meta map[string]any, tag string) map[string]any {
	return MapAt(meta, "inbounds", tag)
}

// MergePatch merges patch into dst, deleting keys whose patch value is nil.
func MergePatch(dst, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}
		dst[k] = v
	}
}
