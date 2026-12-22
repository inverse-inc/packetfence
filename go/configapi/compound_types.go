package configapi

import (
	"errors"
	"regexp"
	"regexp/syntax"
	"strconv"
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

// networkBehaviorAttributes are the device attributes of the network
// behavior policies (options_device_attributes)
var networkBehaviorAttributes = []Option{
	{Value: "dhcp_fingerprint", Label: "DHCP Fingerprint"},
	{Value: "dhcp_vendor", Label: "DHCP vendor"},
	{Value: "hostname", Label: "Hostname"},
	{Value: "oui", Label: "OUI (Mac Vendor)"},
	{Value: "destination_hosts", Label: "Destination Hosts"},
	{Value: "mdns_services", Label: "mDNS services"},
	{Value: "tcp_syn_signatures", Label: "TCP SYN signatures"},
	{Value: "tcp_syn_ack_signatures", Label: "TCP SYN ACK signatures"},
	{Value: "upnp_server_strings", Label: "UPnP Server Strings"},
	{Value: "upnp_user_agents", Label: "UPnP User-Agents"},
	{Value: "user_agents", Label: "HTTP User-Agents"},
}

// NetworkBehaviorPolicyAttributeWeightField is
// pfappserver::Form::Field::NetworkBehaviorPolicyAttributeWeight: a device
// attribute and its weight, "<type>:<value>" in the file
func NetworkBehaviorPolicyAttributeWeightField(name string) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "type", Type: "string", Required: true, Options: func() []Option {
				// options_type: the attributes as their own label
				options := make([]Option, len(networkBehaviorAttributes))
				for i, o := range networkBehaviorAttributes {
					options[i] = Option{Value: o.Value, Label: o.Value}
				}

				return options
			}},
			{Name: "value", Type: "string"},
		},
	}, func(s string) map[string]any {
		// split(":", $value): the first two parts
		parts := strings.Split(s, ":")
		v := map[string]any{"type": parts[0], "value": nil}
		if len(parts) > 1 {
			v["value"] = parts[1]
		}

		return v
	}, func(v map[string]any) string {
		return str(v["type"]) + ":" + str(v["value"])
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
	f.Check = func(value any, addError func(field, message string)) {
		v, _ := value.(map[string]any)
		if msg := validateProfileFilter(deflateProfileFilter(v), validators); msg != "" {
			addError("", msg)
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

// filterConditionOps are the options of the op of FilterCondition: the
// fields of the condition each requires
var filterConditionOps = func() []Option {
	var ops []Option
	add := func(requires []any, names ...string) {
		for _, n := range names {
			ops = append(ops, Option{Value: n, Label: n, Extra: map[string]any{"requires": requires}})
		}
	}

	add([]any{"values"}, "and", "or", "not_and", "not_or")
	for _, n := range []string{"contains", "equals", "starts_with", "ends_with", "regex", "includes", "fingerbank_device_is_a", "date_is_before", "date_is_after"} {
		add([]any{"value", "field"}, n, "not_"+n)
	}

	add([]any{"field"}, "defined", "not_defined")
	add([]any{"value"}, "time_period", "not_time_period")
	add([]any{}, "true")
	return ops
}()

// FilterConditionField is pfappserver::Form::Field::FilterCondition: a
// condition on a field, or an op on a list of conditions (values, taken as
// is). The options of field are the fields of the form (options_field).
func FilterConditionField(name string, fieldOptions func() []Option) Field {
	return Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "field", Label: "Field", Type: "string", Options: fieldOptions, Suggested: true},
			{Name: "value", Label: "Value", Type: "string"},
			// the label of op is Value in Perl
			{Name: "op", Label: "Value", Type: "string", Required: true, Defaulted: true, Default: strPtr("and"), Options: StaticOptions(filterConditionOps...)},
			{Name: "values", Type: "array", Contains: &Field{Type: "string", Nested: true}},
		},
	}
}

// PfdetectRegexRuleField is pfappserver::Form::Field::PfdetectRegexRule: a
// rule of a regex pfdetect detector. The parameters of its actions must be
// named captures of its regex ($mac and $ip are translated from each other
// with ip_mac_translation).
func PfdetectRegexRuleField(name string) Field {
	rateLimit := DurationField("rate_limit")
	rateLimit.Label = "Rate Limit"
	// default_method { unit => 's', interval => 0 }
	rateLimit.Defaulted, rateLimit.Default = true, strPtr("0s")
	rateLimit.StaticDefault = map[string]any{"interval": 0, "unit": "s"}
	return Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "name", Label: "Name", Type: "string", Required: true, RequiredMessage: "Please specify the name of the rule"},
			{Name: "regex", Label: "Regex", Type: "string", Required: true, RequiredMessage: "Please specify the regex for the rule", Actions: RE2Actions()},
			{Name: "actions", Type: "array", Contains: fieldPtr(ApiActionField("").With(func(f *Field) { f.Label = "Action" }))},
			{Name: "last_if_match", Label: "Last If match", Type: "string", Toggle: EnabledDisabled},
			{Name: "ip_mac_translation", Label: `IP <i class="icon-exchange"></i> MAC`, Type: "string", Toggle: EnabledDisabled, Defaulted: true, Default: strPtr("enabled")},
			rateLimit,
		},
		Check: checkPfdetectRegexRule,
	}
}

var apiParametersSeparator = regexp.MustCompile(`\s*,\s*`)

// checkPfdetectRegexRule is the validate of PfdetectRegexRule
func checkPfdetectRegexRule(value any, addError func(field, message string)) {
	rule, _ := value.(map[string]any)
	// re::engine::RE2 compiles the regex of qr//, (?-ims:<regex>)
	re, err := regexp.Compile("(?-ims:" + str(rule["regex"]) + ")")
	if err != nil {
		msg := "Invalid RE2 regex : " + re2ErrorText(err) + "\n"
		addError("regex", strings.NewReplacer("[", "~[", "]", "~]").Replace(msg))
		return
	}

	captures := map[string]bool{}
	for _, n := range re.SubexpNames() {
		if n != "" {
			captures[n] = true
		}
	}

	translation := isEnabled(str(rule["ip_mac_translation"]))
	actions, _ := rule["actions"].([]any)
	for i, a := range actions {
		action, _ := a.(string)
		m := apiActionSpecRe.FindStringSubmatch(action)
		if m == nil {
			continue
		}

		for _, p := range apiParametersSeparator.Split(m[2], -1) {
			replace, isVar := strings.CutPrefix(p, "$")
			if !isVar || captures[replace] {
				continue
			}

			if translation && ((replace == "mac" && captures["ip"]) || (replace == "ip" && captures["mac"])) {
				continue
			}

			addError("actions."+strconv.Itoa(i)+".api_parameters", replace+" is not a named capture")
		}
	}
}

// re2Errors are the messages of the RE2 C++ library (re::engine::RE2) of the
// errors of Go regexp/syntax
var re2Errors = map[syntax.ErrorCode]string{
	syntax.ErrInvalidEscape:         "invalid escape sequence",
	syntax.ErrInvalidCharClass:      "invalid character class",
	syntax.ErrInvalidCharRange:      "invalid character class range",
	syntax.ErrMissingBracket:        "missing ]",
	syntax.ErrMissingParen:          "missing )",
	syntax.ErrUnexpectedParen:       "unexpected )",
	syntax.ErrTrailingBackslash:     "trailing \\",
	syntax.ErrMissingRepeatArgument: "no argument for repetition operator",
	syntax.ErrInvalidRepeatSize:     "invalid repetition size",
	syntax.ErrInvalidRepeatOp:       "bad repetition operator",
	syntax.ErrInvalidPerlOp:         "invalid perl operator",
	syntax.ErrInvalidUTF8:           "invalid UTF-8",
	syntax.ErrInvalidNamedCapture:   "invalid named capture group",
}

// re2ErrorText is the error of a regex as RE2 C++ gives it: "<error>: <arg>"
func re2ErrorText(err error) string {
	var serr *syntax.Error
	if errors.As(err, &serr) {
		if serr.Code == syntax.ErrInvalidNamedCapture && strings.HasPrefix(serr.Expr, "(?<") {
			// the RE2 of re::engine::RE2 only has the (?P<name>) groups
			return "invalid perl operator: (?<"
		}

		if text, ok := re2Errors[serr.Code]; ok {
			return text + ": " + serr.Expr
		}
	}

	return err.Error()
}

// triggerSubField is a sub-field of Trigger: Kind is text, select,
// suggested, fingerbank (a FingerbankSelect of Model with no_options), or
// role, switch, switch_group (their options are given to TriggerField)
type triggerSubField struct {
	Name, Kind string
	Options    []Option
	Model      *FingerbankModel
}

var (
	triggerSeparator = regexp.MustCompile(`\s*&\s*`)
	triggerParensRe  = regexp.MustCompile(`\((.*)\)`)
)

// TriggerField is pfappserver::Form::Field::Trigger: a trigger of a security
// event, a sub-field by trigger type (triggerSubFields), "<type>::<value>"
// in the file, "(<type>::<value>&...)" for more. The options of role,
// switch and switch_group are the ones of the configuration.
func TriggerField(name string, roles, switches, switchGroups func() []Option) Field {
	fields := make([]Field, 0, len(triggerSubFields))
	for _, t := range triggerSubFields {
		sub := Field{Name: t.Name, Type: "string"}
		switch t.Kind {
		case "select", "suggested":
			sub.Options, sub.Suggested = StaticOptions(t.Options...), t.Kind == "suggested"
		case "fingerbank":
			sub = FingerbankSelectField(t.Name, t.Model, false, true)
		case "role":
			sub.Options = roles
		case "switch":
			sub.Options = switches
		case "switch_group":
			sub.Options = switchGroups
		}

		fields = append(fields, sub)
	}

	return storedCompound(Field{Name: name, Type: "object", Fields: fields}, func(s string) map[string]any {
		if m := triggerParensRe.FindStringSubmatch(s); m != nil {
			s = m[1]
		}

		trigger := map[string]any{}
		for _, t := range triggerSeparator.Split(s, -1) {
			k, v, found := strings.Cut(t, "::")
			if found {
				trigger[strings.ToLower(k)] = v
			} else {
				trigger[strings.ToLower(k)] = nil
			}
		}

		return trigger
	}, func(v map[string]any) string {
		// Perl joins them in hash order, Go by type
		var vals []string
		for _, t := range triggerSubFields {
			if s, ok := v[t.Name].(string); ok {
				vals = append(vals, t.Name+"::"+s)
			}
		}

		switch len(vals) {
		case 0:
			return ""
		case 1:
			return vals[0]
		}

		return "(" + strings.Join(vals, "&") + ")"
	})
}
