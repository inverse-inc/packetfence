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
	// Toggle makes a pfappserver Toggle field: a value is On when it is
	// enabled (isenabled), Off otherwise
	Toggle *ToggleValues
	// Duration makes a pfappserver Duration field: an {interval, unit} object
	// in the API, "<interval><unit>" in the file. Its Actions run on that
	// value (a validate_method).
	Duration bool
	// Options makes a Select field (HTML::FormHandler::Field::Select, not
	// multiple): the value must be one of them, a missing value is undef
	// (input_without_param ''). OPTIONS lists them in allowed.
	Options func() []Option
	// Multiple makes the Select a multiple one: a list of options, see
	// validateMultiple. OPTIONS lists them in the allowed of its item.
	Multiple bool
	// RangeStart and RangeEnd are range_start and range_end: a numeric
	// check of the value after the actions (test_ranges)
	RangeStart, RangeEnd *int
	// RadiusAttributes makes a Repeatable of pfappserver RadiusAttribute: a
	// list of {type, value} objects in the API, "<type> = <value>" lines in
	// the file
	RadiusAttributes bool
	// Obfuscated makes a pfappserver ObfuscatedText field: the value is
	// encrypted in the file (pf_encrypt), decrypted in the items
	Obfuscated bool
	// FormatOnly fields are in the items but are not validated nor in the
	// OPTIONS (inactive fields made active for cleanup_item)
	FormatOnly bool
	// Defaulted fields have a default_method: WithDefaults sets their Default
	Defaulted bool
	// Default is the stored default value: Format uses it when the item has
	// no value, inflated it is the OPTIONS default. nil is undef.
	Default *string
	// DefaultNumber marks a Default that is a Perl number (default => 514):
	// the OPTIONS default is a JSON number
	DefaultNumber bool
	Actions       []Action
}

// Option is an option of a Select field
type Option struct {
	Value, Label string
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
	for _, o := range f.Options() {
		if o.Value == value {
			return ""
		}
	}

	return "'" + selectEntities.Replace(value) + "' is not a valid value"
}

// ToggleValues are the values of a Toggle field
type ToggleValues struct {
	On, Off string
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
}

func (e *errorList) add(field, message string) {
	if e.messages == nil {
		e.messages = map[string][]string{}
	}

	if _, ok := e.messages[field]; !ok {
		e.order = append(e.order, field)
	}

	e.messages[field] = append(e.messages[field], message)
}

// list is pfappserver::Base::Form::field_errors: the messages of a field
// joined with a space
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
		if f.FormatOnly {
			continue
		}

		raw, exists := params[f.Name]
		if f.Options != nil && f.Multiple {
			if v, ok := f.validateMultiple(raw, &errs); ok {
				value[f.Name] = v
			}

			continue
		}

		if f.RadiusAttributes {
			if v, ok := f.validateRadiusAttributes(raw, &errs); ok {
				value[f.Name] = v
			}

			continue
		}

		if exists && f.Duration {
			if v, ok := f.validateDuration(raw, &errs); ok {
				value[f.Name] = v
			}

			continue
		}

		if !exists && f.Checkbox {
			raw, exists = "0", true
		}

		// pfappserver::Form::Field::Toggle has an undef input_without_param:
		// a Toggle missing from the request is undef, its parameter is
		// deleted (a PUT removes it, a PATCH sends the merged item)
		if !exists && f.Toggle != nil {
			raw, exists = nil, true
		}

		// the input_without_param of a Select is ''
		if !exists && f.Options != nil {
			raw, exists = "", true
		}

		input, kind := "", inputUndef
		if exists {
			input, kind = toInput(raw)
		}

		if f.Required && kind == inputUndef {
			errs.add(f.Name, f.requiredMessage())
			if exists {
				value[f.Name] = nil
			}

			continue
		}

		if !exists {
			continue
		}

		if kind == inputUndef {
			value[f.Name] = nil
			continue
		}

		if kind == inputMultiple {
			if f.Options != nil {
				errs.add(f.Name, "This field does not take multiple values")
				continue
			}

			// Perl also runs the actions on the array ref, only this error is kept
			errs.add(f.Name, "Field must contain a single value")
			continue
		}

		v := strings.TrimSpace(input)
		failed := false
		for _, action := range f.Actions {
			nv, msg := action(v)
			if msg != "" {
				errs.add(f.Name, msg)
				failed = true
				continue
			}

			v = nv
		}

		if !failed && f.Options == nil {
			if msg := f.rangeError(v); msg != "" {
				errs.add(f.Name, msg)
			}
		}

		if f.Toggle != nil {
			v = f.Toggle.inflate(v)
		}

		if f.Options != nil {
			if msg := f.validOption(v); msg != "" {
				errs.add(f.Name, msg)
				continue
			}
		}

		if f.Obfuscated && v != "" {
			// an encrypted value is kept as is, as pf_encrypt
			enc, err := pfcrypt.PfEncrypt([]byte(v))
			if err != nil {
				errs.add(f.Name, "Unable to encrypt the value")
				continue
			}

			v = enc
		}

		value[f.Name] = v
	}

	if s.CrossValidate != nil {
		s.CrossValidate(value, errs.add)
	}

	if len(errs.order) > 0 {
		return nil, errs.list()
	}

	return value, nil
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
		v, ok := item[f.Name]
		if f.Options != nil && f.Multiple {
			out[f.Name] = formatMultiple(v)
			continue
		}

		if ok && f.RadiusAttributes {
			out[f.Name] = formatRadiusAttributes(v)
			continue
		}

		if !ok {
			if !f.Defaulted {
				out[f.Name] = nil
				continue
			}

			if f.Default == nil {
				v = nil
			} else {
				v = *f.Default
			}
		}

		if f.Duration {
			out[f.Name] = formatDuration(v)
			continue
		}

		if f.Toggle != nil {
			// a missing value with an undef default is inflated too
			str, _ := v.(string)
			out[f.Name] = f.Toggle.inflate(str)
			continue
		}

		if v == nil {
			out[f.Name] = nil
			continue
		}

		if s, isString := v.(string); isString && f.Obfuscated {
			// pf_decrypt: a plain value as is, undef when it cannot be decrypted
			if plain, err := pfcrypt.PfDecrypt(s); err == nil {
				out[f.Name] = string(plain)
			} else {
				out[f.Name] = nil
			}

			continue
		}

		if s, isString := v.(string); isString && f.Integer && looksLikeNumberRe.MatchString(s) {
			if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				out[f.Name] = int64(n)
				continue
			}
		}

		out[f.Name] = v
	}

	return out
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

		m := map[string]any{
			"type":        f.Type,
			"required":    f.Required,
			"placeholder": placeholders[f.Name],
			"default":     f.metaDefault(),
			"implied":     nil,
		}

		if m["placeholder"] == nil && f.Placeholder != nil {
			m["placeholder"] = *f.Placeholder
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
			allowed := []map[string]string{}
			for _, o := range f.Options() {
				if o.Value == "" && f.Required {
					continue
				}

				allowed = append(allowed, map[string]string{"text": o.Label, "value": o.Value})
			}

			if f.Multiple {
				m["type"] = "array"
				m["default"] = []any{}
				m["item"] = map[string]any{
					"type": "string", "required": false, "default": nil, "implied": nil, "placeholder": nil,
					"allowed": allowed, "allow_custom": false,
				}
			} else {
				m["allowed"] = allowed
				m["allow_custom"] = false
			}
		}

		if f.Toggle != nil {
			m["allowed"] = []map[string]string{{"text": f.Toggle.On, "value": f.Toggle.On}, {"text": f.Toggle.Off, "value": f.Toggle.Off}}
			m["allow_custom"] = false
		}

		if f.RadiusAttributes {
			m["type"] = "array"
			m["default"] = []any{}
			m["item"] = radiusAttributeMeta
		}

		if f.Duration {
			m["type"] = "object"
			def, _ := m["default"].(map[string]any)
			ph, _ := m["placeholder"].(map[string]any)
			m["properties"] = map[string]any{
				"interval": map[string]any{
					"type": "integer", "required": false, "min_value": 0, "implied": nil,
					"default": def["interval"], "placeholder": ph["interval"],
				},
				"unit": map[string]any{
					"type": "string", "required": false, "implied": nil,
					"allowed": durationUnitOptions, "allow_custom": false,
					"default": def["unit"], "placeholder": ph["unit"],
				},
			}
		}

		meta[f.Name] = m
	}

	return meta
}

// metaDefault is field_default: the inflated default of a Defaulted field
func (f *Field) metaDefault() any {
	if !f.Defaulted {
		return nil
	}

	switch {
	case f.Duration:
		return inflateDuration(f.Default)
	case f.Toggle != nil:
		if f.Default == nil {
			return f.Toggle.Off
		}

		return f.Toggle.inflate(*f.Default)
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
	durationUnits       = []string{"s", "m", "h", "D", "W", "M", "Y"}
	durationUnitOptions = []map[string]string{
		{"text": "seconds", "value": "s"}, {"text": "minutes", "value": "m"}, {"text": "hours", "value": "h"},
		{"text": "days", "value": "D"}, {"text": "weeks", "value": "W"}, {"text": "months", "value": "M"},
		{"text": "years", "value": "Y"},
	}
)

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

// formatDuration is the value of a Duration: its interval and unit
func formatDuration(v any) map[string]any {
	var d map[string]any
	if s, ok := v.(string); ok {
		d = inflateDuration(&s)
	}

	out := map[string]any{"interval": nil, "unit": nil}
	if interval, ok := d["interval"].(string); ok {
		n, _ := strconv.ParseInt(interval, 10, 64)
		out["interval"] = n
		out["unit"] = d["unit"]
	}

	return out
}

var storedDurationRe = regexp.MustCompile(`^\s*(\d+)([smhDWMY])\s*$`)

// validateDuration validates the input of a Duration: an object with the
// interval and the unit, or the stored form "<interval><unit>" (Perl dies on
// a string). ok is false on an error.
func (f *Field) validateDuration(raw any, errs *errorList) (any, bool) {
	in, isObject := raw.(map[string]any)
	if !isObject {
		input, kind := toInput(raw)
		if kind == inputUndef {
			return nil, true
		}

		m := storedDurationRe.FindStringSubmatch(input)
		if kind == inputMultiple || m == nil {
			errs.add(f.Name, "Value must be an object")
			return nil, false
		}

		in = map[string]any{"interval": m[1], "unit": m[2]}
	}

	failed := false
	sub := func(name string, check func(string) []string) (string, bool) {
		input, kind := toInput(in[name])
		switch kind {
		case inputUndef:
			return "", false
		case inputMultiple:
			errs.add(f.Name+"."+name, "Field must contain a single value")
			failed = true
			return "", false
		}

		v := strings.TrimSpace(input)
		msgs := check(v)
		if len(msgs) > 0 {
			errs.add(f.Name+"."+name, strings.Join(msgs, " "))
			failed = true
			return "", false
		}

		return v, true
	}

	interval, hasInterval := sub("interval", func(v string) []string {
		var msgs []string
		for _, action := range PosIntegerActions() {
			nv, msg := action(v)
			if msg != "" {
				msgs = append(msgs, msg)
				continue
			}

			v = nv
		}

		if !durationIntervalRe.MatchString(v) {
			msgs = append(msgs, v+" does not match")
		}

		return msgs
	})
	if hasInterval {
		interval = strings.TrimPrefix(interval, "+")
	}

	unit, hasUnit := sub("unit", func(v string) []string {
		var msgs []string
		valid := false
		for _, u := range durationUnits {
			if u == v {
				valid = true
			}
		}

		if !valid {
			msgs = append(msgs, "'"+v+"' is not a valid value")
		}

		if !timeModifierRe.MatchString(v) {
			msgs = append(msgs, v+" does not match")
		}

		return msgs
	})

	if failed {
		return nil, false
	}

	if !hasInterval && !hasUnit {
		_, intervalKind := toInput(in["interval"])
		_, unitKind := toInput(in["unit"])
		if intervalKind == inputUndef && unitKind == inputUndef {
			return nil, true
		}
	}

	if !hasInterval || !hasUnit {
		// duration_deflate returns the false value of its condition
		return "", true
	}

	v := interval + unit
	ok := true
	for _, action := range f.Actions {
		nv, msg := action(v)
		if msg != "" {
			errs.add(f.Name, msg)
			ok = false
			continue
		}

		v = nv
	}

	return v, ok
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
