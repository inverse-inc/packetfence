package configapi

import (
	"regexp"
	"strconv"
	"strings"
)

// The rules of the authentication sources: pfappserver::Form::Field::SourceRule,
// with its conditions (SourceRuleCondition) and actions (SourceRuleAction).
// The options of the attributes and the actions depend on the source type
// (sourceRuleAttributeOptions, sourceRuleActionOptions), the roles are the
// ones of the configuration.

// The rule classes (@Rules::CLASSES)
const (
	RuleClassAuthentication = "authentication"
	RuleClassAdministration = "administration"
)

var (
	sourceRuleIDRe = regexp.MustCompile(`^\S+$`)
	// the actions with a list value (%ARRAY_TYPES of SourceRuleAction)
	sourceRuleListActions = stringSet("set_access_durations", "set_access_level")
)

// SourceRuleField is pfappserver::Form::Field::SourceRule: a rule of the
// class (authentication, administration) of a source of the type
// (sourceRuleAttributeOptions). roles are the roles of the configuration.
func SourceRuleField(name, sourceType, ruleClass string, roles func() []Option) Field {
	attributes := func() []Option { return sourceRuleAttributeOptions[sourceType] }
	actions := func() []Option { return sourceRuleActionOptions[sourceType][ruleClass] }
	return Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{
				Name: "id", Label: "Name", Type: "string", Required: true,
				RequiredMessage: "Please specify an identifier for the rule.",
				Pattern:         map[string]string{"message": "The name must not contain spaces.", "regex": `^\S+$`},
				Actions: []Action{func(v string) (string, string) {
					if !sourceRuleIDRe.MatchString(v) {
						return v, "The name must not contain spaces."
					}

					return v, ""
				}},
			},
			{Name: "description", Label: "Description", Type: "string"},
			{Name: "status", Label: "Enable rule", Type: "string", Toggle: EnabledDisabled, Defaulted: true, Default: strPtr("enabled")},
			{Name: "match", Label: "Matches", Type: "string", Defaulted: true, Default: strPtr("all"), Options: StaticOptions(
				Option{Value: "all", Label: "All"},
				Option{Value: "any", Label: "Any"},
			)},
			{Name: "conditions", Type: "array", Contains: fieldPtr(SourceRuleConditionField("", attributes).With(func(f *Field) { f.Label = "Condition" }))},
			{Name: "actions", Type: "array", Required: true, Contains: fieldPtr(SourceRuleActionField("", actions, roles).With(func(f *Field) { f.Label = "Action" }))},
		},
		Check: func(value any, addError func(field, message string)) {
			checkSourceRule(value, ruleClass, addError)
		},
	}
}

// checkSourceRule is the validate of SourceRule: an action type at most
// once, a valid unregistration date, and an authentication rule sets a role
// and an access duration or an unregistration date
func checkSourceRule(value any, ruleClass string, addError func(field, message string)) {
	rule, _ := value.(map[string]any)
	actions, _ := rule["actions"].([]any)
	count := map[string]int{}
	for i, a := range actions {
		var typ, v string
		switch a := a.(type) {
		case string:
			// deflated: <type>=<value>
			typ, v, _ = strings.Cut(a, "=")
		case map[string]any:
			// an action in error, as sent
			typ, v = str(a["type"]), str(a["value"])
		}

		if count[typ] > 0 {
			addError("actions."+strconv.Itoa(i), "You can't have more than one action of the same type.")
		}

		if typ == "set_unreg_date" && !validUnregDate(v) {
			addError("actions", "Unregistration date must not exceed 2038-01-18.")
		}

		count[typ]++
	}

	if ruleClass != RuleClassAuthentication {
		return
	}

	if count["set_role"] == 0 && count["set_role_on_not_found"] == 0 {
		addError("actions", "You must set a role or a role on not found.")
	}

	if count["set_unreg_date"] == 0 && count["set_access_duration"] == 0 {
		addError("actions", "You must set an access duration or an unregistration date.")
	}

	if count["set_unreg_date"] > 0 && count["set_access_duration"] > 0 {
		addError("actions", "You must set an access duration or an unregistration date not both.")
	}
}

var unregDateYearZeroRe = regexp.MustCompile(`^0{1,4}-(\d\d)-(\d\d)`)

// validUnregDate is validate_unregdate of pf::util: a date, or a month and
// a day of the year 0
func validUnregDate(date string) bool {
	if date == "0000-00-00" {
		return true
	}

	m := unregDateYearZeroRe.FindStringSubmatch(date)
	if m == nil {
		return validDate(date)
	}

	month, _ := strconv.Atoi(m[1])
	day, _ := strconv.Atoi(m[2])
	return month >= 1 && month <= 12 && day >= 1 && day <= 31
}

var (
	sourceRuleConditionSeparator = regexp.MustCompile(`\s*,\s*`)
	sourceRuleConditionTypeRe    = regexp.MustCompile(`^(.*?):(.*)`)
)

// SourceRuleConditionField is pfappserver::Form::Field::SourceRuleCondition:
// "[<type>:]<attribute>,<operator>,<value>" in the file. An attribute is
// one of the source or any other one.
func SourceRuleConditionField(name string, attributes func() []Option) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "attribute", Type: "string", Required: true, Options: attributes, Suggested: true, AllowCustom: true},
			{Name: "operator", Type: "string", Required: true, Options: func() []Option { return sourceRuleOperatorOptions }},
			{Name: "value", Type: "string", Required: true},
			{Name: "type", Type: "string"},
		},
		Check: func(value any, addError func(field, message string)) {
			condition, _ := value.(map[string]any)
			if str(condition["operator"]) == "match filter" {
				if msg := ldapFilterError(str(condition["value"])); msg != "" {
					addError("value", msg)
				}
			}
		},
	}, func(s string) map[string]any {
		parts := sourceRuleConditionSeparator.Split(s, 3)
		condition := map[string]any{}
		for i, k := range []string{"attribute", "operator", "value"} {
			if i < len(parts) {
				condition[k] = parts[i]
			}
		}

		if m := sourceRuleConditionTypeRe.FindStringSubmatch(parts[0]); m != nil {
			condition["type"], condition["attribute"] = m[1], m[2]
		}

		return condition
	}, func(v map[string]any) string {
		attribute := str(v["attribute"])
		if typ := str(v["type"]); typ != "" && typ != "0" {
			attribute = typ + ":" + attribute
		}

		return attribute + "," + str(v["operator"]) + "," + str(v["value"])
	})
}

var sourceRuleActionSeparator = regexp.MustCompile(`\s*=\s*`)

// SourceRuleActionField is pfappserver::Form::Field::SourceRuleAction:
// "<type>=<value>" in the file, the value of set_access_level and
// set_access_durations is a list ("<type>=<value>,<value>"). The role of
// set_role must exist.
func SourceRuleActionField(name string, actions, roles func() []Option) Field {
	return storedCompound(Field{
		Name: name,
		Type: "object",
		Fields: []Field{
			{Name: "type", Type: "string", Options: actions},
			{Name: "value", Type: "string", Required: true, TakesList: true},
		},
		Check: func(value any, addError func(field, message string)) {
			action, _ := value.(map[string]any)
			role, isString := action["value"].(string)
			if str(action["type"]) != "set_role" || !isString || roles == nil {
				return
			}

			for _, o := range roles() {
				if o.Value == role {
					return
				}
			}

			addError("value", role+" does not exists")
		},
	}, func(s string) map[string]any {
		parts := sourceRuleActionSeparator.Split(s, 2)
		action := map[string]any{"type": parts[0], "value": nil}
		if len(parts) == 2 {
			action["value"] = parts[1]
			if sourceRuleListActions[parts[0]] {
				list := []any{}
				for _, v := range splitList(parts[1]) {
					list = append(list, v)
				}

				action["value"] = list
			}
		}

		return action
	}, func(v map[string]any) string {
		if list, isList := v["value"].([]string); isList {
			return str(v["type"]) + "=" + strings.Join(list, ",")
		}

		return str(v["type"]) + "=" + str(v["value"])
	})
}

var (
	ldapFilterOpRe    = regexp.MustCompile(`^\(\s*([&!|])\s*`)
	ldapFilterCloseRe = regexp.MustCompile(`^\)\s*`)
	ldapFilterItemRe  = regexp.MustCompile(`^\(\s*([-;.:\d\w]*[-;\d\w])\s*([:~<>]?=)((?:\\.|[^\\()]+)*)\)\s*`)
)

// ldapFilterError is the error of Net::LDAP::Filter->new on a filter (its
// errstr), "" when it parses
func ldapFilterError(filter string) string {
	filter = strings.TrimLeft(filter, " \t\n\r\f\v")
	if !strings.HasPrefix(filter, "(") {
		filter = "(" + filter + ")"
	}

	depth := 0
	for filter != "" {
		if m := ldapFilterOpRe.FindString(filter); m != "" {
			depth++
			filter = filter[len(m):]
			continue
		}

		if m := ldapFilterCloseRe.FindString(filter); m != "" {
			if depth == 0 {
				return "Bad filter, unmatched )"
			}

			depth--
			filter = filter[len(m):]
			if depth > 0 {
				continue
			}

			break
		}

		if m := ldapFilterItemRe.FindString(filter); m != "" {
			filter = filter[len(m):]
			if depth > 0 {
				continue
			}
		}

		break
	}

	if filter != "" {
		rest := []rune(filter)
		if len(rest) > 20 {
			rest = rest[:20]
		}

		return "Bad filter, error before " + string(rest)
	}

	if depth > 0 {
		return "Bad filter, unmatched ("
	}

	return ""
}
