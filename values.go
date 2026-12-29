package scopus

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The Scopus JSON is loosely typed: the same field can be a string, a number,
// an object or a list of objects. These helpers read decoded JSON
// (map[string]any with json.Number) defensively, the same way the Laravel
// package does with data_get.

// path walks nested objects. A numeric segment indexes a list.
func path(value any, keys ...string) any {
	for _, key := range keys {
		switch v := value.(type) {
		case map[string]any:
			value = v[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(v) {
				return nil
			}
			value = v[i]
		default:
			return nil
		}
	}
	return value
}

// firstNonNil mirrors PHP's ?? chain.
func firstNonNil(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func asMap(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

// scalarString converts a JSON scalar to text. Objects, lists and null are
// not scalars.
func scalarString(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case bool:
		if v {
			return "1", true
		}
		return "", true
	default:
		return "", false
	}
}

// text returns the trimmed text of a scalar, or "" when absent.
func text(value any) string {
	s, ok := scalarString(value)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func orText(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// nonNegativeInt reads counts such as "1,234". Anything that is not a number
// becomes 0 and negative numbers are clamped to 0.
func nonNegativeInt(value any) int {
	var s string
	switch v := value.(type) {
	case string:
		s = strings.ReplaceAll(v, ",", "")
	case json.Number:
		s = v.String()
	case float64:
		s = strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return 0
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	if f >= math.MaxInt32 {
		return math.MaxInt32
	}
	return int(f)
}

// optionalNonNegativeInt returns nil when the value is absent.
func optionalNonNegativeInt(value any) *int {
	if value == nil {
		return nil
	}
	if s, ok := value.(string); ok && s == "" {
		return nil
	}
	n := nonNegativeInt(value)
	return &n
}

// identifier reads ISBN/ISSN values given as a string, an object with "$" or
// "@value", or a list of those.
func identifier(value any) string {
	if list, ok := value.([]any); ok {
		if len(list) == 0 {
			return ""
		}
		value = list[0]
	}
	if m, ok := value.(map[string]any); ok {
		value = firstNonNil(m["$"], m["@value"])
	}
	return text(value)
}

var doiPrefix = regexp.MustCompile(`(?i)^(?:https?://(?:dx\.)?doi\.org/|doi:\s*)`)

// doi normalizes a DOI to its lowercase bare form, or "" when the value is
// not a DOI.
func doi(value any) string {
	s := text(value)
	if s == "" {
		return ""
	}
	s = strings.ToLower(doiPrefix.ReplaceAllString(s, ""))
	if !strings.HasPrefix(s, "10.") {
		return ""
	}
	return s
}

var scopusIDPrefix = regexp.MustCompile(`(?i)^SCOPUS_ID:`)

func scopusID(value any) string {
	s := text(value)
	if s == "" {
		return ""
	}
	return scopusIDPrefix.ReplaceAllString(s, "")
}

var (
	digitRun = regexp.MustCompile(`\d+`)
	yearForm = regexp.MustCompile(`^(?:1[89]|20)\d{2}$`)
)

// year takes the first standalone four-digit year (1800 to 2099) from a
// scalar value, or 0.
func year(value any) int {
	s, ok := scalarString(value)
	if !ok {
		return 0
	}
	for _, run := range digitRun.FindAllString(s, -1) {
		if yearForm.MatchString(run) {
			y, _ := strconv.Atoi(run)
			return y
		}
	}
	return 0
}
