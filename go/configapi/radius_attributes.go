package configapi

import (
	"regexp"
)

// RadiusAttributesField is a Repeatable of
// pfappserver::Form::Field::RadiusAttribute: a list of {type, value} objects
// in the API. An attribute is deflated to "<type> = <value>", a string
// element is a stored line (the merged item of a PATCH: Perl writes it as
// "="). The value is the stored one: "" without an attribute, the line of
// one, the lines of more.
func RadiusAttributesField(name string) Field {
	return Field{
		Name:     name,
		Type:     "array",
		Contains: &radiusAttributeField,
		Deflate:  storedLines,
	}
}

// radiusAttributeField is pfappserver::Form::Field::RadiusAttribute
var radiusAttributeField = Field{
	Type: "object",
	Fields: []Field{
		{Name: "type", Type: "string", Required: true, AllowedLookup: map[string]any{
			"search_path": "/api/v1/radius_attributes",
			"field_name":  "name",
			"value_name":  "name",
		}},
		{Name: "value", Type: "string", Required: true},
	},
	Inflate: func(stored any) any {
		if line, ok := stored.(string); ok {
			return inflateRadiusAttribute(line)
		}

		return stored
	},
	FromStored: func(line string) (map[string]any, bool) { return inflateRadiusAttribute(line), true },
	Deflate: func(value any) any {
		attr, _ := value.(map[string]any)
		typ, _ := attr["type"].(string)
		val, _ := attr["value"].(string)
		return typ + " = " + val
	},
}

// storedLines is the stored value of a list of lines: "" for none, the line
// of one, the lines of more
func storedLines(value any) any {
	elements, _ := value.([]any)
	lines := make([]string, 0, len(elements))
	for _, e := range elements {
		if line, ok := e.(string); ok {
			lines = append(lines, line)
		}
	}

	switch len(lines) {
	case 0:
		return ""
	case 1:
		return lines[0]
	default:
		return lines
	}
}

var radiusAttributeSeparator = regexp.MustCompile(`\s*=\s*`)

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
