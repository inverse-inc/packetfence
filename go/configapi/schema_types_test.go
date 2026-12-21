package configapi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/inverse-inc/packetfence/go/config/pfcrypt"

	"github.com/inverse-inc/packetfence/go/configstore"
)

// testdata/fields/golden.json is how the Perl forms handle each field type,
// captured by testdata/fields/capture_fields.pl from testdata/fields/cases.json:
// a form with an id field and the field f of the case (and its sub-fields).
// TestFieldTypesGolden checks that the Go field of each case gives the same
// value or errors (Validate), the same read value (Format) and the same
// OPTIONS meta (Meta).

// fieldTypeCases are the Go fields of the cases
var fieldTypeCases = map[string]Field{
	// the engine: Compound and Repeatable
	"compound_text": {Name: "f", Fields: []Field{
		{Name: "a", Type: "string", Required: true},
		{Name: "b", Type: "string"},
	}},
	"compound_required": {Name: "f", Required: true, Fields: []Field{
		{Name: "a", Type: "string"},
		{Name: "b", Type: "string"},
	}},
	"compound_int": {Name: "f", Fields: []Field{
		{Name: "n", Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions()},
		{Name: "t", Type: "string"},
	}},
	"repeatable_text":     {Name: "f", Contains: &Field{Type: "string"}},
	"repeatable_required": {Name: "f", Required: true, Contains: &Field{Type: "string", Required: true}},
	"repeatable_compound": {Name: "f", Contains: &Field{Fields: []Field{
		{Name: "a", Type: "string", Required: true},
		{Name: "b", Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions()},
	}}},
	"repeatable_integer": {Name: "f", Contains: &Field{Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions()}},
	"repeatable_select":  {Name: "f", Contains: &Field{Type: "string", Options: StaticOptions(Option{Value: "a", Label: "A"}, Option{Value: "b", Label: "B"})}},
	"duration":           DurationField("f"),
	"radius_attributes":  RadiusAttributesField("f"),

	// the simple types
	"ip6":             {Name: "f", Type: "string", Actions: IP6AddressActions()},
	"ip6_accept":      {Name: "f", Type: "string", Actions: IP6AddressActions("any")},
	"ipaddresses":     {Name: "f", Type: "string", Actions: IPAddressesActions()},
	"cidr":            {Name: "f", Type: "string", Actions: CIDRActions()},
	"cidr_accept":     {Name: "f", Type: "string", Actions: CIDRActions("none")},
	"switchid":        {Name: "f", Type: "string", Actions: SwitchIDActions()},
	"switchid_accept": {Name: "f", Type: "string", Actions: SwitchIDActions("default")},
	"regex":           {Name: "f", Type: "string", Actions: RegexActions()},
	"re2":             {Name: "f", Type: "string", Actions: RE2Actions()},
	"json":            {Name: "f", Type: "string", Actions: JSONActions()},
	"ipassigned":      {Name: "f", Type: "string", Actions: IPAssignedActions()},
	"psklength":       {Name: "f", Type: "string", Actions: PSKLengthActions()},
	"path":            {Name: "f", Type: "string", Actions: PathActions("")},
	"path_file":       {Name: "f", Type: "string", Actions: PathActions("file")},
	"path_dir":        {Name: "f", Type: "string", Actions: PathActions("dir")},
	"datepicker":      {Name: "f", Type: "string", Placeholder: strPtr("yyyy-mm-dd"), Actions: DatePickerActions()},
	"uneditable":      {Name: "f", Type: "string"},
	"timepicker":      {Name: "f", Type: "string", Placeholder: strPtr("HH:MM")},
	"text_pf":         {Name: "f", Type: "string"},
	"text_hfh":        {Name: "f", Type: "string"},
	"text_plain":      {Name: "f", Type: "string"},
	"password_pf":     {Name: "f", Type: "string", Placeholder: strPtr("**************")},
	"float":           {Name: "f", Type: "string", Actions: FloatActions(8, 2)},
	"email":           {Name: "f", Type: "string", Actions: EmailActions()},
	"money":           {Name: "f", Type: "string", Actions: MoneyActions()},
	"intrange":        IntRangeField("f", 1, 5),
	"country":         {Name: "f", Type: "string", Options: CountryOptions},
	"selectsuggested": {Name: "f", Type: "string", Options: StaticOptions(Option{Value: "a", Label: "A"}), Suggested: true},

	// the compound types
	"userpass":       UserPassField("f"),
	"userpass_list":  {Name: "f", Type: "array", Contains: fieldPtr(UserPassField(""))},
	"nameval":        {Name: "f", Type: "array", Contains: fieldPtr(NameValField(""))},
	"envvar":         {Name: "f", Type: "array", Contains: fieldPtr(EnvVarField(""))},
	"apiaction":      {Name: "f", Type: "array", Contains: fieldPtr(ApiActionField(""))},
	"switchparam":    {Name: "f", Type: "array", Contains: fieldPtr(SwitchParamField(""))},
	"dhcpanswer":     {Name: "f", Type: "array", Contains: fieldPtr(DHCPAnswerField(""))},
	"radiusanswer":   {Name: "f", Type: "array", Contains: fieldPtr(RadiusAnswerField(""))},
	"personmapping":  {Name: "f", Type: "array", Contains: fieldPtr(PersonMappingField(""))},
	"profilefilter":  {Name: "f", Type: "array", Contains: fieldPtr(ProfileFilterField("", nil))},
	"datetimepicker": DateTimePickerField("f"),
	"filtercondition": FilterConditionField("f", StaticOptions(
		Option{Value: "mac", Label: "mac"},
		Option{Value: "ssid", Label: "ssid", Extra: map[string]any{"siblings": map[string]any{"value": map[string]any{"allowed": []any{}}}}},
	)),
	"pfdetectregexrule":           {Name: "f", Type: "array", Contains: fieldPtr(PfdetectRegexRuleField(""))},
	"fingerbank_device":           FingerbankSelectField("f", FingerbankDevice, true, true),
	"fingerbank_device_options":   FingerbankSelectField("f", FingerbankDevice, true, false),
	"fingerbank_dhcp_fingerprint": FingerbankSelectField("f", FingerbankDHCPFingerprint, false, true),
	"fingerbank_mac_vendor":       FingerbankSelectField("f", FingerbankMACVendor, false, true),
	"pathupload":                  {Name: "f", Type: "string", Upload: &Upload{Namespace: "sources", Suffix: ".crt"}},
	"sourcerule":                  {Name: "f", Type: "array", Contains: fieldPtr(SourceRuleField("", "SQL", RuleClassAuthentication, goldenOptions("trigger", "item.properties.role")))},
	"sourcerule_admin":            {Name: "f", Type: "array", Contains: fieldPtr(SourceRuleField("", "SQL", RuleClassAdministration, goldenOptions("trigger", "item.properties.role")))},
	"trigger": {Name: "f", Type: "array", Contains: fieldPtr(TriggerField("",
		goldenOptions("trigger", "item.properties.role"),
		goldenOptions("trigger", "item.properties.switch"),
		goldenOptions("trigger", "item.properties.switch_group"),
	))},
	"dynamiclist":  {Name: "f", Type: "array", Contains: fieldPtr(ApiActionField(""))},
	"dynamictable": {Name: "f", Type: "array", Contains: &Field{Type: "string"}},
	"portalmoduleaction": {Name: "f", Type: "array", Contains: fieldPtr(PortalModuleActionField("", StaticOptions(
		Option{Value: "set_role", Label: "Role", Extra: map[string]any{"siblings": map[string]any{"type": map[string]any{"allowed_values": []any{
			map[string]any{"text": "default", "value": "default"},
			map[string]any{"text": "guest", "value": "guest"},
		}}}}},
		Option{Value: "set_unreg_date", Label: "set_unregdate"},
		Option{Value: "set_access_duration", Label: "Access duration"},
	)))},
}

// fieldDivergence is a step where Go does not do what Perl does: why, and
// the Go result
type fieldDivergence struct {
	reason string
	want   string
}

const (
	compoundDies     = "Perl dies on a compound input that is not an object (a 500): Go reports it"
	textMultiple     = "a pfappserver Text takes any value, Perl writes an array or an object as ARRAY(0x...) or HASH(0x...): Go accepts a single value"
	switchIDDies     = "the transform of SwitchID dies on an invalid value and Perl gives its error: Go gives the message of the field"
	jsonMessage      = "Perl gives the error of its JSON decoder, with the path of the module: Go gives its own"
	notAnObject      = `{"errors":[{"field":"f","message":"Value must be an object"}]}`
	switchIDError    = `{"errors":[{"field":"f","message":"Value must be an IPv4 address or a mac address"}]}`
	storedRadius     = "the field gives the stored value of its store: \"\" without an attribute, the line of one, the lines of more"
	storedElement    = "a string element is read as a stored value (the merged item of a PATCH), Perl writes it as an empty one"
	rateLimitDefault = "the default_method of rate_limit is a hash, Perl gives it as is (a missing rate_limit is that hash, written as HASH(0x...)): Go has the stored default 0s"
	fingerbankArray  = "a multiple FingerbankSelect with no_options reads the list as an id: Perl dies on valid ids (a 500) and its error shows ARRAY(0x...); Go reads each id"
	storedDuration   = "a stored \"<interval><unit>\" is accepted (the merged item of a PATCH), Perl dies on a string"
)

// metaDivergence is an OPTIONS meta where Go does not do what Perl does: why,
// and the values Go has instead, by their dotted path in the meta
type metaDivergence struct {
	reason string
	set    map[string]string
}

// hashOrderOptions are the cases with options in hash order in Perl
var hashOrderOptions = map[string]bool{"trigger": true, "sourcerule": true, "sourcerule_admin": true}

var metaDivergences = map[string]metaDivergence{
	"pfdetectregexrule": {rateLimitDefault, map[string]string{
		"item.properties.rate_limit.default":                     `{"interval":"0","operator":"add","unit":"s"}`,
		"item.properties.rate_limit.properties.interval.default": `"0"`,
	}},
}

// uploadedFiles are the files written under dir, by path: their bytes as
// the characters Perl reads
func uploadedFiles(t *testing.T, dir string) map[string]any {
	files := map[string]any{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}

		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		runes := make([]rune, len(b))
		for i, c := range b {
			runes[i] = rune(c)
		}

		files[strings.TrimPrefix(path, dir+"/")] = string(runes)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// goldenOptions are the options of a field of the meta of a case: the
// options of the configuration of the server it was captured on
func goldenOptions(name, path string) func() []Option {
	return func() []Option {
		var golden map[string]struct {
			Meta map[string]any `json:"meta"`
		}

		b, err := os.ReadFile("testdata/fields/golden.json")
		if err != nil {
			panic(err)
		}

		if err := json.Unmarshal(b, &golden); err != nil {
			panic(err)
		}

		var v any = golden[name].Meta
		for _, p := range strings.Split(path, ".") {
			v = v.(map[string]any)[p]
		}

		options := []Option{}
		for _, a := range v.(map[string]any)["allowed"].([]any) {
			a := a.(map[string]any)
			options = append(options, Option{Value: a["value"].(string), Label: a["text"].(string)})
		}

		return options
	}
}

// sortAllowed sorts the allowed of the meta m by value: Perl lists the
// options of a hash in hash order
func sortAllowed(m any) {
	switch m := m.(type) {
	case map[string]any:
		for k, v := range m {
			if a, ok := v.([]any); ok && k == "allowed" {
				sort.Slice(a, func(i, j int) bool {
					return fmt.Sprint(a[i].(map[string]any)["value"]) < fmt.Sprint(a[j].(map[string]any)["value"])
				})
			}

			sortAllowed(v)
		}
	case []any:
		for _, v := range m {
			sortAllowed(v)
		}
	}
}

// setPath sets the value at path in the decoded JSON v
func setPath(v any, path []string, value any) {
	m := v.(map[string]any)
	if len(path) == 1 {
		m[path[0]] = value
		return
	}

	setPath(m[path[0]], path[1:], value)
}

var fieldDivergences = map[string]fieldDivergence{
	// the compound types: a string element of a list is a stored value (the
	// merged item of a PATCH), Perl keeps it as an empty object
	"envvar/validate/4":        {storedElement, `{"exists":true,"value":["A=1"]}`},
	"apiaction/validate/4":     {storedElement, `{"exists":true,"value":["modify_node: mac, $mac"]}`},
	"personmapping/validate/3": {storedElement, `{"exists":true,"value":["email:mail"]}`},
	"switchparam/validate/3":   {storedElement, `{"errors":[{"field":"f.0.type","message":"'_RoleMap' is not a valid value"}]}`},
	"profilefilter/validate/10": {"the time filters are checked by Time::Period: the validator of the type is given by the resource",
		`{"exists":true,"value":["time:junk"]}`},
	"pfdetectregexrule/validate/7": {rateLimitDefault, `{"exists":true,"value":[{"actions":[],"ip_mac_translation":null,"last_if_match":null,"name":"r1","regex":"x"}]}`},
	"pfdetectregexrule/format/1": {rateLimitDefault,
		`{"value":[{"actions":null,"ip_mac_translation":"enabled","last_if_match":null,"name":"r1","rate_limit":{"interval":"0","unit":"s"},"regex":"x"}]}`},
	"fingerbank_device/validate/0": {fingerbankArray, `{"exists":true,"value":["1","2"]}`},
	"fingerbank_device/validate/1": {fingerbankArray, `{"exists":true,"value":["2","1"]}`},
	"fingerbank_device/validate/2": {fingerbankArray, `{"errors":[{"field":"f","message":"'999999999' is not a valid value '999999999' is not found"}]}`},
	"fingerbank_device/validate/5": {fingerbankArray, `{"errors":[{"field":"f","message":"'L1' is not a valid value 'L1' is not found"}]}`},
	"fingerbank_device/validate/6": {fingerbankArray, `{"errors":[{"field":"f","message":"'nope' is not a valid value 'nope' is not found"}]}`},
	"trigger/validate/12":          {storedElement, `{"exists":true,"value":["mac::a"]}`},
	"sourcerule_admin/validate/5":  {textMultiple, `{"errors":[{"field":"f.0.actions.0.type","message":"'set_tenant_id' is not a valid value"},{"field":"f.0.actions.0.value","message":"Field must contain a single value"}]}`},
	"pathupload/validate/5":        {"Perl writes the decoded address of the list (ARRAY(0x...)) then reports it: Go reports it", `{"errors":[{"field":"f","message":"Field must contain a single value"}],"files":{}}`},
	"portalmoduleaction/format/5": {"Perl dies on a stored action without arguments: Go reads it as unset",
		`{"value":[{"type":null,"value":null}]}`},

	"compound_text/validate/8":       {compoundDies, notAnObject},
	"compound_text/validate/9":       {compoundDies, notAnObject},
	"compound_text/validate/11":      {compoundDies, notAnObject},
	"compound_text/validate/5":       {textMultiple, `{"errors":[{"field":"f.a","message":"Field must contain a single value"}]}`},
	"compound_text/format/2":         {"Perl dies on a stored value that is not a hash: Go reads it as unset", `{"value":null}`},
	"repeatable_text/validate/5":     {textMultiple, `{"errors":[{"field":"f.0","message":"Field must contain a single value"}]}`},
	"repeatable_text/validate/6":     {textMultiple, `{"errors":[{"field":"f.0","message":"Field must contain a single value"}]}`},
	"repeatable_compound/validate/4": {"Perl keeps a string element as an empty object: Go reports it", `{"errors":[{"field":"f.0","message":"Value must be an object"}]}`},
	"text_plain/validate/1":          {textMultiple, `{"errors":[{"field":"f","message":"Field must contain a single value"}]}`},
	"text_plain/validate/2":          {textMultiple, `{"errors":[{"field":"f","message":"Field must contain a single value"}]}`},
	"text_pf/validate/2":             {textMultiple, `{"errors":[{"field":"f","message":"Field must contain a single value"}]}`},
	"repeatable_integer/validate/1":  {"Perl keeps a JSON number as a number in the form value: Go gives the string it stores", `{"exists":true,"value":["2","3"]}`},
	"duration/validate/1":            {storedDuration, `{"exists":true,"value":"5m"}`},
	"duration/validate/8":            {"Perl dies on a string: Go reports it", notAnObject},
	"radius_attributes/validate/0":   {storedRadius, `{"exists":true,"value":"Reply-Message = x"}`},
	"radius_attributes/validate/1":   {storedRadius, `{"exists":true,"value":""}`},
	"radius_attributes/validate/4":   {storedRadius, `{"exists":true,"value":""}`},
	"switchid/validate/7":            {switchIDDies, switchIDError},
	"switchid/validate/10":           {switchIDDies, switchIDError},
	"switchid/validate/11":           {switchIDDies, switchIDError},
	"switchid/validate/14":           {switchIDDies, switchIDError},
	"switchid/validate/15":           {switchIDDies, switchIDError},
	"switchid/validate/16":           {switchIDDies, switchIDError},
	"switchid/validate/17":           {switchIDDies, switchIDError},
	"switchid_accept/validate/1":     {switchIDDies, switchIDError},
	"json/validate/2":                {jsonMessage, `{"errors":[{"field":"f","message":"JSON text must be an object or array"}]}`},
	"json/validate/3":                {jsonMessage, `{"errors":[{"field":"f","message":"JSON text must be an object or array"}]}`},
	"json/validate/4":                {jsonMessage, `{"errors":[{"field":"f","message":"malformed JSON string: invalid character 'a' looking for beginning of value"}]}`},
	"json/validate/5":                {jsonMessage, `{"errors":[{"field":"f","message":"malformed JSON string: invalid character 'a' looking for beginning of object key string"}]}`},
	"json/validate/6":                {jsonMessage, `{"errors":[{"field":"f","message":"JSON text must be an object or array"}]}`},
}

type fieldCaseDef struct {
	Name     string           `json:"name"`
	Uploads  string           `json:"uploads"`
	Validate []map[string]any `json:"validate"`
	Format   []map[string]any `json:"format"`
}

type fieldGolden struct {
	Meta     any              `json:"meta"`
	Validate []map[string]any `json:"validate"`
	Format   []map[string]any `json:"format"`
}

func TestFieldTypesGolden(t *testing.T) {
	fingerbankFixture(t)
	previousDir, previousSync := UploadsDir, syncUploadedFile
	syncUploadedFile = func(ctx context.Context, file string) error { return nil }
	t.Cleanup(func() { UploadsDir, syncUploadedFile = previousDir, previousSync })
	var cases []fieldCaseDef
	readJSONFile(t, "testdata/fields/cases.json", &cases)
	var golden map[string]fieldGolden
	readJSONFile(t, "testdata/fields/golden.json", &golden)
	seen := map[string]bool{}
	for _, c := range cases {
		f, ok := fieldTypeCases[c.Name]
		if !ok {
			t.Errorf("%s: no Go field", c.Name)
			continue
		}

		g, ok := golden[c.Name]
		if !ok {
			t.Errorf("%s: not captured", c.Name)
			continue
		}

		s := &Schema{Fields: []Field{{Name: "id", Type: "string"}, f}}
		check := func(step string, got map[string]any, want map[string]any) {
			seen[step] = true
			got = decrypted(normalizeJSON(t, got)).(map[string]any)
			if d, ok := fieldDivergences[step]; ok {
				if reflect.DeepEqual(got, want) {
					t.Errorf("%s: no longer diverges from Perl (%s)", step, d.reason)
				}

				want = decode(t, d.want).(map[string]any)
			}

			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s:\n got  %s\n want %s", step, asJSON(got), asJSON(want))
			}
		}

		for i, params := range c.Validate {
			p := map[string]any{"id": "x"}
			for k, v := range params {
				p[k] = v
			}

			uploads := ""
			if c.Uploads != "" {
				uploads = t.TempDir()
				UploadsDir = uploads
			}

			value, errs := s.Validate(p)
			got := map[string]any{}
			if errs != nil {
				sort.Slice(errs, func(i, j int) bool { return errs[i].Field < errs[j].Field })
				got["errors"] = errs
			} else {
				v, exists := value["f"]
				if path, ok := v.(string); ok && uploads != "" {
					// the directory of the capture
					v = c.Uploads + strings.TrimPrefix(path, uploads)
				}

				got["exists"], got["value"] = exists, v
			}

			if uploads != "" {
				got["files"] = uploadedFiles(t, uploads)
			}

			check(fmt.Sprintf("%s/validate/%d", c.Name, i), got, g.Validate[i])
		}

		for i, item := range c.Format {
			check(fmt.Sprintf("%s/format/%d", c.Name, i), map[string]any{"value": s.Format(configstore.Item(storedItem(item)))["f"]}, g.Format[i])
		}

		gotMeta := normalizeJSON(t, s.Meta(nil, false)["f"])
		wantMeta := g.Meta
		if d, ok := metaDivergences[c.Name]; ok {
			seen[c.Name+"/meta"] = true
			if reflect.DeepEqual(gotMeta, wantMeta) {
				t.Errorf("%s/meta: no longer diverges from Perl (%s)", c.Name, d.reason)
			}

			wantMeta = decode(t, asJSON(wantMeta))
			for path, v := range d.set {
				setPath(wantMeta, strings.Split(path, "."), decode(t, v))
			}
		}

		if hashOrderOptions[c.Name] {
			wantMeta = decode(t, asJSON(wantMeta))
			sortAllowed(gotMeta)
			sortAllowed(wantMeta)
		}

		if !reflect.DeepEqual(gotMeta, wantMeta) {
			t.Errorf("%s/meta:\n got  %s\n want %s", c.Name, asJSON(gotMeta), asJSON(wantMeta))
		}
	}

	for name := range metaDivergences {
		if !seen[name+"/meta"] {
			t.Errorf("%s: meta divergence of no case", name)
		}
	}

	for step := range fieldDivergences {
		if !seen[step] {
			t.Errorf("%s: divergence of no step", step)
		}
	}
}

// storedItem is a stored item of a case: the values as configstore gives
// them, strings and lists of strings
func storedItem(item map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range item {
		if list, ok := v.([]any); ok {
			strs := make([]string, 0, len(list))
			for _, e := range list {
				if s, ok := e.(string); ok {
					strs = append(strs, s)
				}
			}

			if len(strs) == len(list) {
				out[k] = strs
				continue
			}
		}

		out[k] = v
	}

	return out
}

// decrypted replaces the encrypted values (random) by their plain value, as
// capture_fields.pl does
func decrypted(v any) any {
	switch v := v.(type) {
	case string:
		if strings.HasPrefix(v, pfcrypt.PREFIX) {
			plain, err := pfcrypt.PfDecrypt(v)
			if err != nil {
				return v
			}

			return pfcrypt.PREFIX + string(plain) + "]"
		}
	case map[string]any:
		for k, e := range v {
			v[k] = decrypted(e)
		}
	case []any:
		for i, e := range v {
			v[i] = decrypted(e)
		}
	}

	return v
}

// normalizeJSON is v through JSON: the types of decoded JSON
func normalizeJSON[T any](t *testing.T, v T) T {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}

	return out
}

func readJSONFile(t *testing.T, file string, v any) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %s", file, err)
	}
}
