package labels

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Load reads and parses a reviewed YAML label file.
func Load(path string) ([]Spec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, path)
}

// Parse parses a YAML sequence of label mappings (name, color, description, optional from).
// path is used in error messages.
func Parse(data []byte, path string) ([]Spec, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")

	type rawItem struct {
		line int
		seen map[string]bool
		spec Spec
	}

	var items []*rawItem
	var cur *rawItem
	dashIndent := -1
	keyIndent := -1
	startedDoc := false

	fail := func(lineNo int, format string, args ...any) ([]Spec, error) {
		return nil, fmt.Errorf("%s:%d: %s", path, lineNo, fmt.Sprintf(format, args...))
	}

	addField := func(it *rawItem, lineNo int, key, val string) error {
		switch key {
		case "name", "color", "description", "from":
		default:
			return fmt.Errorf("%s:%d: unknown key %q (allowed: name, color, description, from)", path, lineNo, key)
		}
		if it.seen[key] {
			return fmt.Errorf("%s:%d: duplicate key %q", path, lineNo, key)
		}
		it.seen[key] = true
		switch key {
		case "name":
			it.spec.Name = val
		case "color":
			it.spec.Color = val
		case "description":
			it.spec.Description = val
		case "from":
			it.spec.From = val
		}
		return nil
	}

	for idx, rawLine := range lines {
		lineNo := idx + 1
		if strings.TrimSpace(rawLine) == "" {
			continue
		}
		indent, content, err := leadingSpaces(rawLine)
		if err != nil {
			return fail(lineNo, "%v", err)
		}
		if strings.HasPrefix(content, "#") {
			continue
		}
		if indent == 0 && (content == "---" || strings.HasPrefix(content, "--- ") || strings.HasPrefix(content, "---\t")) {
			if startedDoc || len(items) > 0 {
				return fail(lineNo, "unexpected document separator ---")
			}
			startedDoc = true
			continue
		}
		if indent == 0 && (content == "..." || strings.HasPrefix(content, "... ") || strings.HasPrefix(content, "...\t")) {
			break
		}
		if len(items) == 0 && content == "[]" {
			return nil, nil
		}

		// Sequence item start: "-" alone or "- <rest>".
		if content == "-" || strings.HasPrefix(content, "- ") || strings.HasPrefix(content, "-\t") {
			if dashIndent < 0 {
				dashIndent = indent
			} else if indent != dashIndent {
				return fail(lineNo, "inconsistent list indentation (got %d spaces, want %d)", indent, dashIndent)
			}
			cur = &rawItem{line: lineNo, seen: map[string]bool{}}
			items = append(items, cur)
			keyIndent = -1

			rest := strings.TrimPrefix(content, "-")
			trimmed := strings.TrimLeft(rest, " \t")
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.HasPrefix(trimmed, "{") {
				pairs, err := parseFlowMapping(trimmed)
				if err != nil {
					return fail(lineNo, "%v", err)
				}
				for _, kv := range pairs {
					if err := addField(cur, lineNo, kv[0], kv[1]); err != nil {
						return nil, err
					}
				}
				// A flow mapping finishes the item on this line.
				cur = nil
				continue
			}
			if strings.ContainsRune(rest[:len(rest)-len(trimmed)], '\t') {
				return fail(lineNo, "tabs are not allowed for indentation")
			}
			keyIndent = indent + 1 + (len(rest) - len(trimmed))
			k, v, err := parseKeyValue(trimmed)
			if err != nil {
				return fail(lineNo, "%v", err)
			}
			if err := addField(cur, lineNo, k, v); err != nil {
				return nil, err
			}
			continue
		}

		// Continuation key: value line for the current list item.
		if cur == nil {
			return fail(lineNo, "expected a YAML list entry starting with '-'")
		}
		if indent <= dashIndent {
			return fail(lineNo, "unexpected indentation (got %d spaces, expected > %d)", indent, dashIndent)
		}
		if keyIndent < 0 {
			keyIndent = indent
		} else if indent != keyIndent {
			return fail(lineNo, "inconsistent key indentation (got %d spaces, want %d)", indent, keyIndent)
		}
		k, v, err := parseKeyValue(content)
		if err != nil {
			return fail(lineNo, "%v", err)
		}
		if err := addField(cur, lineNo, k, v); err != nil {
			return nil, err
		}
	}

	out := make([]Spec, 0, len(items))
	seenName := map[string]int{}
	seenFrom := map[string]int{}
	for _, it := range items {
		s := it.spec
		s.Name = strings.TrimSpace(s.Name)
		if s.Name == "" || strings.ContainsAny(s.Name, "\r\n") {
			return fail(it.line, "label name is required and must be a single line")
		}
		if !it.seen["color"] || strings.TrimSpace(s.Color) == "" {
			return fail(it.line, "label %q: color is required (quote \"#rrggbb\" in YAML, or omit '#')", s.Name)
		}
		normColor, err := normalizeColor(s.Color)
		if err != nil {
			return fail(it.line, "label %q: %v", s.Name, err)
		}
		s.Color = normColor
		if strings.ContainsAny(s.Description, "\r\n") {
			return fail(it.line, "label %q: description must be a single line", s.Name)
		}
		s.From = strings.TrimSpace(s.From)
		if strings.ContainsAny(s.From, "\r\n") {
			return fail(it.line, "label %q: from must be a single line", s.Name)
		}
		lowerName := strings.ToLower(s.Name)
		if prev, dup := seenName[lowerName]; dup {
			return fail(it.line, "duplicate label %q (first defined at line %d)", s.Name, prev)
		}
		seenName[lowerName] = it.line
		if s.From != "" {
			lowerFrom := strings.ToLower(s.From)
			if lowerFrom == lowerName {
				return fail(it.line, "label %q: from %q is the same as name (case-insensitive)", s.Name, s.From)
			}
			if prev, dup := seenFrom[lowerFrom]; dup {
				return fail(it.line, "label %q: duplicate from %q (first used at line %d)", s.Name, s.From, prev)
			}
			seenFrom[lowerFrom] = it.line
		}
		out = append(out, s)
	}

	// Cross-check: no entry's from may match another entry's name (case-insensitive).
	for i, s := range out {
		if s.From == "" {
			continue
		}
		if line, exists := seenName[strings.ToLower(s.From)]; exists {
			return fail(items[i].line, "label %q: from %q matches another label in this file (line %d)", s.Name, s.From, line)
		}
	}

	return out, nil
}

func leadingSpaces(line string) (int, string, error) {
	i := 0
	for i < len(line) {
		if line[i] == ' ' {
			i++
			continue
		}
		if line[i] == '\t' {
			return 0, "", fmt.Errorf("tabs are not allowed for indentation")
		}
		break
	}
	return i, line[i:], nil
}

func parseKeyValue(s string) (string, string, error) {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return "", "", fmt.Errorf("expected key: value, got %q", s)
	}
	key := strings.TrimSpace(s[:colon])
	rest := s[colon+1:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", "", fmt.Errorf("expected space after ':' in %q", s)
	}
	val, err := parseScalar(strings.TrimLeft(rest, " \t"))
	if err != nil {
		return "", "", fmt.Errorf("key %q: %w", key, err)
	}
	return key, val, nil
}

func parseScalar(s string) (string, error) {
	if s == "" || s[0] == '#' {
		return "", nil
	}
	if s[0] == '"' {
		val, tail, err := parseDoubleQuoted(s)
		if err != nil {
			return "", err
		}
		tail = strings.TrimSpace(tail)
		if tail != "" && tail[0] != '#' {
			return "", fmt.Errorf("unexpected trailing characters %q after quoted value", tail)
		}
		return val, nil
	}
	if s[0] == '\'' {
		val, tail, err := parseSingleQuoted(s)
		if err != nil {
			return "", err
		}
		tail = strings.TrimSpace(tail)
		if tail != "" && tail[0] != '#' {
			return "", fmt.Errorf("unexpected trailing characters %q after quoted value", tail)
		}
		return val, nil
	}
	// Plain scalar: strip inline comment preceded by whitespace.
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			s = s[:i]
			break
		}
	}
	return strings.TrimRight(s, " \t"), nil
}

func parseDoubleQuoted(s string) (string, string, error) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '"' {
			return b.String(), s[i+1:], nil
		}
		if c == '\\' {
			if i+1 >= len(s) {
				return "", "", fmt.Errorf("unterminated escape sequence")
			}
			i++
			switch s[i] {
			case '"', '\\', '/':
				b.WriteByte(s[i])
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '0':
				b.WriteByte(0)
			case 'u':
				if i+4 >= len(s) {
					return "", "", fmt.Errorf("invalid \\u escape")
				}
				v, err := strconv.ParseUint(s[i+1:i+5], 16, 32)
				if err != nil || !utf8.ValidRune(rune(v)) {
					return "", "", fmt.Errorf("invalid \\u escape %q", s[i+1:i+5])
				}
				b.WriteRune(rune(v))
				i += 4
			default:
				return "", "", fmt.Errorf("unknown escape \\%c", s[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return "", "", fmt.Errorf("unterminated double-quoted string")
}

func parseSingleQuoted(s string) (string, string, error) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), s[i+1:], nil
		}
		b.WriteByte(s[i])
	}
	return "", "", fmt.Errorf("unterminated single-quoted string")
}

func parseFlowMapping(s string) ([][2]string, error) {
	if !strings.HasPrefix(s, "{") {
		return nil, fmt.Errorf("expected '{'")
	}
	// Find matching '}' outside quotes.
	closeIdx := -1
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			_, tail, err := parseDoubleQuoted(s[i:])
			if err != nil {
				return nil, err
			}
			i = len(s) - len(tail) - 1
		case '\'':
			_, tail, err := parseSingleQuoted(s[i:])
			if err != nil {
				return nil, err
			}
			i = len(s) - len(tail) - 1
		case '}':
			closeIdx = i
		}
		if closeIdx >= 0 {
			break
		}
	}
	if closeIdx < 0 {
		return nil, fmt.Errorf("unterminated flow mapping '{'")
	}
	after := strings.TrimSpace(s[closeIdx+1:])
	if after != "" && !strings.HasPrefix(after, "#") {
		return nil, fmt.Errorf("unexpected trailing text %q after '}'", after)
	}

	inner := strings.TrimSpace(s[1:closeIdx])
	if inner == "" {
		return nil, nil
	}
	var pairs [][2]string
	for len(inner) > 0 {
		// Split at the next top-level comma.
		comma := -1
		for i := 0; i < len(inner); i++ {
			switch inner[i] {
			case '"':
				_, tail, err := parseDoubleQuoted(inner[i:])
				if err != nil {
					return nil, err
				}
				i = len(inner) - len(tail) - 1
			case '\'':
				_, tail, err := parseSingleQuoted(inner[i:])
				if err != nil {
					return nil, err
				}
				i = len(inner) - len(tail) - 1
			case ',':
				comma = i
			}
			if comma >= 0 {
				break
			}
		}
		var seg string
		if comma >= 0 {
			seg = strings.TrimSpace(inner[:comma])
			inner = strings.TrimSpace(inner[comma+1:])
		} else {
			seg = strings.TrimSpace(inner)
			inner = ""
		}
		if seg == "" {
			continue
		}
		k, v, err := parseKeyValue(seg)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, [2]string{k, v})
	}
	return pairs, nil
}
