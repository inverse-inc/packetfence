package configapi

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/inverse-inc/packetfence/go/configstore"
)

// Action is a field validation action, run on the trimmed value: it returns
// the new value or an error message. Every action runs, as in
// HTML::FormHandler: the errors add up.
type Action func(value string) (string, string)

// Field is a field of a Schema, a port of the HTML::FormHandler field
// attributes used by the Perl config forms
type Field struct {
	Name  string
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
	// Pattern is the OPTIONS pattern (option_pattern tag)
	Pattern map[string]string
	// Checkbox is a checkbox field: missing from the request, it is "0"
	// (input_without_param)
	Checkbox bool
	Actions  []Action
}

func (f *Field) requiredMessage() string {
	if f.RequiredMessage != "" {
		return f.RequiredMessage
	}

	label := f.Label
	if label == "" {
		label = f.Name
	}

	return label + " field is required"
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

// Validate validates the params of a request, HTML::FormHandler process with
// posted => 1.
// The value holds the fields with an input: nil for an empty one, so the
// parameter is deleted. A field missing from params is not in the value,
// except a checkbox.
func (s *Schema) Validate(params map[string]any) (configstore.Item, []FieldError) {
	value := configstore.Item{}
	var errs errorList
	for i := range s.Fields {
		f := &s.Fields[i]
		raw, exists := params[f.Name]
		if !exists && f.Checkbox {
			raw, exists = "0", true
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
			// Perl also runs the actions on the array ref, only this error is kept
			errs.add(f.Name, "Field must contain a single value")
			continue
		}

		v := strings.TrimSpace(input)
		for _, action := range f.Actions {
			nv, msg := action(v)
			if msg != "" {
				errs.add(f.Name, msg)
				continue
			}

			v = nv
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
// init_object), every field is present, null when not set. The integer
// fields are numbers.
func (s *Schema) Format(item configstore.Item) map[string]any {
	out := make(map[string]any, len(s.Fields)+3)
	for i := range s.Fields {
		f := &s.Fields[i]
		v, ok := item[f.Name]
		if !ok {
			out[f.Name] = nil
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
		if skipID && f.Name == "id" {
			continue
		}

		m := map[string]any{
			"type":        f.Type,
			"required":    f.Required,
			"placeholder": placeholders[f.Name],
			"default":     nil,
			"implied":     nil,
		}

		if f.MinValue != nil {
			m["min_value"] = *f.MinValue
		}

		if f.Pattern != nil {
			m["pattern"] = f.Pattern
		}

		meta[f.Name] = m
	}

	return meta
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
