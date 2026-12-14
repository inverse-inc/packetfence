package configapi

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/file_paths"
	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// NewMaintenanceTasks is pf::UnifiedApi::Controller::Config::MaintenanceTasks
// and pf::ConfigStore::Cron. The run action (POST <item>/:id/run) is left to
// the Perl API.
func NewMaintenanceTasks(db **gorm.DB) *Resource {
	types := &TypedSchemas{Field: "type", Types: maintenanceTaskSchemas()}
	res := &Resource{
		Name:       "MaintenanceTasks",
		Collection: "/api/v1/config/maintenance_tasks",
		Item:       "/api/v1/config/maintenance_task",
		Store: &configstore.Store{
			File:              file_paths.CRON_CONFIG_FILE,
			ImportFile:        file_paths.CRON_DEFAULT_CONFIG_FILE,
			PfconfigNamespace: "config::Cron",
		},
		Types: types,
		Hooks: maintenanceTaskHooks{types: types},
	}

	if db != nil {
		res.Audit = GormAuditor(db)
	}

	return res
}

// maintenanceTaskSchemas are the forms of the types: the fields of
// pfappserver::Form::Config::Pfcron then the ones of the type
func maintenanceTaskSchemas() map[string]*Schema {
	schemas := make(map[string]*Schema, len(maintenanceTaskFields))
	for name, fields := range maintenanceTaskFields {
		s := &Schema{Fields: []Field{
			{
				Name: "id", Label: "Pfcron Name", Type: "string", Required: true,
				RequiredMessage: "Please specify the name of the maintenance task",
			},
			// inactive, made active for cleanup_item by form_process_parameters_for_cleanup
			{Name: "description", Type: "string", FormatOnly: true},
			// a Hidden field
			{Name: "type", Type: "string", Required: true, Defaulted: true},
			mtToggle("status"),
			{Name: "schedule", Type: "string", Defaulted: true, Actions: []Action{cronSpecAction}},
		}}
		s.Fields = append(s.Fields, fields...)
		schemas[name] = s
	}

	return schemas
}

type maintenanceTaskHooks struct {
	BaseHooks
	types *TypedSchemas
}

// SchemaFor gives the schema of the type its defaults: default_field_method
// reads the section of the type in pfcron.conf.defaults (config::CronDefault),
// default_type the type
func (h maintenanceTaskHooks) SchemaFor(ctx context.Context, ss *configstore.Session, item configstore.Item) (*Schema, string) {
	s, msg := h.types.Lookup(item)
	if msg != "" {
		return nil, msg
	}

	name, _ := item["type"].(string)
	defaults := configstore.Item{}
	for k, v := range ss.ReadImported(name) {
		// config::CronDefault reads the file with -envsubst
		if str, ok := v.(string); ok {
			v = envOrDefault(str)
		}

		defaults[k] = v
	}

	defaults["type"] = name
	return s.WithDefaults(defaults), ""
}

var envOrDefaultRe = regexp.MustCompile(`\[%\s*ENV\.env_or_default\(\s*(?:"([^"]*)"|'([^']*)')\s*,\s*(?:"([^"]*)"|'([^']*)')\s*\)\s*%\]`)

// envOrDefault renders the [% ENV.env_or_default("NAME", "default") %]
// Template Toolkit expressions of the .defaults files, as pf::IniFiles with
// -envsubst does. The other expressions are kept.
func envOrDefault(s string) string {
	if !strings.Contains(s, "[%") {
		return s
	}

	return envOrDefaultRe.ReplaceAllStringFunc(s, func(expr string) string {
		m := envOrDefaultRe.FindStringSubmatch(expr)
		name, def := m[1]+m[2], m[3]+m[4]
		if v, ok := os.LookupEnv(name); ok && v != "" && v != "${"+name+"}" {
			return v
		}

		return def
	})
}

// The fields of the maintenance task forms (pfappserver::Form::Config::Pfcron
// and its subclasses), all with default_field_method

func mtText(name string) Field {
	return Field{Name: name, Type: "string", Defaulted: true}
}

func mtPosInteger(name string) Field {
	return Field{Name: name, Type: "integer", Integer: true, MinValue: intPtr(0), Actions: PosIntegerActions(), Defaulted: true}
}

func mtToggle(name string) Field {
	return Field{Name: name, Type: "string", Toggle: EnabledDisabled, Defaulted: true}
}

func mtDuration(name string, actions ...Action) Field {
	return Field{Name: name, Duration: true, Defaulted: true, Actions: actions}
}

// saasBillingMinWindow is validate_saas_billing_min_window: in SaaS
// (PF_SAAS), the window cannot be under $SAAS_BILLING_MIN_WINDOW
func saasBillingMinWindow(v string) (string, string) {
	if !isEnabled(os.Getenv("PF_SAAS")) {
		return v, ""
	}

	if normalizeTime(v) < normalizeTime(saasBillingMinWindowValue) {
		return v, "The window cannot be less than " + saasBillingMinWindowValue
	}

	return v, ""
}

// saasBillingMinWindowValue is $pf::constants::config::SAAS_BILLING_MIN_WINDOW
const saasBillingMinWindowValue = "60D"

var (
	normalizeTimeIntRe = regexp.MustCompile(`^\d+$`)
	normalizeTimeRe    = regexp.MustCompile(`^(\d+)([smhDWMY])`)
	timeUnitSeconds    = map[string]int64{"s": 1, "m": 60, "h": 3600, "D": 86400, "W": 7 * 86400, "M": 30 * 86400, "Y": 365 * 86400}
)

// normalizeTime is pf::util::normalize_time, in seconds
func normalizeTime(v string) int64 {
	if normalizeTimeIntRe.MatchString(v) {
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}

	m := normalizeTimeRe.FindStringSubmatch(v)
	if m == nil {
		return 0
	}

	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n * timeUnitSeconds[m[2]]
}

// The cron spec check of pfappserver::Form::Config::Pfcron::validate_schedule

var (
	cronDescRe    = regexp.MustCompile(`(@(?:annually|yearly|monthly|weekly|daily|hourly))|(@every (?:\d+(?:ns|us|µs|ms|s|m|h))+)`)
	cronSingleRe  = regexp.MustCompile(`^(?:(?:\d+(-\d+)?(/\d+)?))|((/\d+))$`)
	cronMonthlyRe = regexp.MustCompile(`^(?:(?:\d+|(?i:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec))(-(\d+|(?i:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)))?(/\d+))?|(/\d+)$`)
	cronDowRe     = regexp.MustCompile(`^(?:(?:\d+|(?i:sun|mon|tue|wed|thu|fri|sat))(-(\d+|(?i:sun|mon|tue|wed|thu|fri|sat)))?(/\d+))?|(/\d+)$`)
)

// checkCronSpec is check_cron_spec. The Perl version dies on the specs with
// fields (all is not imported): this is what it is meant to do.
func checkCronSpec(spec string) bool {
	if cronDescRe.MatchString(spec) {
		return true
	}

	parts := strings.Fields(spec)
	if len(parts) < 5 || len(parts) > 6 {
		return false
	}

	for _, p := range parts[:len(parts)-2] {
		if !checkCronSpecPart(p, cronSingleRe) {
			return false
		}
	}

	return checkCronSpecPart(parts[len(parts)-2], cronMonthlyRe) && checkCronSpecPart(parts[len(parts)-1], cronDowRe)
}

func checkCronSpecPart(part string, re *regexp.Regexp) bool {
	if part == "*" || part == "?" {
		return true
	}

	for _, p := range strings.Split(part, ",") {
		if !re.MatchString(p) {
			return false
		}
	}

	return true
}

// cronSpecAction is validate_schedule. The spec must also be one pfcron can
// run: it parses the schedules with cron.ParseStandard and skips a task with
// an invalid one.
func cronSpecAction(v string) (string, string) {
	if !checkCronSpec(v) {
		return v, "Cron spec is invalid"
	}

	if _, err := cron.ParseStandard(v); err != nil {
		return v, "Cron spec is invalid"
	}

	return v, ""
}
