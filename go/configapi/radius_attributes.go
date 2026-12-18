package configapi

import (
	"regexp"
	"strconv"
	"strings"
)

// The Repeatable of pfappserver::Form::Field::RadiusAttribute: a compound of
// a required type and a required value, deflated to "<type> = <value>"

// radiusAttributeMeta is the OPTIONS item of a RadiusAttributes field
var radiusAttributeMeta = map[string]any{
	"type": "object", "required": false, "default": nil, "implied": nil, "placeholder": nil,
	"properties": map[string]any{
		"type": map[string]any{
			"type": "string", "required": true, "default": nil, "implied": nil, "placeholder": nil,
			"allow_custom": false,
			"allowed_lookup": map[string]any{
				"search_path": "/api/v1/radius_attributes",
				"field_name":  "name",
				"value_name":  "name",
			},
		},
		"value": map[string]any{
			"type": "string", "required": true, "default": nil, "implied": nil, "placeholder": nil,
		},
	},
}

// validateRadiusAttributes validates the input of a RadiusAttributes field:
// the stored value, "" without an attribute, a line for one, the lines for
// more. Not an array (missing, null, a string, an object), the input has no
// attribute. A string element is a stored "<type> = <value>" line, inflated
// as the form does: the stored item bulk_update merges with the request has
// them (Perl writes them as "="). An element without a type and a value is
// skipped (null, {}, ""), one with only one of them is an error of
// <field>.<index>.<type|value>.
func (f *Field) validateRadiusAttributes(raw any, errs *errorList) (any, bool) {
	var elements []any
	switch raw := raw.(type) {
	case []any:
		elements = raw
	case []string:
		for _, line := range raw {
			elements = append(elements, line)
		}
	}

	lines := []string{}
	ok := true
	for i, element := range elements {
		if line, isLine := element.(string); isLine {
			element = inflateRadiusAttribute(line)
		}

		attr, _ := element.(map[string]any)
		typ, typeKind := toInput(attr["type"])
		val, valueKind := toInput(attr["value"])
		if typeKind != inputScalar && valueKind != inputScalar {
			continue
		}

		prefix := f.Name + "." + strconv.Itoa(i) + "."
		if typeKind != inputScalar {
			errs.add(prefix+"type", "Type field is required")
			ok = false
		}

		if valueKind != inputScalar {
			errs.add(prefix+"value", "Value field is required")
			ok = false
		}

		lines = append(lines, strings.TrimSpace(typ)+" = "+strings.TrimSpace(val))
	}

	switch {
	case !ok:
		return nil, false
	case len(lines) == 0:
		return "", true
	case len(lines) == 1:
		return lines[0], true
	default:
		return lines, true
	}
}

var radiusAttributeSeparator = regexp.MustCompile(`\s*=\s*`)

// formatRadiusAttributes is the inflated value of a stored RadiusAttributes
// field: the {type, value} of each line, value is null without "=". An
// empty line is skipped.
func formatRadiusAttributes(v any) any {
	var lines []string
	switch v := v.(type) {
	case nil:
		return nil
	case string:
		if v != "" {
			lines = []string{v}
		}
	case []string:
		lines = v
	}

	out := []any{}
	for _, line := range lines {
		if line == "" {
			continue
		}

		out = append(out, inflateRadiusAttribute(line))
	}

	return out
}

// inflateRadiusAttribute is the inflate of RadiusAttribute: a stored line as
// {type, value}, split on the first "=", value is null without "="
func inflateRadiusAttribute(line string) map[string]any {
	parts := radiusAttributeSeparator.Split(line, 2)
	attr := map[string]any{"type": parts[0], "value": nil}
	if len(parts) == 2 {
		attr["value"] = parts[1]
	}

	return attr
}

// listifyRadiusAttributes is the cleanupAfterRead of the stores with
// RadiusAttributes fields: their value is a list, empty for ""
func listifyRadiusAttributes(names ...string) func(id string, item map[string]any) {
	return func(id string, item map[string]any) {
		for _, name := range names {
			switch v := item[name].(type) {
			case string:
				if v == "" {
					item[name] = []string{}
				} else {
					item[name] = []string{v}
				}
			}
		}
	}
}
