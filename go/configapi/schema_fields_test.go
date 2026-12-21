package configapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/inverse-inc/packetfence/go/config/pfcrypt"
	"github.com/inverse-inc/packetfence/go/configstore"
)

// the expectations come from the Perl API (maintenance tasks on a dev server)

var fieldsTestSchema = &Schema{Fields: []Field{
	{Name: "id", Type: "string"},
	{Name: "description", Type: "string", FormatOnly: true},
	{Name: "rotate", Type: "string", Toggle: EnabledDisabled, Defaulted: true},
	{Name: "batch", Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions(), Defaulted: true},
	withDefaulted(DurationField("window")),
	{Name: "other", Type: "string"},
}}

func withDefaulted(f Field) Field {
	f.Defaulted = true
	return f
}

// toJSON is the value as rendered
func toJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return decode(t, string(b))
}

func TestFieldsValidate(t *testing.T) {
	tests := []struct {
		params string
		value  string
		errors string
	}{
		{`{"rotate":"enabled"}`, `{"rotate":"enabled"}`, ``},
		{`{"rotate":"yes"}`, `{"rotate":"enabled"}`, ``},
		{`{"rotate":true}`, `{"rotate":"enabled"}`, ``},
		{`{"rotate":false}`, `{"rotate":"disabled"}`, ``},
		{`{"rotate":"junk"}`, `{"rotate":"disabled"}`, ``},
		{`{"rotate":null}`, `{"rotate":null}`, ``},
		{`{"rotate":""}`, `{"rotate":null}`, ``},
		{`{"window":{"interval":2,"unit":"D"}}`, `{"rotate":null,"window":"2D"}`, ``},
		{`{"window":{"interval":" 2 ","unit":"h","operator":"subtract"}}`, `{"rotate":null,"window":"2h"}`, ``},
		{`{"window":{"interval":0,"unit":"s"}}`, `{"rotate":null,"window":"0s"}`, ``},
		// one of the two: an empty value is written (the Perl deflate returns "")
		{`{"window":{"interval":2}}`, `{"rotate":null,"window":""}`, ``},
		{`{"window":{"unit":"D"}}`, `{"rotate":null,"window":""}`, ``},
		{`{"window":{}}`, `{"rotate":null,"window":null}`, ``},
		{`{"window":{"interval":"","unit":null}}`, `{"rotate":null,"window":null}`, ``},
		{`{"window":null}`, `{"rotate":null,"window":null}`, ``},
		{`{"window":""}`, `{"rotate":null,"window":null}`, ``},
		{`{"window":{"interval":"x","unit":"D"}}`, ``,
			`[{"field":"window.interval","message":"Value must be an integer Value must be a positive integer x does not match"}]`},
		{`{"window":{"interval":-2,"unit":"D"}}`, ``,
			`[{"field":"window.interval","message":"Value must be a positive integer -2 does not match"}]`},
		{`{"window":{"interval":2,"unit":"Q"}}`, ``,
			`[{"field":"window.unit","message":"'Q' is not a valid value Q does not match"}]`},
		{`{"window":{"interval":"x","unit":"Q"},"batch":"b"}`, ``,
			`[{"field":"batch","message":"Value must be an integer Value must be a positive integer"},` +
				`{"field":"window.interval","message":"Value must be an integer Value must be a positive integer x does not match"},` +
				`{"field":"window.unit","message":"'Q' is not a valid value Q does not match"}]`},
		// the stored form is accepted too (Perl dies on a string)
		{`{"window":"2D"}`, `{"rotate":null,"window":"2D"}`, ``},
		{`{"window":" 10s "}`, `{"rotate":null,"window":"10s"}`, ``},
		{`{"window":"2Q"}`, ``, `[{"field":"window","message":"Value must be an object"}]`},
		{`{"window":"-2D"}`, ``, `[{"field":"window","message":"Value must be an object"}]`},
		{`{"window":"2D3h"}`, ``, `[{"field":"window","message":"Value must be an object"}]`},
		{`{"window":[1,"D"]}`, ``, `[{"field":"window","message":"Value must be an object"}]`},
		{`{"window":{"interval":[1],"unit":"D"}}`, ``, `[{"field":"window.interval","message":"Field must contain a single value"}]`},
		// a FormatOnly field is ignored; a Toggle missing from the request is
		// undef (pfappserver::Form::Field::Toggle input_without_param)
		{`{"description":"new"}`, `{"rotate":null}`, ``},
	}

	for _, tt := range tests {
		value, errs := fieldsTestSchema.Validate(decode(t, tt.params).(map[string]any))
		if tt.errors != "" {
			if value != nil || !reflect.DeepEqual(toJSON(t, errs), decode(t, tt.errors)) {
				g, _ := json.Marshal(errs)
				t.Errorf("%s: errors %s, want %s", tt.params, g, tt.errors)
			}

			continue
		}

		if errs != nil || !reflect.DeepEqual(toJSON(t, value), decode(t, tt.value)) {
			g, _ := json.Marshal(value)
			e, _ := json.Marshal(errs)
			t.Errorf("%s: value %s errors %s, want %s", tt.params, g, e, tt.value)
		}
	}
}

func TestFieldsDurationActions(t *testing.T) {
	window := DurationField("window")
	window.Actions = []Action{
		func(v string) (string, string) {
			if v != "60D" {
				return v, "The window cannot be less than 60D"
			}

			return v, ""
		},
	}
	s := &Schema{Fields: []Field{window}}

	// the actions of a Duration run on its "<interval><unit>" value
	if _, errs := s.Validate(map[string]any{"window": map[string]any{"interval": "1", "unit": "D"}}); !reflect.DeepEqual(errs, []FieldError{{"window", "The window cannot be less than 60D"}}) {
		t.Errorf("errors %v", errs)
	}

	if v, errs := s.Validate(map[string]any{"window": map[string]any{"interval": "60", "unit": "D"}}); errs != nil || v["window"] != "60D" {
		t.Errorf("value %v errors %v", v, errs)
	}

	// not on an incomplete one
	if v, errs := s.Validate(map[string]any{"window": map[string]any{"interval": "60"}}); errs != nil || v["window"] != "" {
		t.Errorf("value %v errors %v", v, errs)
	}
}

func TestFieldsFormat(t *testing.T) {
	s := fieldsTestSchema.WithDefaults(configstore.Item{"rotate": "disabled", "batch": "100", "window": "1W", "description": "default description", "other": "x"})
	tests := []struct {
		item string
		want string
	}{
		// the defaults of the Defaulted fields fill the missing values
		{`{"id":"a"}`, `{"id":"a","description":null,"rotate":"disabled","batch":100,"window":{"interval":1,"unit":"W"},"other":null}`},
		{`{"id":"a","rotate":"yes","batch":"5","window":"3h","description":"d"}`,
			`{"id":"a","description":"d","rotate":"enabled","batch":5,"window":{"interval":3,"unit":"h"},"other":null}`},
		{`{"id":"a","window":""}`, `{"id":"a","description":null,"rotate":"disabled","batch":100,"window":{"interval":null,"unit":null},"other":null}`},
		{`{"id":"a","window":"HASH(0x55db566db840)"}`, `{"id":"a","description":null,"rotate":"disabled","batch":100,"window":{"interval":null,"unit":null},"other":null}`},
		{`{"id":"a","window":"-2D"}`, `{"id":"a","description":null,"rotate":"disabled","batch":100,"window":{"interval":2,"unit":"D"},"other":null}`},
	}

	for _, tt := range tests {
		item := configstore.Item{}
		for k, v := range decode(t, tt.item).(map[string]any) {
			item[k] = v
		}

		if got := toJSON(t, s.Format(item)); !reflect.DeepEqual(got, decode(t, tt.want)) {
			g, _ := json.Marshal(got)
			t.Errorf("%s: got %s, want %s", tt.item, g, tt.want)
		}
	}

	// without a value in the defaults: the inflated undef
	got := toJSON(t, fieldsTestSchema.WithDefaults(nil).Format(configstore.Item{"id": "a"}))
	assertJSON(t, got, `{"id":"a","description":null,"rotate":"disabled","batch":null,"window":{"interval":null,"unit":null},"other":null}`)

	// WithDefaults does not change the schema
	if fieldsTestSchema.Fields[2].Default != nil {
		t.Errorf("WithDefaults changed the schema")
	}
}

const durationUnitsJSON = `[{"text":"seconds","value":"s"},{"text":"minutes","value":"m"},{"text":"hours","value":"h"},` +
	`{"text":"days","value":"D"},{"text":"weeks","value":"W"},{"text":"months","value":"M"},{"text":"years","value":"Y"}]`

func TestFieldsMeta(t *testing.T) {
	s := fieldsTestSchema.WithDefaults(configstore.Item{"rotate": "disabled", "batch": "100", "window": "1W"})
	placeholders := map[string]any{"rotate": "enabled", "window": map[string]any{"interval": int64(2), "unit": "D"}}
	assertJSON(t, toJSON(t, s.Meta(placeholders, true)), `{
		"rotate":{"allow_custom":false,"allowed":[{"text":"enabled","value":"enabled"},{"text":"disabled","value":"disabled"}],
			"default":"disabled","implied":null,"placeholder":"enabled","required":false,"type":"string"},
		"batch":{"default":"100","implied":null,"min_value":0,"placeholder":null,"required":false,"type":"integer"},
		"window":{"default":{"interval":"1","operator":"add","unit":"W"},"implied":null,"placeholder":{"interval":2,"unit":"D"},
			"properties":{
				"interval":{"default":"1","implied":null,"min_value":0,"placeholder":2,"required":false,"type":"integer"},
				"unit":{"allow_custom":false,"allowed":`+durationUnitsJSON+`,"default":"W","implied":null,"placeholder":"D","required":false,"type":"string"}
			},
			"required":false,"type":"object"},
		"other":{"default":null,"implied":null,"placeholder":null,"required":false,"type":"string"}
	}`)

	// no default value: the inflated undef
	m := toJSON(t, fieldsTestSchema.WithDefaults(nil).Meta(nil, true)).(map[string]any)
	assertJSON(t, m["window"].(map[string]any)["default"], `{}`)
	assertJSON(t, m["rotate"].(map[string]any)["default"], `"disabled"`)
	assertJSON(t, m["batch"].(map[string]any)["default"], `null`)
}

// An Obfuscated field (pfappserver::Form::Field::ObfuscatedText) is encrypted
// in the file and decrypted in the items
func TestObfuscatedField(t *testing.T) {
	s := &Schema{Fields: []Field{{Name: "secret", Type: "string", Obfuscated: true}}}
	value, errs := s.Validate(map[string]any{"secret": " s3cret "})
	if errs != nil {
		t.Fatalf("errors %v", errs)
	}

	enc, _ := value["secret"].(string)
	if !strings.HasPrefix(enc, pfcrypt.PREFIX) {
		t.Fatalf("not encrypted: %q", enc)
	}

	if got := s.Format(configstore.Item{"secret": enc})["secret"]; got != "s3cret" {
		t.Errorf("formatted %v, want s3cret", got)
	}

	// an encrypted value is kept as is (bulk_update sends the stored value)
	if value, _ := s.Validate(map[string]any{"secret": enc}); value["secret"] != enc {
		t.Errorf("encrypted again: %v", value["secret"])
	}

	// a plain stored value is shown as is, an undecryptable one is null
	if got := s.Format(configstore.Item{"secret": "plain"})["secret"]; got != "plain" {
		t.Errorf("plain: %v", got)
	}

	if got := s.Format(configstore.Item{"secret": pfcrypt.PREFIX + "data:AAAA,iv:AAAA,tag:AAAA,ad:]"})["secret"]; got != nil {
		t.Errorf("undecryptable: %v, want nil", got)
	}

	// empty deletes, as for the other fields
	if value, _ := s.Validate(map[string]any{"secret": ""}); value["secret"] != nil {
		t.Errorf("empty: %v", value["secret"])
	}
}

// A Select field (HTML::FormHandler::Field::Select): the value must be one of
// the options, a missing one is undef (its input_without_param is empty)
func TestSelectField(t *testing.T) {
	options := func() []Option { return []Option{{Value: "a", Label: "A"}, {Value: "<b>", Label: "B"}} }
	s := &Schema{Fields: []Field{{Name: "pick", Type: "string", Options: options}}}
	tests := []struct {
		params string
		value  string
		errors string
	}{
		{`{"pick":"a"}`, `{"pick":"a"}`, ``},
		{`{"pick":" a "}`, `{"pick":"a"}`, ``},
		{`{"pick":""}`, `{"pick":null}`, ``},
		{`{"pick":null}`, `{"pick":null}`, ``},
		{`{}`, `{"pick":null}`, ``},
		{`{"pick":"z"}`, ``, `[{"field":"pick","message":"'z' is not a valid value"}]`},
		{`{"pick":"<x>"}`, ``, `[{"field":"pick","message":"'&lt;x&gt;' is not a valid value"}]`},
		{`{"pick":["a"]}`, ``, `[{"field":"pick","message":"This field does not take multiple values"}]`},
	}

	for _, tt := range tests {
		value, errs := s.Validate(decode(t, tt.params).(map[string]any))
		if tt.errors != "" {
			if value != nil || !reflect.DeepEqual(toJSON(t, errs), decode(t, tt.errors)) {
				t.Errorf("%s: errors %s, want %s", tt.params, asJSON(errs), tt.errors)
			}

			continue
		}

		if errs != nil || !reflect.DeepEqual(toJSON(t, value), decode(t, tt.value)) {
			t.Errorf("%s: value %s errors %s, want %s", tt.params, asJSON(value), asJSON(errs), tt.value)
		}
	}

	meta := toJSON(t, s.Meta(nil, false)).(map[string]any)["pick"]
	want := decode(t, `{"type":"string","required":false,"placeholder":null,"default":null,"implied":null,`+
		`"allowed":[{"text":"A","value":"a"},{"text":"B","value":"<b>"}],"allow_custom":false}`)
	if !reflect.DeepEqual(meta, want) {
		t.Errorf("meta %s, want %s", asJSON(meta), asJSON(want))
	}

	// map_option drops the empty option of a required field
	r := &Schema{Fields: []Field{{Name: "pick", Type: "string", Required: true, Options: func() []Option {
		return []Option{{Value: "", Label: "None"}, {Value: "a", Label: "A"}}
	}}}}
	meta = toJSON(t, r.Meta(nil, false)).(map[string]any)["pick"]
	if got := asJSON(meta.(map[string]any)["allowed"]); got != `[{"text":"A","value":"a"}]` {
		t.Errorf("required allowed %s", got)
	}
}

// A static placeholder (element_attr, defaults tag) is the OPTIONS
// placeholder when no value is inherited (field_placeholder)
func TestStaticPlaceholder(t *testing.T) {
	s := &Schema{Fields: []Field{{Name: "tpl", Type: "string", Placeholder: strPtr("static")}}}
	if got := s.Meta(nil, false)["tpl"].(map[string]any)["placeholder"]; got != "static" {
		t.Errorf("placeholder %v, want the static one", got)
	}

	if got := s.Meta(map[string]any{"tpl": "inherited"}, false)["tpl"].(map[string]any)["placeholder"]; got != "inherited" {
		t.Errorf("placeholder %v, want the inherited one", got)
	}
}

// A Repeatable of RadiusAttribute: {type, value} objects in the API,
// "<type> = <value>" lines in the file
func TestRadiusAttributesField(t *testing.T) {
	s := &Schema{Fields: []Field{RadiusAttributesField("attrs")}}
	tests := []struct {
		params string
		value  string
		errors string
	}{
		{`{"attrs":[{"type":"A","value":"1"},{"type":" B ","value":" x = y "}]}`, `{"attrs":["A = 1","B = x = y"]}`, ``},
		{`{"attrs":[{"type":"A","value":1,"other":"x"}]}`, `{"attrs":"A = 1"}`, ``},
		{`{"attrs":[]}`, `{"attrs":""}`, ``},
		{`{}`, `{"attrs":""}`, ``},
		{`{"attrs":null}`, `{"attrs":""}`, ``},
		{`{"attrs":"A = 1"}`, `{"attrs":""}`, ``},
		{`{"attrs":{"type":"A","value":"1"}}`, `{"attrs":""}`, ``},
		{`{"attrs":[null,{"type":"","value":" "},"",{"type":"A","value":"1"}]}`, `{"attrs":"A = 1"}`, ``},
		// a string element is a stored line, inflated as the form does
		{`{"attrs":["A = 1","B=x = y"]}`, `{"attrs":["A = 1","B = x = y"]}`, ``},
		{`{"attrs":["no equal sign"]}`, ``, `[{"field":"attrs.0.value","message":"Value field is required"}]`},
		{`{"attrs":[{"type":"A","value":"1"},{"type":"A"},{"value":"1"}]}`, ``,
			`[{"field":"attrs.1.value","message":"Value field is required"},{"field":"attrs.2.type","message":"Type field is required"}]`},
	}

	for _, tt := range tests {
		value, errs := s.Validate(decode(t, tt.params).(map[string]any))
		if tt.errors != "" {
			if value != nil || !reflect.DeepEqual(toJSON(t, errs), decode(t, tt.errors)) {
				t.Errorf("%s: errors %s, want %s", tt.params, asJSON(errs), tt.errors)
			}

			continue
		}

		if errs != nil || !reflect.DeepEqual(toJSON(t, value), decode(t, tt.value)) {
			t.Errorf("%s: value %s errors %s, want %s", tt.params, asJSON(value), asJSON(errs), tt.value)
		}
	}

	// a stored item, as bulk_update merges it: the lists are kept
	if value, errs := s.Validate(map[string]any{"attrs": []string{"A = 1", "B = 2"}}); errs != nil || !reflect.DeepEqual(value["attrs"], []string{"A = 1", "B = 2"}) {
		t.Errorf("stored list: value %s errors %s", asJSON(value), asJSON(errs))
	}

	formats := []struct {
		stored any
		want   string
	}{
		{nil, `null`},
		{"", `[]`},
		{[]string{}, `[]`},
		{"A = 1", `[{"type":"A","value":"1"}]`},
		{[]string{"A=1", "", "B = x = y", "no equal sign", "C ="}, `[{"type":"A","value":"1"},{"type":"B","value":"x = y"},{"type":"no equal sign","value":null},{"type":"C","value":""}]`},
	}

	for _, tt := range formats {
		item := configstore.Item{}
		if tt.stored != nil {
			item["attrs"] = tt.stored
		}

		if got := s.Format(item)["attrs"]; !reflect.DeepEqual(toJSON(t, got), decode(t, tt.want)) {
			t.Errorf("Format %#v: %s, want %s", tt.stored, asJSON(got), tt.want)
		}
	}

	meta := s.Meta(nil, false)["attrs"].(map[string]any)
	if meta["type"] != "array" || !reflect.DeepEqual(meta["default"], []any{}) || meta["item"] == nil {
		t.Errorf("meta %s", asJSON(meta))
	}
}

// A multiple Select: a list of options, a scalar is a list of one, no value
// is an empty list; only the first invalid value is reported
func TestMultipleSelectField(t *testing.T) {
	options := func() []Option { return []Option{{Value: "a", Label: "a"}, {Value: "b", Label: "b"}} }
	s := &Schema{Fields: []Field{{Name: "picks", Type: "array", Options: options, Multiple: true}}}
	tests := []struct {
		params string
		value  string
		errors string
	}{
		{`{"picks":["a","b"]}`, `{"picks":["a","b"]}`, ``},
		{`{"picks":["b","b"]}`, `{"picks":["b","b"]}`, ``},
		{`{"picks":"a"}`, `{"picks":["a"]}`, ``},
		{`{"picks":[" a "]}`, `{"picks":["a"]}`, ``},
		{`{"picks":[]}`, `{"picks":[]}`, ``},
		{`{"picks":""}`, `{"picks":[]}`, ``},
		{`{"picks":null}`, `{"picks":[]}`, ``},
		{`{}`, `{"picks":[]}`, ``},
		{`{"picks":["a","z","<y>"]}`, ``, `[{"field":"picks","message":"'z' is not a valid value"}]`},
		{`{"picks":[null,"a"]}`, ``, `[{"field":"picks","message":"'' is not a valid value"}]`},
		{`{"picks":{"k":"a"}}`, ``, `[{"field":"picks","message":"'{&quot;k&quot;:&quot;a&quot;}' is not a valid value"}]`},
	}

	for _, tt := range tests {
		value, errs := s.Validate(decode(t, tt.params).(map[string]any))
		if tt.errors != "" {
			if value != nil || !reflect.DeepEqual(toJSON(t, errs), decode(t, tt.errors)) {
				t.Errorf("%s: errors %s, want %s", tt.params, asJSON(errs), tt.errors)
			}

			continue
		}

		if errs != nil || !reflect.DeepEqual(toJSON(t, value), decode(t, tt.value)) {
			t.Errorf("%s: value %s errors %s, want %s", tt.params, asJSON(value), asJSON(errs), tt.value)
		}
	}

	// a stored list, as bulk_update merges it
	if value, errs := s.Validate(map[string]any{"picks": []string{"a", "b"}}); errs != nil || !reflect.DeepEqual(value["picks"], []string{"a", "b"}) {
		t.Errorf("stored list: value %s errors %s", asJSON(value), asJSON(errs))
	}

	for _, tt := range []struct {
		stored any
		want   string
	}{
		{nil, `[]`},
		{"a", `["a"]`},
		{[]string{"a", "b"}, `["a","b"]`},
		{[]string{}, `[]`},
	} {
		item := configstore.Item{}
		if tt.stored != nil {
			item["picks"] = tt.stored
		}

		if got := s.Format(item)["picks"]; !reflect.DeepEqual(toJSON(t, got), decode(t, tt.want)) {
			t.Errorf("Format %#v: %s, want %s", tt.stored, asJSON(got), tt.want)
		}
	}

	meta := s.Meta(nil, false)["picks"].(map[string]any)
	item, _ := meta["item"].(map[string]any)
	if meta["type"] != "array" || !reflect.DeepEqual(meta["default"], []any{}) || item == nil || item["allowed"] == nil || meta["allowed"] != nil {
		t.Errorf("meta %s", asJSON(meta))
	}
}

// range_start and range_end (test_ranges): a numeric check after the
// actions, skipped when the field has an error
func TestRangeField(t *testing.T) {
	s := &Schema{Fields: []Field{
		{Name: "both", Type: "string", RangeStart: intPtr(10), RangeEnd: intPtr(20)},
		{Name: "low", Type: "string", RangeStart: intPtr(10)},
		{Name: "high", Type: "string", RangeEnd: intPtr(20)},
		{Name: "int", Type: "integer", Integer: true, Actions: IntegerActions(), RangeStart: intPtr(10)},
	}}
	tests := []struct {
		params string
		errors string
	}{
		{`{"both":"10","low":"10","high":"20"}`, ``},
		{`{"both":" 15abc ","low":"10.5","high":""}`, ``},
		{`{"both":"9"}`, `[{"field":"both","message":"Value must be between 10 and 20"}]`},
		{`{"both":"abc"}`, `[{"field":"both","message":"Value must be between 10 and 20"}]`},
		{`{"low":"9"}`, `[{"field":"low","message":"Value must be greater than or equal to 10"}]`},
		{`{"high":21}`, `[{"field":"high","message":"Value must be less than or equal to 20"}]`},
		{`{"int":"x"}`, `[{"field":"int","message":"Value must be an integer"}]`},
	}

	for _, tt := range tests {
		_, errs := s.Validate(decode(t, tt.params).(map[string]any))
		got := asJSON(errs)
		if tt.errors == "" {
			if errs != nil {
				t.Errorf("%s: errors %s", tt.params, got)
			}

			continue
		}

		if !reflect.DeepEqual(toJSON(t, errs), decode(t, tt.errors)) {
			t.Errorf("%s: errors %s, want %s", tt.params, got, tt.errors)
		}
	}
}

// The OPTIONS of an integer field: field_integer_meta gives its range as
// min_value and max_value, and a numeric default is a number
func TestIntegerRangeMeta(t *testing.T) {
	s := &Schema{Fields: []Field{
		{Name: "port", Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions(), RangeStart: intPtr(1), RangeEnd: intPtr(65535), Defaulted: true, Default: strPtr("514"), DefaultNumber: true},
		{Name: "batch", Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions(), Defaulted: true, Default: strPtr("100")},
		{Name: "high", Type: "integer", Integer: true, Actions: IntegerActions(), RangeEnd: intPtr(20)},
		{Name: "text", Type: "string", RangeStart: intPtr(10), RangeEnd: intPtr(20)},
	}}
	assertJSON(t, toJSON(t, s.Meta(nil, false)), `{
		"port": {"type":"integer","required":false,"default":514,"implied":null,"placeholder":null,"min_value":1,"max_value":65535},
		"batch": {"type":"integer","required":false,"default":"100","implied":null,"placeholder":null,"min_value":0},
		"high": {"type":"integer","required":false,"default":null,"implied":null,"placeholder":null,"max_value":20},
		"text": {"type":"string","required":false,"default":null,"implied":null,"placeholder":null}
	}`)
}
