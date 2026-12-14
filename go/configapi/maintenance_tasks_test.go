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
	"time"

	"github.com/inverse-inc/packetfence/go/admin_api_audit_log"
	"github.com/julienschmidt/httprouter"
)

// The fixtures in testdata/maintenance_tasks are the responses of the Perl
// API, captured on a dev server with capture.py (see make_scenarios.py), with
// pfcron.conf.defaults of that server.

const mtFixtures = "testdata/maintenance_tasks"

func newMaintenanceTasksEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "pfcron.conf")
	if err := os.WriteFile(file, []byte(content), 0664); err != nil {
		t.Fatal(err)
	}

	defaults, err := filepath.Abs(filepath.Join(mtFixtures, "pfcron.conf.defaults"))
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{t: t, syncer: &fakeSyncer{}, router: httprouter.New()}
	env.res = NewMaintenanceTasks(nil)
	env.res.Store.File = file
	env.res.Store.ImportFile = defaults
	env.res.Store.LockDir = dir
	env.res.Store.LockTimeout = 200 * time.Millisecond
	env.res.Store.ConfigVersionFile = filepath.Join(dir, "config_version")
	env.res.Store.Syncer = env.syncer
	env.res.Audit = func(ctx context.Context, l *admin_api_audit_log.AdminApiAuditLog) {
		env.audits = append(env.audits, l)
	}

	env.res.AddToRouter(env.router)
	return env
}

func readFixture(t *testing.T, name string) any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(mtFixtures, name))
	if err != nil {
		t.Fatal(err)
	}

	return decode(t, string(b))
}

// normalize sorts the errors lists: Perl gives them in hash order
func normalize(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			v[k] = normalize(e)
		}

		if errs, ok := v["errors"].([]any); ok {
			sort.Slice(errs, func(i, j int) bool {
				a, _ := json.Marshal(errs[i])
				b, _ := json.Marshal(errs[j])
				return string(a) < string(b)
			})
		}
	case []any:
		for i, e := range v {
			v[i] = normalize(e)
		}
	}

	return v
}

func sameJSON(a, b any) bool {
	return reflect.DeepEqual(normalize(a), normalize(b))
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestMaintenanceTasksReadFixtures(t *testing.T) {
	env := newMaintenanceTasksEnv(t, "")
	check := func(method, path, fixture string) {
		t.Helper()
		_, got, _ := env.do(method, path, "")
		if want := readFixture(t, fixture); !sameJSON(any(got), want) {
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

// parseIni gives the values of an INI file by section, the comments and the
// order do not matter
func parseIni(content string) map[string]map[string]string {
	out := map[string]map[string]string{}
	var section map[string]string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			section = map[string]string{}
			out[strings.Trim(line, "[]")] = section
		default:
			k, v, _ := strings.Cut(line, "=")
			section[k] = v
		}
	}

	return out
}

type mtScenario struct {
	File  string  `json:"file"`
	Steps [][]any `json:"steps"`
}

type mtResult struct {
	Code int `json:"code"`
	Body any `json:"body"`
}

type mtGolden struct {
	Results []mtResult `json:"results"`
	File    string     `json:"file"`
}

// mtDivergences are the scenarios where Go does not do what Perl does, and
// why: Perl has a bug. Their expected results are the Go ones, in
// overrides.json. MT_WRITE_OVERRIDES=1 rewrites that file from the Go
// results: review its diff.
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
	var scenarios map[string]mtScenario
	var golden map[string]mtGolden
	for name, v := range map[string]any{"scenarios.json": &scenarios, "golden.json": &golden} {
		b, err := os.ReadFile(filepath.Join(mtFixtures, name))
		if err != nil {
			t.Fatal(err)
		}

		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}

	names := make([]string, 0, len(scenarios))
	for name := range scenarios {
		names = append(names, name)
	}

	var overrides map[string]mtGolden
	b, err := os.ReadFile(filepath.Join(mtFixtures, "overrides.json"))
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(b, &overrides); err != nil {
		t.Fatal(err)
	}

	write := os.Getenv("MT_WRITE_OVERRIDES") != ""
	written := map[string]mtGolden{}
	sort.Strings(names)
	for _, name := range names {
		s, g := scenarios[name], golden[name]
		why, diverges := mtDivergences[name]
		want := g
		if diverges {
			want = overrides[name]
		}

		env := newMaintenanceTasksEnv(t, s.File)
		var results []mtResult
		samePerl := true
		for i, step := range s.Steps {
			method, path := step[0].(string), step[1].(string)
			body := ""
			if step[2] != nil {
				b, _ := json.Marshal(step[2])
				body = string(b)
			}

			code, got, _ := env.do(method, path, body)
			results = append(results, mtResult{Code: code, Body: got})
			samePerl = samePerl && code == g.Results[i].Code && sameJSON(any(got), g.Results[i].Body)
			if write && diverges {
				continue
			}

			if i >= len(want.Results) || code != want.Results[i].Code || !sameJSON(any(got), want.Results[i].Body) {
				label := fmt.Sprintf("%s step %d: %s %s %s", name, i, method, path, body)
				if diverges {
					label += " (diverges from Perl: " + why + ")"
				}

				var w mtResult
				if i < len(want.Results) {
					w = want.Results[i]
				}

				t.Errorf("%s\ngot  %d %s\nwant %d %s", label, code, asJSON(got), w.Code, asJSON(w.Body))
			}
		}

		file := env.file()
		samePerl = samePerl && reflect.DeepEqual(parseIni(file), parseIni(g.File))
		if diverges {
			written[name] = mtGolden{Results: results, File: file}
			if samePerl {
				t.Errorf("%s: no longer diverges from Perl, remove it from mtDivergences", name)
			}

			if write {
				continue
			}
		}

		if got := parseIni(file); !reflect.DeepEqual(got, parseIni(want.File)) {
			t.Errorf("%s: file\ngot  %v\nwant %v", name, got, parseIni(want.File))
		}
	}

	if write {
		b, _ := json.MarshalIndent(written, "", " ")
		if err := os.WriteFile(filepath.Join(mtFixtures, "overrides.json"), append(b, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}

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
