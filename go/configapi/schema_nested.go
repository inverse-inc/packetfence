package configapi

import (
	"strconv"
	"strings"
)

// The nested fields: HTML::FormHandler::Field::Compound (Field.Fields, an
// object of sub-fields) and HTML::FormHandler::Field::Repeatable
// (Field.Contains, a list of one field). A pfappserver compound type is a
// compound with an inflate_default_method (Field.Inflate) and a
// deflate_value_method (Field.Deflate). The errors of the sub-fields are
// named by their HTML::FormHandler id: <field>.<sub-field>, <field>.<index>.

// validate is validate_field: the value of the field, and whether the form
// value has it. The errors are added under path.
func (f *Field) validate(raw any, exists bool, path string, errs *errorList) (any, bool) {
	switch {
	case f.Contains != nil:
		return f.validateRepeatable(raw, path, errs)
	case f.Fields != nil:
		if !exists {
			if f.Required {
				errs.add(path, f.requiredMessage())
				return nil, false
			}

			// _result_from_fields: the defaults of the field or of its
			// sub-fields, as is
			if d := f.missingDefault(); d != nil {
				return d, true
			}

			return nil, false
		}

		return f.validateCompound(raw, path, errs)
	case f.isSelect() && f.Multiple:
		return f.validateMultiple(raw, path, errs)
	}

	return f.validateScalar(raw, exists, path, errs)
}

// validateCompound validates the input of a Compound: an object of the
// sub-fields with an input, null without a value. The value is checked
// (Check) and deflated (Deflate), the Actions run on a deflated string.
func (f *Field) validateCompound(raw any, path string, errs *errorList) (any, bool) {
	in, isObject := raw.(map[string]any)
	if s, isString := raw.(string); isString && f.FromStored != nil {
		// a stored value, the merged item of a PATCH
		in, isObject = f.FromStored(s)
	}

	if !hasSomeValue(raw) || (isObject && !hasSomeValue(in)) {
		if f.Required {
			errs.add(path, f.requiredMessage())
		}

		return nil, true
	}

	if !isObject {
		// Perl dies (a 500): HTML::FormHandler has no result for it
		errs.add(path, "Value must be an object")
		return nil, true
	}

	before := errs.count()
	value := map[string]any{}
	for i := range f.Fields {
		sub := &f.Fields[i]
		raw, exists := in[sub.Name]
		if v, set := sub.validate(raw, exists, path+"."+sub.Name, errs); set {
			value[sub.Name] = v
		}
	}

	if errs.count() > before {
		if f.Check != nil {
			// the validate method of HTML::FormHandler runs on the value
			// of the sub-fields, with the ones in error
			f.Check(withInputs(value, in, f.Fields), errs.under(path))
		}

		return nil, true
	}

	return f.finishNested(value, path, errs), true
}

// missingDefault is the value of a Compound missing from the input: the
// defaults of its sub-fields, nil without any. Its own default is not used:
// Perl writes the hash of a default_method as HASH(0x...).
func (f *Field) missingDefault() map[string]any {
	var defaults map[string]any
	for _, sub := range f.Fields {
		if sub.Defaulted && sub.Default != nil {
			if defaults == nil {
				defaults = map[string]any{}
			}

			defaults[sub.Name] = *sub.Default
		}
	}

	if defaults == nil {
		return nil
	}

	return defaults
}

// withInputs adds to the value of a Compound the trimmed string input of the
// sub-fields without a value: an invalid option keeps its value in
// HTML::FormHandler
func withInputs(value map[string]any, in map[string]any, fields []Field) map[string]any {
	all := make(map[string]any, len(fields))
	for _, sub := range fields {
		if v := value[sub.Name]; v != nil {
			all[sub.Name] = v
		} else if s, ok := in[sub.Name].(string); ok && strings.TrimSpace(s) != "" {
			all[sub.Name] = strings.TrimSpace(s)
		} else if v, ok := in[sub.Name]; ok && hasSomeValue(v) {
			// a list or an object, as sent
			all[sub.Name] = v
		}
	}

	return all
}

// validateRepeatable validates the input of a Repeatable: a list of the
// values of its elements. An input that is not a list has no element, a
// null element is skipped (not indexed), an element without a value is
// dropped. It always has a value: the empty list without an element.
func (f *Field) validateRepeatable(raw any, path string, errs *errorList) (any, bool) {
	var elements []any
	switch raw := raw.(type) {
	case []any:
		elements = raw
	case []string:
		// a stored item, the merged item of a PATCH
		for _, e := range raw {
			elements = append(elements, e)
		}
	}

	if f.Required && !hasSomeValue(elements) {
		errs.add(path, f.requiredMessage())
		return nil, true
	}

	before := errs.count()
	values := []any{}
	index := 0
	for _, e := range elements {
		if e == nil {
			continue
		}

		element := *f.Contains
		element.Name = strconv.Itoa(index)
		elementPath := path + "." + element.Name
		index++
		if v, set := element.validate(e, true, elementPath, errs); set && v != nil {
			values = append(values, v)
		}
	}

	if errs.count() > before {
		return nil, true
	}

	return f.finishNested(values, path, errs), true
}

// finishNested runs the validate method of a nested field (Check) on its
// value, then deflates it, then runs the Actions on a deflated string
func (f *Field) finishNested(value any, path string, errs *errorList) any {
	before := errs.count()
	if f.Check != nil {
		f.Check(value, errs.under(path))
		if errs.count() > before {
			return nil
		}
	}

	if f.Deflate != nil {
		value = f.Deflate(value)
	}

	if s, isString := value.(string); isString && s != "" {
		for _, action := range f.Actions {
			nv, msg := action(s)
			if msg != "" {
				errs.add(path, msg)
				continue
			}

			s = nv
		}

		value = s
	}

	return value
}

// format is the form value of a stored value v, with the integers as
// numbers when ints (ensure_integer_fields: the fields of the form and the
// sub-fields of its compounds)
func (f *Field) format(v any, ints bool) any {
	switch {
	case f.Contains != nil:
		if f.Inflate != nil && v != nil {
			v = f.Inflate(v)
		}

		var stored []any
		switch v := v.(type) {
		case nil:
			return nil
		case string:
			if v != "" {
				stored = []any{v}
			}
		case []string:
			for _, e := range v {
				stored = append(stored, e)
			}
		case []any:
			stored = v
		}

		out := []any{}
		for _, e := range stored {
			if s, isString := e.(string); isString && s == "" {
				continue
			}

			out = append(out, f.Contains.format(e, false))
		}

		return out
	case f.Fields != nil:
		if v == nil && !f.Defaulted {
			// not stored and without a default_method (an undef default is
			// inflated): the defaults of its sub-fields, as is
			if d := f.missingDefault(); d != nil {
				return d
			}

			return nil
		}

		if f.Inflate != nil {
			v = f.Inflate(v)
		}

		stored, ok := v.(map[string]any)
		if !ok {
			return nil
		}

		out := make(map[string]any, len(f.Fields))
		for i := range f.Fields {
			sub := &f.Fields[i]
			sv, set := stored[sub.Name]
			switch {
			case set:
			case sub.Defaulted && sub.StaticDefault != nil:
				// a hash default: as is, its numbers are numbers
				d := make(map[string]any, len(sub.StaticDefault))
				for k, v := range sub.StaticDefault {
					d[k] = v
				}

				out[sub.Name] = d
				continue
			case sub.Defaulted && sub.Default != nil:
				sv = *sub.Default
			case sub.Fields == nil && sub.Contains == nil:
				// a missing value without a default is undef
				out[sub.Name] = nil
				continue
			}

			out[sub.Name] = sub.format(sv, ints)
		}

		return out
	}

	return f.formatScalar(v, ints)
}

// meta is field_meta: the OPTIONS meta of the field, with the placeholder and
// the default its parent gives it (a parent sets those of its sub-fields)
func (f *Field) meta(placeholder, def any) map[string]any {
	if d := f.metaDefault(); d != nil {
		def = d
	}

	m := map[string]any{
		"type":        f.Type,
		"required":    f.Required,
		"placeholder": placeholder,
		"default":     def,
		"implied":     nil,
	}

	if m["placeholder"] == nil && f.Placeholder != nil {
		m["placeholder"] = *f.Placeholder
	}

	switch {
	case f.Contains != nil:
		// field_meta_array_items: the element without defaults
		m["type"] = "array"
		m["default"] = []any{}
		m["item"] = f.Contains.meta(nil, nil)
		return m
	case f.Fields != nil:
		m["type"] = "object"
		placeholders, _ := m["placeholder"].(map[string]any)
		defaults, _ := m["default"].(map[string]any)
		properties := make(map[string]any, len(f.Fields))
		for i := range f.Fields {
			sub := &f.Fields[i]
			properties[sub.Name] = sub.meta(placeholders[sub.Name], defaults[sub.Name])
		}

		m["properties"] = properties
		return m
	}

	f.scalarMeta(m)
	return m
}

// hasSomeValue is HTML::FormHandler::Field::has_some_value: a defined
// scalar with a non-space character, or a list or object with one
func hasSomeValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case string:
		return hasSomeValueRe.MatchString(v)
	case []any:
		for _, e := range v {
			if hasSomeValue(e) {
				return true
			}
		}

		return false
	case []string:
		for _, e := range v {
			if hasSomeValue(e) {
				return true
			}
		}

		return false
	case map[string]any:
		for _, e := range v {
			if hasSomeValue(e) {
				return true
			}
		}

		return false
	}

	return true
}

// With is the field with the attributes set by set: the attributes of the
// form on a field built by a constructor (DurationField(...).With(...))
func (f Field) With(set func(f *Field)) Field {
	set(&f)
	return f
}

// fieldPtr is a pointer to a copy of f: the Contains of a Repeatable built by
// a constructor
func fieldPtr(f Field) *Field {
	return &f
}
