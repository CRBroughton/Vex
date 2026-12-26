// Package schema validates JSON values against the subset of JSON Schema
// Vex uses: the host, user and manifest schemas in schema/, and the module
// option schemas `just manifests` generates from Nix declarations.
//
// Supported: type, properties, additionalProperties, required, enum,
// minimum, maximum, minLength, minItems, maxItems, uniqueItems, pattern,
// items, anyOf, and the Vex extension x-nix-only (an option only Nix can
// set). Annotations (description, default, examples, ...) are ignored.
package schema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

// Problem is one validation failure at a path such as modules.server.cache.port.
type Problem struct {
	Path string
	Msg  string
}

func (p Problem) String() string {
	if p.Path == "" {
		return p.Msg
	}
	return p.Path + ": " + p.Msg
}

// Validate checks v against schema s (a parsed JSON Schema). path prefixes
// every problem's path.
func Validate(v any, s *jsonx.Object, path string) []Problem {
	var out []Problem
	validate(v, s, path, &out)
	return out
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func validate(v any, s *jsonx.Object, path string, out *[]Problem) {
	if s == nil {
		return
	}
	add := func(format string, args ...any) {
		*out = append(*out, Problem{path, fmt.Sprintf(format, args...)})
	}

	if only, _ := get[bool](s, "x-nix-only"); only {
		kind, _ := get[string](s, "x-nix-type")
		if kind == "" {
			kind = "Nix value"
		}
		add("is a %s and can only be set from Nix (extra.nix / default.nix), not vex.json", kind)
		return
	}

	if anyOf, ok := get[[]any](s, "anyOf"); ok {
		for _, alt := range anyOf {
			if alt, ok := alt.(*jsonx.Object); ok && len(Validate(v, alt, path)) == 0 {
				return
			}
		}
		var types []string
		for _, alt := range anyOf {
			if alt, ok := alt.(*jsonx.Object); ok {
				if t, ok := get[string](alt, "type"); ok {
					types = append(types, t)
				} else if e, ok := get[[]any](alt, "enum"); ok && len(e) == 1 {
					types = append(types, strings.TrimSpace(string(jsonx.Marshal(e[0]))))
				}
			}
		}
		if len(types) == len(anyOf) {
			add("must be %s, not %s", orList(types), describe(v))
		} else {
			add("does not match any allowed form")
		}
		return
	}

	if enum, ok := get[[]any](s, "enum"); ok {
		for _, e := range enum {
			if equal(v, e) {
				return
			}
		}
		var names []string
		for _, e := range enum {
			names = append(names, strings.TrimSpace(string(jsonx.Marshal(e))))
		}
		add("must be one of %s, not %s", strings.Join(names, ", "), describe(v))
		return
	}

	if t, ok := get[string](s, "type"); ok && !hasType(v, t) {
		add("must be %s, not %s", article(t), describe(v))
		return
	}

	switch t := v.(type) {
	case *jsonx.Object:
		validateObject(t, s, path, out)
	case []any:
		if n, ok := number(s, "minItems"); ok && float64(len(t)) < n {
			if n == 1 {
				add("must not be empty")
			} else {
				add("must have at least %v items", n)
			}
		}
		if n, ok := number(s, "maxItems"); ok && float64(len(t)) > n {
			if n == 0 {
				add("must be empty")
			} else {
				add("must have at most %v items", n)
			}
		}
		if u, _ := get[bool](s, "uniqueItems"); u {
			for i := range t {
				for j := i + 1; j < len(t); j++ {
					if equal(t[i], t[j]) {
						add("lists %s twice", describe(t[i]))
					}
				}
			}
		}
		if items := s.Object("items"); items != nil {
			for i, e := range t {
				validate(e, items, fmt.Sprintf("%s[%d]", path, i), out)
			}
		}
	case string:
		if n, ok := number(s, "minLength"); ok && float64(len(t)) < n {
			add("must not be empty")
		}
		if p, ok := get[string](s, "pattern"); ok {
			if re, err := regexp.Compile(p); err == nil && !re.MatchString(t) {
				add("%q does not match the pattern %s", t, p)
			}
		}
	case json.Number:
		f, _ := t.Float64()
		if n, ok := number(s, "minimum"); ok && f < n {
			add("must be at least %v, not %v", n, t)
		}
		if n, ok := number(s, "maximum"); ok && f > n {
			add("must be at most %v, not %v", n, t)
		}
	}
}

func validateObject(o *jsonx.Object, s *jsonx.Object, path string, out *[]Problem) {
	props := s.Object("properties")
	if req, ok := get[[]any](s, "required"); ok && !disabled(o) {
		for _, r := range req {
			if name, ok := r.(string); ok && !o.Has(name) {
				*out = append(*out, Problem{path, fmt.Sprintf("missing required %q", name)})
			}
		}
	}
	extra, _ := s.Get("additionalProperties")
	for _, k := range o.Keys() {
		v, _ := o.Get(k)
		if props != nil {
			if ps, ok := props.Get(k); ok {
				validate(v, ps.(*jsonx.Object), join(path, k), out)
				continue
			}
		}
		switch e := extra.(type) {
		case bool:
			if !e {
				msg := fmt.Sprintf("unknown option %q", k)
				if props != nil {
					if guess := Closest(k, props.Keys()); guess != "" {
						msg += fmt.Sprintf(" (did you mean %q?)", guess)
					} else if props.Len() > 0 {
						msg += fmt.Sprintf("; known: %s", strings.Join(sorted(props.Keys()), ", "))
					}
				}
				*out = append(*out, Problem{path, msg})
			}
		case *jsonx.Object:
			validate(v, e, join(path, k), out)
		}
	}
}

// disabled reports an option group switched off with "enable": false. Nix
// never reads the rest of a disabled group, so its required options are not
// required either (vex.server.builder.repo with the builder off).
func disabled(o *jsonx.Object) bool {
	v, ok := o.Get("enable")
	b, isBool := v.(bool)
	return ok && isBool && !b
}

func get[T any](o *jsonx.Object, key string) (T, bool) {
	var zero T
	v, ok := o.Get(key)
	if !ok {
		return zero, false
	}
	t, ok := v.(T)
	return t, ok
}

func number(o *jsonx.Object, key string) (float64, bool) {
	n, ok := get[json.Number](o, key)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

func hasType(v any, t string) bool {
	switch t {
	case "object":
		_, ok := v.(*jsonx.Object)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Int64()
		return err == nil
	}
	return true
}

func equal(a, b any) bool { return string(jsonx.Marshal(a)) == string(jsonx.Marshal(b)) }

func describe(v any) string {
	switch t := v.(type) {
	case string:
		return fmt.Sprintf("%q", t)
	case json.Number:
		return t.String()
	case bool:
		return fmt.Sprint(t)
	case nil:
		return "null"
	}
	return article(jsonx.TypeName(v))
}

func article(t string) string {
	switch t {
	case "object", "array", "integer":
		return "an " + t
	case "null":
		return "null"
	}
	return "a " + t
}

func orList(types []string) string {
	var named []string
	for _, t := range types {
		switch t {
		case "true", "false", "null": // a literal, from a one-value enum
			named = append(named, t)
		default:
			named = append(named, article(t))
		}
	}
	return strings.Join(named, " or ")
}

func sorted(s []string) []string {
	s = append([]string(nil), s...)
	sort.Strings(s)
	return s
}

// Closest returns the candidate within a small edit distance of s, for
// "did you mean" hints, or "" if none is close.
func Closest(s string, candidates []string) string {
	best, bestD := "", 3
	for _, c := range candidates {
		if d := distance(strings.ToLower(s), strings.ToLower(c)); d < bestD {
			best, bestD = c, d
		}
	}
	if best != "" && bestD >= len(s) {
		return ""
	}
	return best
}

func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
