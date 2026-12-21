package configapi

import (
	"regexp"
	"strings"
)

// The compound field types of pfappserver (pfappserver::Form::Field::*), on
// the nested fields engine (schema_nested.go). Each is an object of
// sub-fields in the API. The ones with an inflate_default_method and a
// deflate_value_method are a string in the file: Inflate reads it, Deflate
// writes it, and FromStored reads a stored string given as the input (the
// merged item of a PATCH; Perl writes an empty one).
//
// They are mostly the elements of a Repeatable:
//
//	{Name: "actions", Type: "array", Contains: fieldPtr(ApiActionField(""))}
//
// The cases of testdata/fields check them against Perl.

// UserPassField is pfappserver::Form::Field::UserPass: a user and its
// password, encrypted in the file
func UserPassField(name string) Field {
	return Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "user", Label: "User", Type: "string"},
			{Name: "pass", Label: "Password", Type: "string", Obfuscated: true},
		},
	}
}

// NameValField is pfappserver::Form::Field::NameVal: a name and a value
func NameValField(name string) Field {
	return Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "name", Label: "Name", Type: "string"},
			{Name: "value", Label: "Value", Type: "string"},
		},
	}
}

// EnvVarField is pfappserver::Form::Field::EnvVar: an environment variable,
// "<name>=<value>" in the file
func EnvVarField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "name", Label: "Name", Type: "string"},
			{Name: "value", Label: "Value", Type: "string"},
		},
	}, func(s string) map[string]any {
		return splitPair(s, "=", "name", "value")
	}, func(v map[string]any) string {
		return str(v["name"]) + "=" + str(v["value"])
	})
}

var apiActionSpecRe = regexp.MustCompile(`^\s*([a-zA-Z0-9_\.]+)\s*:\s*(.*)$`)

// ApiActionField is pfappserver::Form::Field::ApiAction: a pf::api method
// and its parameters, "<api_method>: <api_parameters>" in the file
// (parse_api_action_spec)
func ApiActionField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "api_method", Type: "string", Required: true, Options: func() []Option { return apiActionMethodOptions }},
			{Name: "api_parameters", Type: "string", Required: true},
		},
	}, func(s string) map[string]any {
		m := apiActionSpecRe.FindStringSubmatch(s)
		if m == nil {
			return map[string]any{}
		}

		return map[string]any{"api_method": m[1], "api_parameters": m[2]}
	}, func(v map[string]any) string {
		return str(v["api_method"]) + ": " + str(v["api_parameters"])
	})
}

// SwitchParamField is pfappserver::Form::Field::SwitchParam: a parameter of
// a switch, "<type>=<value>" in the file
func SwitchParamField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "type", Type: "string", Required: true, Options: func() []Option { return switchParamTypeOptions }},
			{Name: "value", Type: "string", Required: true},
		},
	}, inflateTypeValue, func(v map[string]any) string {
		return str(v["type"]) + "=" + str(v["value"])
	})
}

// DHCPAnswerField is pfappserver::Form::Field::DHCPAnswer: a DHCP option by
// its code and its value, "<type> = <value>" in the file
func DHCPAnswerField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "type", Type: "string", Required: true, Options: func() []Option { return dhcpAnswerTypeOptions }, NumericOptions: true},
			{Name: "value", Type: "string", Required: true},
		},
	}, inflateTypeValue, func(v map[string]any) string {
		return str(v["type"]) + " = " + str(v["value"])
	})
}

// RadiusAnswerField is pfappserver::Form::Field::RadiusAnswer: a RADIUS
// attribute with its list prefix, "[<prefix>:]<type> = <value>" in the file
func RadiusAnswerField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "prefix", Type: "string", Options: func() []Option { return radiusAnswerPrefixOptions }},
			{
				Name: "type", Type: "string", Required: true,
				AllowedLookup: map[string]any{"search_path": "/api/v1/radius_attributes", "field_name": "name", "value_name": "name"},
				AllowCustom:   true,
				Pattern:       map[string]string{"message": "A RADIUS attribute name", "regex": "^[0-9A-Za-z-.:_-]+$"},
			},
			{Name: "value", Type: "string", Required: true},
		},
	}, func(s string) map[string]any {
		v := inflateTypeValue(s)
		v["prefix"] = ""
		if typ := v["type"].(string); strings.Contains(typ, ":") {
			// split /:/: the first two parts
			parts := strings.Split(typ, ":")
			v["prefix"], v["type"] = parts[0], parts[1]
		}

		return v
	}, func(v map[string]any) string {
		name := str(v["type"])
		if prefix := str(v["prefix"]); prefix != "" {
			name = prefix + ":" + name
		}

		return name + " = " + str(v["value"])
	})
}

// PersonMappingField is pfappserver::Form::Field::PersonMapping: a person
// field and the OpenID field it is set from, "<person_field>:<openid_field>"
// in the file
func PersonMappingField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "person_field", Type: "string", Required: true, Options: func() []Option { return personMappingFieldOptions }},
			{Name: "openid_field", Type: "string", Required: true},
		},
	}, func(s string) map[string]any {
		return splitPair(s, ":", "person_field", "openid_field")
	}, func(v map[string]any) string {
		return str(v["person_field"]) + ":" + str(v["openid_field"])
	})
}

var (
	profileFilterStoredRe = regexp.MustCompile(`^([^:]+):(.+)$`)
	// $PROFILE_FILTER_REGEX of pf::validation::profile_filters
	profileFilterRe = regexp.MustCompile(`^(([^:]|::)+?):(.*)$`)
	// %ALLOWED_TYPES of pf::validation::profile_filters
	profileFilterTypes = stringSet("network", "node_role", "connection_type", "port", "realm", "ssid", "switch",
		"switch_group", "switch_mac", "switch_port", "uri", "vlan", "connection_sub_type", "time", "advanced", "fqdn")
)

// ProfileFilterValidator validates the data of a profile filter type: the
// error message, "" when it is valid
type ProfileFilterValidator func(typ, data string) string

// ProfileFilterField is pfappserver::Form::Field::ProfileFilter: a filter of
// a connection profile, "<type>:<match>" in the file (a value without type
// is a ssid). It is checked by pf::validation::profile_filters: network,
// connection_type and connection_sub_type are ported, the validators of the
// other types (switch, switch_port, node_role, time, advanced, uri) are
// given by the resource, the types without one are accepted.
func ProfileFilterField(name string, validators map[string]ProfileFilterValidator) Field {
	f := storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "type", Type: "string", Required: true, Defaulted: true, Default: strPtr("ssid"), Options: func() []Option { return profileFilterTypeOptions }},
			{Name: "match", Type: "string", Required: true},
		},
	}, func(s string) map[string]any {
		if m := profileFilterStoredRe.FindStringSubmatch(s); m != nil {
			return map[string]any{"type": m[1], "match": m[2]}
		}

		return map[string]any{"type": "ssid", "match": s}
	}, deflateProfileFilter)
	f.Check = func(value any, addError func(string)) {
		v, _ := value.(map[string]any)
		if msg := validateProfileFilter(deflateProfileFilter(v), validators); msg != "" {
			addError(msg)
		}
	}

	return f
}

func deflateProfileFilter(v map[string]any) string {
	return str(v["type"]) + ":" + str(v["match"])
}

// validateProfileFilter is the validate of pf::validation::profile_filters
func validateProfileFilter(filter string, validators map[string]ProfileFilterValidator) string {
	m := profileFilterRe.FindStringSubmatch(filter)
	if m == nil {
		return "Filter '" + filter + "' is invalid please update to newer format 'type:data'"
	}

	typ, data := m[1], m[3]
	if !profileFilterTypes[typ] {
		return "Filter '" + filter + "' has an invalid type '" + typ + "'"
	}

	if data == "" {
		return "Filter '" + filter + "' has no data defined"
	}

	switch typ {
	case "network":
		if _, ok := netAddrIP(data); !ok {
			return "'" + data + "' is an invalid " + typ + " spec"
		}
	case "connection_type":
		if !connectionTypes[data] {
			return "'" + data + "' is an invalid " + typ
		}
	case "connection_sub_type":
		if !eapTypes[data] {
			return "'" + data + "' is an invalid " + typ
		}
	default:
		if validate := validators[typ]; validate != nil {
			return validate(typ, data)
		}
	}

	return ""
}

var (
	portalModuleActionRe    = regexp.MustCompile(`(.+)\((.*)\)`)
	portalModuleArgumentsRe = regexp.MustCompile(`\s*;\s*`)
)

// PortalModuleActionField is pfappserver::Form::Field::PortalModuleAction:
// an action of a portal module and its arguments, "<type>(<arg>;...)" in the
// file. The options are the actions of the module (for_module).
func PortalModuleActionField(name string, options func() []Option) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "type", Type: "string", Required: true, Options: options},
			{Name: "value", Type: "string"},
		},
	}, func(s string) map[string]any {
		// inflate_action of pfconfig::namespaces::config::PortalModules
		m := portalModuleActionRe.FindStringSubmatch(s)
		if m == nil {
			// Perl dies
			return map[string]any{}
		}

		typ := m[1]
		if typ == "set_unregdate" {
			typ = "set_unreg_date"
		}

		// split: the trailing empty fields are removed
		args := portalModuleArgumentsRe.Split(m[2], -1)
		for len(args) > 0 && args[len(args)-1] == "" {
			args = args[:len(args)-1]
		}

		return map[string]any{"type": typ, "value": strings.Join(args, ",")}
	}, func(v map[string]any) string {
		typ := str(v["type"])
		if typ == "set_unreg_date" {
			typ = "set_unregdate"
		}

		return typ + "(" + str(v["value"]) + ")"
	})
}

var dateTimeRe = regexp.MustCompile(`(\d{4}-\d{1,2}-\d{1,2}) (\d{1,2}:\d{1,2})`)

// DateTimePickerField is pfappserver::Form::Field::DateTimePicker: a date and
// a time, "<date> <time>" in the file
func DateTimePickerField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "date", Type: "string", Placeholder: strPtr("yyyy-mm-dd"), Actions: DatePickerActions()},
			{Name: "time", Type: "string", Placeholder: strPtr("HH:MM")},
		},
	}, func(s string) map[string]any {
		m := dateTimeRe.FindStringSubmatch(s)
		if m == nil {
			return map[string]any{}
		}

		return map[string]any{"date": m[1], "time": m[2]}
	}, func(v map[string]any) string {
		return str(v["date"]) + " " + str(v["time"])
	})
}

// storedCompound gives a Compound its inflate (a stored string to an
// object) and its deflate (an object to the stored string)
func storedCompound(f Field, inflate func(string) map[string]any, deflate func(map[string]any) string) Field {
	f.Inflate = func(stored any) any {
		if s, ok := stored.(string); ok {
			return inflate(s)
		}

		return stored
	}
	f.FromStored = func(s string) (map[string]any, bool) { return inflate(s), true }
	f.Deflate = func(value any) any {
		v, _ := value.(map[string]any)
		return deflate(v)
	}

	return f
}

var typeValueSeparator = regexp.MustCompile(`\s*=\s*`)

// inflateTypeValue splits "<type> = <value>": value is null without "="
func inflateTypeValue(s string) map[string]any {
	parts := typeValueSeparator.Split(s, 2)
	v := map[string]any{"type": parts[0], "value": nil}
	if len(parts) == 2 {
		v["value"] = parts[1]
	}

	return v
}

// splitPair splits s in two on the first sep: the second is null without sep
func splitPair(s, sep, first, second string) map[string]any {
	a, b, found := strings.Cut(s, sep)
	v := map[string]any{first: a, second: nil}
	if found {
		v[second] = b
	}

	return v
}

// str is a value as a Perl string: undef is ""
func str(v any) string {
	s, _ := v.(string)
	return s
}

// stringSet is a set of names
func stringSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}

	return set
}
