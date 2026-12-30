package configapi

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/inverse-inc/packetfence/go/config/pfcrypt"
	"github.com/inverse-inc/packetfence/go/configstore"
)

// Action is a field validation action, run on the trimmed value: it returns
// the new value or an error message. Every action runs, as in
// HTML::FormHandler: the errors add up.
type Action func(value string) (string, string)

// Field is a field of a Schema, a port of the HTML::FormHandler field
// attributes used by the Perl config forms
type Field struct {
	Name string
	// Label is in the required message, see label()
	Label string
	// Type is the OPTIONS type: "string", "integer"
	Type     string
	Required bool
	// RequiredMessage replaces "<Label> field is required"
	RequiredMessage string
	// RequiredWhen is required_when: the field is required when it returns
	// true. fif is the input of another field as HTML::FormHandler fif
	// gives it (match_when): "" when missing or null. The OPTIONS required
	// is still Required.
	RequiredWhen func(fif func(name string) string) bool
	// Integer marks the Integer/PosInteger fields: an int in the output
	Integer bool
	// MinValue is the OPTIONS min_value
	MinValue *int
	// Placeholder is the static OPTIONS placeholder (element_attr
	// placeholder, defaults tag), used when no value is inherited
	Placeholder *string
	// Pattern is the OPTIONS pattern (option_pattern tag)
	Pattern map[string]string
	// Checkbox is a checkbox field: missing from the request, it is "0"
	// (input_without_param)
	Checkbox bool
	// Path is a pfappserver Path field: its value is in the create and
	// update responses (additional_create_out, update_response)
	Path bool
	// InputWithoutParam is the value of a Checkbox missing from the request
	// when it is not "0" (input_without_param => 'disabled')
	InputWithoutParam *string
	// Toggle makes a pfappserver Toggle field: a value is On when it is
	// enabled (isenabled), Off otherwise
	Toggle *ToggleValues
	// Options makes a Select field (HTML::FormHandler::Field::Select, not
	// multiple): the value must be one of them, a missing value is undef
	// (input_without_param ''). OPTIONS lists them in allowed.
	Options func() []Option
	// Lookup makes a Select whose options are looked up: the error of a
	// value, "" when it is an option (a FingerbankSelect)
	Lookup func(value string) string
	// Multiple makes the Select a multiple one: a list of options, see
	// validateMultiple. OPTIONS lists them in the allowed of its item.
	Multiple bool
	// RangeStart and RangeEnd are range_start and range_end: a numeric
	// check of the value after the actions (test_ranges)
	RangeStart, RangeEnd *int
	// Suggested makes the Select a pfappserver SelectSuggested: any value is
	// accepted, the options are suggestions
	Suggested bool
	// Disabled is the disabled attribute, set by the form when it is built
	// (update_fields): true leaves the field out of the validation and of
	// the value, its stored value is kept
	Disabled func() bool
	// NoOptionValidation is no_option_validation: any value is accepted, its
	// Actions check it
	NoOptionValidation bool
	// NumericOptions gives the values of the options as numbers in the
	// OPTIONS (the options of an IntRange)
	NumericOptions bool
	// AllowedLookup is the OPTIONS allowed_lookup of the field (the
	// allowed_lookup tag): where the UI searches its values
	AllowedLookup map[string]any
	// AllowCustom is the OPTIONS allow_custom of a field with an
	// AllowedLookup (the allow_custom tag): the UI accepts other values
	AllowCustom bool
	// Fields makes a Compound (HTML::FormHandler::Field::Compound): an object
	// of these sub-fields, see schema_nested.go
	Fields []Field
	// Contains makes a Repeatable (HTML::FormHandler::Field::Repeatable): a
	// list of this field (its name is the index)
	Contains *Field
	// Inflate is the inflate_default_method of a Compound: the object of a
	// stored value (Format, and the OPTIONS default). On a Repeatable it
	// gives the list of a stored value, on a Text the form value of a stored
	// string.
	Inflate func(stored any) any
	// FromStored reads a stored value given as the input of a Compound (the
	// merged item of a PATCH): its object, false when it is not one
	FromStored func(stored string) (map[string]any, bool)
	// Deflate is the deflate_value_method of a Compound, a Repeatable or a
	// Text: the stored value of its validated value
	Deflate func(value any) any
	// Accessor is the accessor of the field: the parameter of its value in
	// the stored items, Name when empty. Its input and its value in the
	// formatted items are still Name.
	Accessor string
	// Check is the validate method of a Compound or a Repeatable, on its
	// value before Deflate: addError adds an error to the field (field "")
	// or to one of its sub-fields ("regex", "actions.0.api_parameters")
	Check func(value any, addError func(field, message string))
	// Upload makes a pfappserver PathUpload field, see Upload
	Upload *Upload
	// TakesList makes a Text that also takes a list of values, trimmed (the
	// value of a SourceRuleAction)
	TakesList bool
	// Nested makes an HTML::FormHandler::Field::Nested: a Text that takes an
	// object as is
	Nested bool
	// Obfuscated makes a pfappserver ObfuscatedText field: the value is
	// encrypted in the file (pf_encrypt), decrypted in the items
	Obfuscated bool
	// FormatOnly fields are in the items but are not validated nor in the
	// OPTIONS (inactive fields made active for cleanup_item)
	FormatOnly bool
	// ValidateOnly fields are validated and in the OPTIONS but not in the
	// items (a cleanup_item that deletes them)
	ValidateOnly bool
	// Defaulted fields have a default_method: WithDefaults sets their Default
	Defaulted bool
	// Default is the stored default value: Format uses it when the item has
	// no value, inflated it is the OPTIONS default. nil is undef.
	Default *string
	// DefaultNumber marks a Default that is a Perl number (default => 514):
	// the OPTIONS default is a JSON number
	DefaultNumber bool
	// StaticDefault is the static default of a Compound (default => {...}):
	// the OPTIONS default as is, not inflated. Default is its stored value.
	StaticDefault map[string]any
	Actions       []Action
}

// Option is an option of a Select field
type Option struct {
	Value, Label string
	// Extra are more keys of the option in the OPTIONS allowed (sibling,
	// siblings)
	Extra map[string]any
	// Group makes the option a group of these options, Label is its name
	Group []Option
}

// StaticOptions are the Options of a Select field with a fixed list
func StaticOptions(options ...Option) func() []Option {
	return func() []Option { return options }
}

// selectEntities is encode_entities for the ASCII characters it encodes
var selectEntities = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")

// validOption is the check of HTML::FormHandler::Field::Select: the error
// message when value is not one of the options
func (f *Field) validOption(value string) string {
	if f.Lookup != nil {
		return f.Lookup(value)
	}

	if hasOption(f.Options(), value) {
		return ""
	}

	return "'" + selectEntities.Replace(value) + "' is not a valid value"
}

// hasOption is an option of the options or of their groups
func hasOption(options []Option, value string) bool {
	for _, o := range options {
		if o.Group != nil && hasOption(o.Group, value) || o.Group == nil && o.Value == value {
			return true
		}
	}

	return false
}

// allowedMeta is map_options: the label is the text, the empty option of
// a required field is dropped, a group is its name and its options
func (f *Field) allowedMeta(options []Option) []map[string]any {
	allowed := []map[string]any{}
	for _, o := range options {
		if o.Group != nil {
			allowed = append(allowed, map[string]any{"group": o.Label, "options": f.allowedMeta(o.Group)})
			continue
		}

		if o.Value == "" && f.Required {
			continue
		}

		var value any = o.Value
		if f.NumericOptions {
			if n, err := strconv.ParseFloat(o.Value, 64); err == nil {
				value = n
			}
		}

		entry := map[string]any{"text": o.Label, "value": value}
		for k, v := range o.Extra {
			entry[k] = v
		}

		allowed = append(allowed, entry)
	}

	return allowed
}

// isSelect is a Select field: with Options or a Lookup
func (f *Field) isSelect() bool {
	return f.Options != nil || f.Lookup != nil
}

// ToggleValues are the values of a Toggle field
type ToggleValues struct {
	On, Off string
	// Numeric values (checkbox_value => 1) are numbers in the items and
	// the OPTIONS, their text a string
	Numeric bool
}

// output is an inflated value in the items and the OPTIONS
func (t *ToggleValues) output(v string) any {
	if t.Numeric {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	}

	return v
}

// EnabledDisabled are the values of the Toggle fields of most forms
var EnabledDisabled = &ToggleValues{On: "enabled", Off: "disabled"}

func (f *Field) requiredMessage() string {
	if f.RequiredMessage != "" {
		return f.RequiredMessage
	}

	return f.label() + " field is required"
}

// label is the label of the field, by default the one of HTML::FormHandler
// (build_label): the name with spaces for the underscores, capitalized
func (f *Field) label() string {
	if f.Label != "" {
		return f.Label
	}

	label := strings.ReplaceAll(f.Name, "_", " ")
	if label == "" {
		return label
	}

	return strings.ToUpper(label[:1]) + label[1:]
}

// FieldError is an error of the validation of a field
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Schema describes the items of a config resource: how a request is
// validated (Validate), how a stored item is returned (Format) and the OPTIONS
// meta (Meta). It is the port of the pfappserver config form of the resource.
type Schema struct {
	Fields []Field
	// CrossValidate checks the fields together, the validate method of the
	// Perl form, run after the fields on their values
	CrossValidate func(value configstore.Item, addError func(field, message string))
}

// errorList collects the errors by field, in the order of the fields
type errorList struct {
	order    []string
	messages map[string][]string
	n        int
}

// count is the number of messages
func (e *errorList) count() int {
	return e.n
}

func (e *errorList) add(field, message string) {
	if e.messages == nil {
		e.messages = map[string][]string{}
	}

	if _, ok := e.messages[field]; !ok {
		e.order = append(e.order, field)
	}

	e.messages[field] = append(e.messages[field], message)
	e.n++
}

// list is pfappserver::Base::Form::field_errors: the messages of a field
// joined with a space
// under is an addError of the field at path: field "" is the field itself,
// another one is one of its sub-fields
func (e *errorList) under(path string) func(field, message string) {
	return func(field, message string) {
		if field != "" {
			field = path + "." + field
		} else {
			field = path
		}

		e.add(field, message)
	}
}

func (e *errorList) list() []FieldError {
	out := make([]FieldError, 0, len(e.order))
	for _, f := range e.order {
		out = append(out, FieldError{Field: f, Message: strings.Join(e.messages[f], " ")})
	}

	return out
}

var hasSomeValueRe = regexp.MustCompile(`\S`)

// inputKind classifies a decoded JSON input
type inputKind int

const (
	inputUndef inputKind = iota
	inputScalar
	inputMultiple
)

// toInput is the Perl view of a decoded JSON value: undef (has_some_value
// false), a scalar string or a multiple value
func toInput(v any) (string, inputKind) {
	switch v := v.(type) {
	case nil:
		return "", inputUndef
	case string:
		if !hasSomeValueRe.MatchString(v) {
			return v, inputUndef
		}

		return v, inputScalar
	case bool:
		if v {
			return "1", inputScalar
		}

		return "0", inputScalar
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), inputScalar
	case json.Number:
		return v.String(), inputScalar
	case int:
		return strconv.Itoa(v), inputScalar
	case int64:
		return strconv.FormatInt(v, 10), inputScalar
	default:
		return "", inputMultiple
	}
}

// WithDefaults returns a copy of the schema with the defaults of its
// Defaulted fields set from defaults (the values of the default_method)
func (s *Schema) WithDefaults(defaults configstore.Item) *Schema {
	out := *s
	out.Fields = make([]Field, len(s.Fields))
	copy(out.Fields, s.Fields)
	for i := range out.Fields {
		f := &out.Fields[i]
		if !f.Defaulted {
			continue
		}

		f.Default = nil
		switch v := defaults[f.Name].(type) {
		case string:
			f.Default = &v
		case []string:
			joined := strings.Join(v, "\n")
			f.Default = &joined
		}
	}

	return &out
}

// Validate validates the params of a request, HTML::FormHandler process with
// posted => 1.
// The value holds the fields with an input: nil for an empty one, so the
// parameter is deleted. A field missing from params is not in the value,
// except a Checkbox ("0") and a Toggle (nil).
func (s *Schema) Validate(params map[string]any) (configstore.Item, []FieldError) {
	value := configstore.Item{}
	var errs errorList
	for i := range s.Fields {
		f := &s.Fields[i]
		if f.FormatOnly || f.Disabled != nil && f.Disabled() {
			continue
		}

		if !f.Required && f.RequiredWhen != nil && f.RequiredWhen(func(name string) string {
			v, kind := toInput(params[name])
			if kind == inputMultiple {
				return ""
			}

			return v
		}) {
			required := *f
			required.Required = true
			f = &required
		}

		raw, exists := params[f.Name]
		if !exists && f.Accessor != "" {
			// a stored item (bulk_update merges it with the request): the
			// value under the accessor, inflated
			if raw, exists = params[f.Accessor]; exists && f.Inflate != nil {
				raw = f.Inflate(raw)
			}
		}

		if f.Upload != nil {
			if v, set := f.validateUpload(raw, exists, params["id"], &errs); set {
				value[f.Name] = v
			}

			continue
		}

		if v, set := f.validate(raw, exists, f.Name, &errs); set {
			value[f.key()] = v
		}
	}

	if s.CrossValidate != nil {
		s.CrossValidate(value, errs.add)
	}

	if len(errs.order) > 0 {
		return nil, errs.list()
	}

	return value, nil
}

// validateList validates a list given to a TakesList field: its values
// trimmed, the actions are not run on it (Perl runs them on the reference)
func (f *Field) validateList(list []any, path string, errs *errorList) (any, bool) {
	values := []string{}
	for _, e := range list {
		s, kind := toInput(e)
		if kind == inputMultiple {
			errs.add(path, "Field must contain a single value")
			return nil, true
		}

		values = append(values, strings.TrimSpace(s))
	}

	if !hasSomeValue(list) {
		if f.Required {
			errs.add(path, f.requiredMessage())
		}

		return nil, true
	}

	return values, true
}

// validateScalar validates the input of a field with a single value
func (f *Field) validateScalar(raw any, exists bool, path string, errs *errorList) (any, bool) {
	if !exists && f.Checkbox {
		raw, exists = "0", true
		if f.InputWithoutParam != nil {
			raw = *f.InputWithoutParam
		}
	}

	// pfappserver::Form::Field::Toggle has an undef input_without_param:
	// a Toggle missing from the request is undef, its parameter is
	// deleted (a PUT removes it, a PATCH sends the merged item)
	if !exists && f.Toggle != nil {
		raw, exists = nil, true
	}

	// the input_without_param of a Select is ''
	if !exists && f.isSelect() {
		raw, exists = "", true
	}

	if m, isObject := raw.(map[string]any); isObject && f.Nested {
		return m, true
	}

	if list, isList := raw.([]any); isList && f.TakesList {
		return f.validateList(list, path, errs)
	}

	input, kind := "", inputUndef
	if exists {
		input, kind = toInput(raw)
	}

	if f.Required && kind == inputUndef {
		errs.add(path, f.requiredMessage())
		return nil, exists
	}

	if !exists {
		return nil, false
	}

	if kind == inputUndef {
		return nil, true
	}

	if kind == inputMultiple {
		if f.isSelect() {
			errs.add(path, "This field does not take multiple values")
			return nil, true
		}

		// Perl also runs the actions on the array ref, only this error is kept
		errs.add(path, "Field must contain a single value")
		return nil, true
	}

	v := strings.TrimSpace(input)
	failed := false
	// the options are checked before the actions (_inner_validate_field),
	// their errors add up
	if f.isSelect() && !f.Suggested && !f.NoOptionValidation {
		if msg := f.validOption(v); msg != "" {
			errs.add(path, msg)
		}
	}

	for _, action := range f.Actions {
		nv, msg := action(v)
		if msg != "" {
			errs.add(path, msg)
			failed = true
			continue
		}

		v = nv
	}

	if !failed && !f.isSelect() {
		if msg := f.rangeError(v); msg != "" {
			errs.add(path, msg)
		}
	}

	// with an error of the actions or of the options the value is kept:
	// the validate method of the form sees it (ex: a port both out of
	// range and taken, a security event to close that is not one)
	if f.Toggle != nil {
		v = f.Toggle.inflate(v)
	}

	if f.Obfuscated && v != "" {
		// an encrypted value is kept as is, as pf_encrypt
		enc, err := pfcrypt.PfEncrypt([]byte(v))
		if err != nil {
			errs.add(path, "Unable to encrypt the value")
			return nil, true
		}

		v = enc
	}

	if f.Deflate != nil {
		if d, isString := f.Deflate(v).(string); isString {
			v = d
		}
	}

	return v, true
}

// key is the parameter of the value of the field in the items
func (f *Field) key() string {
	if f.Accessor != "" {
		return f.Accessor
	}

	return f.Name
}

var looksLikeNumberRe = regexp.MustCompile(`^\s*[-+]?(\d+\.?\d*([eE][-+]?\d+)?|\.\d+([eE][-+]?\d+)?)\s*$`)

// Format is cleanup_item: the form value of a stored item (process with
// init_object), every field is present, null when not set. A missing value
// is the default of a Defaulted field. The integer fields are numbers, the
// Toggle and Duration values are inflated.
func (s *Schema) Format(item configstore.Item) map[string]any {
	out := make(map[string]any, len(s.Fields)+3)
	for i := range s.Fields {
		f := &s.Fields[i]
		if f.ValidateOnly {
			continue
		}

		v, ok := item[f.key()]
		if f.Accessor != "" {
			// the form value has the name (cleanup_item), the item the
			// accessor
			out[f.Name] = f.format(v, true)
			continue
		}

		if f.isSelect() && f.Multiple {
			if v == nil {
				if d := f.multipleDefault(); d != nil {
					out[f.Name] = d
					continue
				}
			}

			out[f.Name] = formatMultiple(v)
			continue
		}

		if f.Upload != nil {
			// writeonly
			out[f.Name] = nil
			continue
		}

		if !ok {
			if !f.Defaulted {
				// a Compound has the defaults of its sub-fields
				out[f.Name] = nil
				if f.Fields != nil {
					out[f.Name] = f.format(nil, true)
				}

				continue
			}

			if f.Default == nil {
				v = nil
			} else {
				v = *f.Default
				// the default of the form, a number as is
				if f.DefaultNumber && f.Toggle == nil && !f.Integer {
					if n, err := strconv.ParseFloat(*f.Default, 64); err == nil {
						out[f.Name] = n
						continue
					}
				}
			}
		}

		out[f.Name] = f.format(v, true)
	}

	return out
}

// formatScalar is the form value of a stored single value: a Toggle
// inflated, an obfuscated value decrypted, an integer a number when ints
func (f *Field) formatScalar(v any, ints bool) any {
	if f.Toggle != nil {
		// a missing value with an undef default is inflated too
		str, _ := v.(string)
		return f.Toggle.output(f.Toggle.inflate(str))
	}

	if v == nil {
		return nil
	}

	if m, isObject := v.(map[string]any); isObject && f.Nested {
		return m
	}

	if s, isString := v.(string); isString && f.Inflate != nil {
		return f.Inflate(s)
	}

	if s, isString := v.(string); isString && f.Obfuscated {
		// pf_decrypt: a plain value as is, undef when it cannot be decrypted
		if plain, err := pfcrypt.PfDecrypt(s); err == nil {
			return string(plain)
		}

		return nil
	}

	if s, isString := v.(string); isString && ints && f.Integer && f.Options == nil && looksLikeNumberRe.MatchString(s) {
		if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return int64(n)
		}
	}

	return v
}

// Meta is the OPTIONS meta of the fields, placeholders are the inherited
// values
func (s *Schema) Meta(placeholders map[string]any, skipID bool) map[string]any {
	meta := make(map[string]any, len(s.Fields))
	for i := range s.Fields {
		f := &s.Fields[i]
		if (skipID && f.Name == "id") || f.FormatOnly {
			continue
		}

		meta[f.Name] = f.meta(placeholders[f.Name], nil)
	}

	return meta
}

// scalarMeta adds the meta of a field with a single value
// (field_extra_meta, the allowed values)
func (f *Field) scalarMeta(m map[string]any) {
	if f.Upload != nil {
		m["type"] = "file"
		m["accept"] = map[string]any{"default": "*/*", "type": "String"}
	}

	if f.Obfuscated {
		// field_placeholder of a field with the password type_attr
		m["placeholder"] = "**************"
	}

	if f.MinValue != nil {
		m["min_value"] = *f.MinValue
	}

	if f.Integer {
		// field_integer_meta: the range of the field
		if f.RangeStart != nil {
			m["min_value"] = *f.RangeStart
		}

		if f.RangeEnd != nil {
			m["max_value"] = *f.RangeEnd
		}
	}

	if f.Pattern != nil {
		m["pattern"] = f.Pattern
	}

	if f.Options != nil {
		// map_options: the label is the text, the empty option of a
		// required field is dropped
		allowed := f.allowedMeta(f.Options())

		if f.Multiple {
			// field_meta_array_items: the default list is the one of the
			// item
			var def any
			if d := f.multipleDefault(); d != nil {
				def = d
			}

			m["type"] = "array"
			m["default"] = []any{}
			m["item"] = map[string]any{
				"type": "string", "required": f.Required, "default": def, "implied": nil, "placeholder": nil,
				"allowed": allowed, "allow_custom": false,
			}
		} else {
			m["allowed"] = allowed
			m["allow_custom"] = f.AllowCustom
		}
	} else if f.AllowedLookup != nil && f.Multiple {
		m["type"] = "array"
		m["default"] = []any{}
		m["item"] = map[string]any{
			"type": "string", "required": f.Required, "default": nil, "implied": nil, "placeholder": nil,
			"allowed_lookup": f.AllowedLookup, "allow_custom": f.AllowCustom,
		}
	} else if f.AllowedLookup != nil {
		m["allowed_lookup"] = f.AllowedLookup
		m["allow_custom"] = f.AllowCustom
	}

	if f.Toggle != nil {
		m["allowed"] = []map[string]any{{"text": f.Toggle.On, "value": f.Toggle.output(f.Toggle.On)}, {"text": f.Toggle.Off, "value": f.Toggle.output(f.Toggle.Off)}}
		m["allow_custom"] = false
	}
}

// metaDefault is field_default: the inflated default of a Defaulted field
func (f *Field) metaDefault() any {
	if !f.Defaulted {
		return nil
	}

	switch {
	case f.StaticDefault != nil:
		return f.StaticDefault
	case f.Fields != nil && f.Inflate != nil:
		var stored any
		if f.Default != nil {
			stored = *f.Default
		}

		return f.Inflate(stored)
	case f.Toggle != nil:
		if f.Default == nil {
			return f.Toggle.output(f.Toggle.Off)
		}

		return f.Toggle.output(f.Toggle.inflate(*f.Default))
	case f.Default == nil:
		return nil
	case f.DefaultNumber:
		if n, err := strconv.ParseFloat(*f.Default, 64); err == nil {
			return n
		}

		return *f.Default
	default:
		return *f.Default
	}
}

// inflate is pfappserver::Form::Field::Toggle::inflate
func (t *ToggleValues) inflate(v string) string {
	if isEnabled(v) {
		return t.On
	}

	return t.Off
}

// Duration fields (pfappserver::Form::Field::Duration, with_time)

var (
	durationRe          = regexp.MustCompile(`([+\-])?(\d+)([smhDWMY])`)
	durationIntervalRe  = regexp.MustCompile(`^[0-9]+$`)
	timeModifierRe      = regexp.MustCompile(`[smhDWMY]`)
	durationUnitOptions = StaticOptions(
		Option{Value: "s", Label: "seconds"}, Option{Value: "m", Label: "minutes"}, Option{Value: "h", Label: "hours"},
		Option{Value: "D", Label: "days"}, Option{Value: "W", Label: "weeks"}, Option{Value: "M", Label: "months"},
		Option{Value: "Y", Label: "years"},
	)
	durationTimeUnitOptions = StaticOptions(
		Option{Value: "s", Label: "seconds"}, Option{Value: "m", Label: "minutes"}, Option{Value: "h", Label: "hours"},
	)
)

// DurationTimeOnly is the with_time_only attribute of a Duration: its unit
// is one of seconds, minutes and hours
func DurationTimeOnly(f *Field) {
	for i := range f.Fields {
		if f.Fields[i].Name == "unit" {
			f.Fields[i].Options = durationTimeUnitOptions
		}
	}
}

// inflateDuration is duration_inflate: {} when the value is not a duration
func inflateDuration(v *string) map[string]any {
	if v == nil {
		return map[string]any{}
	}

	m := durationRe.FindStringSubmatch(*v)
	if m == nil {
		return map[string]any{}
	}

	operator := "add"
	if m[1] == "-" {
		operator = "subtract"
	}

	return map[string]any{"operator": operator, "interval": m[2], "unit": m[3]}
}

// DurationField is a pfappserver::Form::Field::Duration (with_time): an
// {interval, unit} object in the API, "<interval><unit>" in the file. Its
// Actions run on that value (the validate_method of the form).
func DurationField(name string) Field {
	return Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "interval", Type: "integer", Integer: true, MinValue: intPtr(0), Actions: append(PosIntegerActions(), matchAction(durationIntervalRe))},
			{Name: "unit", Type: "string", Options: durationUnitOptions, Actions: []Action{matchAction(timeModifierRe)}},
		},
		Inflate:    func(stored any) any { s, _ := stored.(string); return inflateDuration(&s) },
		FromStored: parseStoredDuration,
		Deflate:    deflateDuration,
	}
}

var storedDurationRe = regexp.MustCompile(`^\s*(\d+)([smhDWMY])\s*$`)

// parseStoredDuration reads a stored "<interval><unit>"
func parseStoredDuration(s string) (map[string]any, bool) {
	m := storedDurationRe.FindStringSubmatch(s)
	if m == nil {
		return nil, false
	}

	return map[string]any{"interval": m[1], "unit": m[2]}, true
}

// deflateDuration is duration_deflate: "<interval><unit>", the false value
// of its condition ("") without both
func deflateDuration(value any) any {
	d, _ := value.(map[string]any)
	interval, _ := d["interval"].(string)
	unit, _ := d["unit"].(string)
	if interval == "" || unit == "" {
		return ""
	}

	return interval + unit
}

// matchAction is the check of a regex of HTML::FormHandler (apply with a
// regex): "<value> does not match"
func matchAction(re *regexp.Regexp) Action {
	return func(v string) (string, string) {
		if !re.MatchString(v) {
			return v, v + " does not match"
		}

		return v, ""
	}
}

// Common actions

var integerRe = regexp.MustCompile(`^-?[0-9]+$`)

// perlNumber is the numeric value of a string in Perl: its numeric prefix
var perlNumberRe = regexp.MustCompile(`^\s*[-+]?(\d+\.?\d*([eE][-+]?\d+)?|\.\d+([eE][-+]?\d+)?)`)

func perlNumber(s string) float64 {
	m := perlNumberRe.FindString(s)
	if m == "" {
		return 0
	}

	n, _ := strconv.ParseFloat(strings.TrimSpace(m), 64)
	return n
}

// IntegerActions are the actions of HTML::FormHandler::Field::Integer
func IntegerActions() []Action {
	return []Action{
		func(v string) (string, string) { return strings.TrimPrefix(v, "+"), "" },
		func(v string) (string, string) {
			if !integerRe.MatchString(v) {
				return v, "Value must be an integer"
			}

			return v, ""
		},
	}
}

// PosIntegerActions are the actions of HTML::FormHandler::Field::PosInteger
func PosIntegerActions() []Action {
	return append(IntegerActions(), func(v string) (string, string) {
		// a value that is not a number fails too: HTML::FormHandler turns
		// the "isn't numeric" warning of the comparison into an error
		if !looksLikeNumberRe.MatchString(v) || perlNumber(v) < 0 {
			return v, "Value must be a positive integer"
		}

		return v, ""
	})
}

// MACAddressActions are the actions of pfappserver::Form::Field::MACAddress
func MACAddressActions() []Action {
	return []Action{
		func(v string) (string, string) {
			if !validMAC(v) {
				return v, "Value must be a MAC address"
			}

			return v, ""
		},
		func(v string) (string, string) { return cleanMAC(v), "" },
	}
}

// IPAddressActions are the actions of pfappserver::Form::Field::IPAddress
func IPAddressActions(accept ...string) []Action {
	return []Action{
		func(v string) (string, string) {
			for _, a := range accept {
				if a == v {
					return v, ""
				}
			}

			if !validIP(v) {
				return v, "Value must be an IPv4 address"
			}

			return v, ""
		},
	}
}

var (
	validIPRe     = regexp.MustCompile(`^(?:\d{1,3}\.){3}\d{1,3}$`)
	nonValidIPRe  = regexp.MustCompile(`^(?:0\.){3}0$`)
	validMACRe    = regexp.MustCompile(`(?i)^[0-9a-f:.\-]+$`)
	validPFMACRe  = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
	cleanedMACRe  = regexp.MustCompile(`^[0-9a-z]{2}:[0-9a-z]{2}:[0-9a-z]{2}:[0-9a-z]{2}:[0-9a-z]{2}:[0-9a-z]{2}$`)
	macGarbageSet = "-.:\t\n\r "
)

// validIP is pf::util::valid_ip
func validIP(ip string) bool {
	return ip != "" && validIPRe.MatchString(ip) && !nonValidIPRe.MatchString(ip)
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

// cleanMAC is pf::util::clean_mac, "0" when not a MAC
func cleanMAC(mac string) string {
	var b strings.Builder
	for i := 0; i < len(mac); i++ {
		if !strings.ContainsRune(macGarbageSet, rune(mac[i])) {
			b.WriteByte(mac[i])
		}
	}

	s := strings.ToLower(b.String())
	// s/([a-f0-9]{2})(?!$)/$1:/g
	var out strings.Builder
	for i := 0; i < len(s); {
		if i+2 < len(s) && isHex(s[i]) && isHex(s[i+1]) {
			out.WriteString(s[i : i+2])
			out.WriteByte(':')
			i += 2
			continue
		}

		out.WriteByte(s[i])
		i++
	}

	if r := out.String(); cleanedMACRe.MatchString(r) {
		return r
	}

	return "0"
}

// validMAC is pf::util::valid_mac
func validMAC(mac string) bool {
	if !validMACRe.MatchString(mac) || validIPRe.MatchString(mac) {
		return false
	}

	mac = cleanMAC(mac)
	if mac == "0" || mac == "" || isNullOrBroadcastMAC(mac) || !validPFMACRe.MatchString(mac) {
		return false
	}

	return true
}

// isNullOrBroadcastMAC is $NON_VALID_MAC_REGEX: 00:00:00:00:00:00 or ff:ff:ff:ff:ff:ff
func isNullOrBroadcastMAC(mac string) bool {
	return mac == "00:00:00:00:00:00" || mac == "ff:ff:ff:ff:ff:ff"
}

func intPtr(i int) *int { return &i }

func strPtr(s string) *string { return &s }

// pathValues are the values of the Path fields in the validated value, null
// without one: the create and update responses give them
// (additional_create_out, update_response)
func (s *Schema) pathValues(value configstore.Item) map[string]any {
	out := map[string]any{}
	for i := range s.Fields {
		if f := &s.Fields[i]; f.Path {
			out[f.Name] = value[f.Name]
		}
	}

	return out
}
