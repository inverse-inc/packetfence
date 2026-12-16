package configapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures in testdata/maintenance_tasks are the responses of the Perl
// API (see replayScenarios), with pfcron.conf.defaults of that server.

const mtFixtures = "testdata/maintenance_tasks"

func newMaintenanceTasksEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewMaintenanceTasks(nil), mtFixtures, "pfcron.conf.defaults", content)
}

func TestMaintenanceTasksReadFixtures(t *testing.T) {
	env := newMaintenanceTasksEnv(t, "")
	check := func(method, path, fixture string) {
		t.Helper()
		_, got, _ := env.do(method, path, "")
		if want := readFixture(t, mtFixtures, fixture); !sameJSON(any(got), want) {
			t.Errorf("%s %s\ngot  %s\nwant %s", method, path, asJSON(got), asJSON(want))
		}
	}

	check("OPTIONS", "/api/v1/config/maintenance_tasks", "options_notype.json")
	check("OPTIONS", "/api/v1/config/maintenance_tasks?type=nope", "options_badtype.json")
	check("GET", "/api/v1/config/maintenance_tasks?limit=1000", "list.json")
	check("GET", "/api/v1/config/maintenance_tasks?limit=1000&raw=1", "list_raw.json")
	entries, err := os.ReadDir(filepath.Join(mtFixtures, "options"))
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != len(maintenanceTaskFields) {
		t.Errorf("%d types in the fixtures, %d in Go", len(entries), len(maintenanceTaskFields))
	}

	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		check("OPTIONS", "/api/v1/config/maintenance_tasks?type="+name, "options/"+e.Name())
		check("GET", "/api/v1/config/maintenance_task/"+name, "get/"+e.Name())
		check("OPTIONS", "/api/v1/config/maintenance_task/"+name, "resource_options/"+e.Name())
	}
}

// mtDivergences are the scenarios where Go does not do what Perl does, and
// why: Perl has a bug. See replayScenarios.
var mtDivergences = map[string]string{
	"bad_type_reads": "PATCH of an item with an unknown type: Perl dies (500), Go answers that the type is required",
	"no_type_reads":  "PATCH of an item without type: Perl dies (500), Go answers that the type is required",
	"bulk_import":    "Perl dies (500) on the Duration string of x3; Go accepts the stored form and writes the validated values",
	"bulk_update":    "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
	"create_00":      "Perl writes HASH(0x...) for the Duration fields missing from the request",
	"create_01":      "Perl writes HASH(0x...) for the Duration fields missing from the request",
	"create_02":      "Perl writes HASH(0x...) for the Duration fields missing from the request",
	"put":            "Perl writes HASH(0x...) for the Duration fields missing from the request",
	"put_custom":     "Perl writes HASH(0x...) for the Duration fields missing from the request",
	"patch_45":       "Perl writes HASH(0x...) for the Duration fields of the new type",
	"patch_10":       "Perl dies (500) on a Duration string; Go accepts the stored form",
	"patch_19":       "Perl dies (500) on a Duration array; Go answers 422",
	"patch_32":       "Perl dies (500) on the cron specs with fields (all is not imported); Go accepts the valid ones",
	"patch_37":       "Perl dies (500) on the cron specs with fields (all is not imported); Go accepts the valid ones",
	"patch_42":       "Perl dies (500) on the cron specs with fields (all is not imported); Go accepts the valid ones",
	"patch_38":       "Perl dies (500) on the cron specs with fields; Go rejects the 6 fields pfcron cannot parse",
	"patch_40":       "Perl dies (500) on the cron specs with fields; Go rejects the specs pfcron cannot parse",
}

func TestMaintenanceTasksScenarios(t *testing.T) {
	replayScenarios(t, mtFixtures, mtDivergences, newMaintenanceTasksEnv)
}

func TestEnvOrDefault(t *testing.T) {
	t.Setenv("CONFIGAPI_TEST_SET", "set.example:1")
	t.Setenv("CONFIGAPI_TEST_EMPTY", "")
	t.Setenv("CONFIGAPI_TEST_APACHE", "${CONFIGAPI_TEST_APACHE}")
	tests := map[string]string{
		`[% ENV.env_or_default("KAFKA_UNSET_FOR_TEST", 'containers-gateway.internal') %]:9095`:            "containers-gateway.internal:9095",
		`[% ENV.env_or_default("CONFIGAPI_TEST_SET", "x") %]`:                                             "set.example:1",
		`[%ENV.env_or_default('CONFIGAPI_TEST_EMPTY','d')%]`:                                              "d",
		`[% ENV.env_or_default("CONFIGAPI_TEST_APACHE", "d") %]`:                                          "d",
		`a [% ENV.env_or_default("CONFIGAPI_TEST_SET", "x") %] b [% ENV.env_or_default("U_NSET", "y") %]`: "a set.example:1 b y",
		// other Template Toolkit expressions are not supported: kept
		`[% foo %]`: `[% foo %]`,
		`plain`:     `plain`,
	}

	for in, want := range tests {
		if got := envOrDefault(in); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestCronSpecAction(t *testing.T) {
	valid := []string{"@every 1m", "@every 1h30m", "@daily", "*/5 * * * *", "0 0 1 jan mon", "1,2,3 * * * *", "* * * * *", "0 3 * * 1-5"}
	// 6 fields pass the Perl check but pfcron (cron.ParseStandard) cannot run them
	invalid := []string{"bad", "0 0 1 1", "61-x * * * *", "0 0 1 1 1 2026", "60 * * * *", "TZ=UTC 0 0 * * *"}
	for _, v := range valid {
		if _, msg := cronSpecAction(v); msg != "" {
			t.Errorf("%q: %s", v, msg)
		}
	}

	for _, v := range invalid {
		if _, msg := cronSpecAction(v); msg != "Cron spec is invalid" {
			t.Errorf("%q is valid", v)
		}
	}
}

func TestMaintenanceTasksRunIsNotRouted(t *testing.T) {
	env := newMaintenanceTasksEnv(t, "")
	// the run action is left to the Perl API
	if h, _, _ := env.router.Lookup("POST", "/api/v1/config/maintenance_task/ip4log_cleanup/run"); h != nil {
		t.Errorf("run must fall through to the Perl API")
	}
}
