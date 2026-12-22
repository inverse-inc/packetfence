package configapi

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// validateMultiple validates the input of a multiple Select: a list of
// options, duplicates kept. A scalar is a list of one, no value (missing,
// null, "") an empty list. Only the first invalid value is reported, a null
// element is ”.
func (f *Field) validateMultiple(raw any, path string, errs *errorList) (any, bool) {
	var elements []any
	switch raw := raw.(type) {
	case nil:
	case []any:
		elements = raw
	case []string:
		// a stored item (bulk_update merges it with the request)
		for _, v := range raw {
			elements = append(elements, v)
		}
	case string:
		if hasSomeValueRe.MatchString(raw) {
			elements = []any{raw}
		}
	default:
		elements = []any{raw}
	}

	values := make([]string, 0, len(elements))
	for _, element := range elements {
		v, kind := toInput(element)
		if kind == inputMultiple {
			// Perl gives the address of the reference, HASH(0x...)
			b, _ := json.Marshal(element)
			v = string(b)
		}

		v = strings.TrimSpace(v)
		if msg := f.validOption(v); msg != "" {
			errs.add(path, msg)
			return nil, true
		}

		values = append(values, v)
	}

	if f.Required && len(values) == 0 {
		errs.add(path, f.requiredMessage())
		return nil, true
	}

	if f.Deflate != nil {
		return f.Deflate(values), true
	}

	return values, true
}

// formatMultiple is the form value of a stored multiple Select: a list,
// empty without a value
func formatMultiple(v any) []any {
	out := []any{}
	switch v := v.(type) {
	case string:
		out = append(out, v)
	case []string:
		for _, s := range v {
			out = append(out, s)
		}
	}

	return out
}

// multipleDefault is the default list of a Defaulted multiple Select, its
// Default is the stored form (joined by commas): nil without one
func (f *Field) multipleDefault() []any {
	if !f.Defaulted || f.Default == nil {
		return nil
	}

	out := []any{}
	for _, s := range strings.Split(*f.Default, ",") {
		out = append(out, s)
	}

	return out
}

// rangeError is test_ranges: the error when the value, as a Perl number, is
// out of RangeStart and RangeEnd
func (f *Field) rangeError(v string) string {
	n := perlNumber(v)
	switch {
	case f.RangeStart != nil && f.RangeEnd != nil:
		if n < float64(*f.RangeStart) || n > float64(*f.RangeEnd) {
			return fmt.Sprintf("Value must be between %d and %d", *f.RangeStart, *f.RangeEnd)
		}
	case f.RangeStart != nil:
		if n < float64(*f.RangeStart) {
			return fmt.Sprintf("Value must be greater than or equal to %d", *f.RangeStart)
		}
	case f.RangeEnd != nil:
		if n > float64(*f.RangeEnd) {
			return fmt.Sprintf("Value must be less than or equal to %d", *f.RangeEnd)
		}
	}

	return ""
}

var listSeparator = regexp.MustCompile(`\s*,\s*`)

// splitList is pf::ConfigStore::split_list, split /\s*,\s*/: the trailing
// empty values are dropped, "" is an empty list
func splitList(s string) []string {
	parts := listSeparator.Split(s, -1)
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}

	return parts
}

// expandLists is a cleanupAfterRead calling expand_list: the values of the
// list fields are split
func expandLists(names ...string) func(id string, item map[string]any) {
	return func(id string, item map[string]any) {
		for _, name := range names {
			if v, ok := item[name].(string); ok {
				item[name] = splitList(v)
			}
		}
	}
}

// flattenLists is a cleanupBeforeCommit calling flatten_list: the lists are
// joined with ","
func flattenLists(names ...string) func(id string, item map[string]any) {
	return func(id string, item map[string]any) {
		for _, name := range names {
			switch v := item[name].(type) {
			case []string:
				item[name] = strings.Join(v, ",")
			case []any:
				parts := make([]string, 0, len(v))
				for _, e := range v {
					parts = append(parts, fmt.Sprint(e))
				}
				item[name] = strings.Join(parts, ",")
			}
		}
	}
}
