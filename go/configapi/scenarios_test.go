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
	"github.com/inverse-inc/packetfence/go/config/pfcrypt"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/julienschmidt/httprouter"
)

// Fixture replay: a testdata/<resource> directory holds the responses of the
// Perl API, captured on a dev server with testdata/capture.pl from the
// requests of scenarios.json (written by make_scenarios.py).
//
//	scenarios.json  the scenarios: a config file and the requests made on it
//	golden.json     the Perl responses and the config file after each scenario
//	overrides.json  the Go results of the scenarios where Go diverges from Perl

// newFixtureEnv serves res on a temp copy of its config file, with content,
// and the import file importFile of the fixtures directory dir (none when
// empty)
// pointStore points store, read by the options of a field, at file and
// importFile of the fixtures directory dir until the end of the test
func pointStore(t *testing.T, store *configstore.Store, dir, file, importFile string) {
	t.Helper()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}

	saved := *store
	store.File = filepath.Join(abs, file)
	if importFile != "" {
		store.ImportFile = filepath.Join(abs, importFile)
	}

	t.Cleanup(func() { *store = saved })
}

// hashOrderFixtures are the resources whose responses list values in hash
// order in Perl: the function sorts them (sortAllowed for the allowed lists
// of OPTIONS) in the responses of Go and Perl before they are compared
var hashOrderFixtures = map[string]func(body any){}

// hashOrderFiles are the resources whose files have values written in hash
// order by Perl: the function normalizes the parsed files of Go and Perl
// before they are compared
var hashOrderFiles = map[string]func(ini map[string]map[string]string){}

// parseFile is parseIni with the values of hashOrderFiles normalized
func parseFile(dir, content string) map[string]map[string]string {
	ini := parseIni(content)
	if normalize := hashOrderFiles[dir]; normalize != nil {
		normalize(ini)
	}

	return ini
}

func newFixtureEnv(t *testing.T, res *Resource, dir, importFile, content string) *testEnv {
	t.Helper()
	tmp := t.TempDir()
	file := filepath.Join(tmp, filepath.Base(res.Store.File))
	if err := os.WriteFile(file, []byte(content), 0664); err != nil {
		t.Fatal(err)
	}

	env := &testEnv{t: t, syncer: &fakeSyncer{}, router: httprouter.New(), res: res}
	res.Store.File = file
	res.Store.ImportFile = ""
	if importFile != "" {
		abs, err := filepath.Abs(filepath.Join(dir, importFile))
		if err != nil {
			t.Fatal(err)
		}

		res.Store.ImportFile = abs
	}

	res.Store.LockDir = tmp
	res.Store.LockTimeout = 200 * time.Millisecond
	res.Store.ConfigVersionFile = filepath.Join(tmp, "config_version")
	res.Store.Syncer = env.syncer
	res.Audit = func(ctx context.Context, l *admin_api_audit_log.AdminApiAuditLog) {
		env.audits = append(env.audits, l)
	}

	res.AddToRouter(env.router)
	return env
}

func readFixture(t *testing.T, dir, name string) any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}

	return decode(t, string(b))
}

// encrypted is the value an encrypted value (pf_encrypt) compares as: the IV
// is random and the server key is not the one of the tests. The decrypted
// values (GET) are compared.
const encrypted = "PF_ENC[...]"

// normalize sorts the errors lists: Perl gives them in hash order. The
// encrypted values are the same.
func normalize(v any) any {
	switch v := v.(type) {
	case string:
		if strings.HasPrefix(v, pfcrypt.PREFIX) {
			return encrypted
		}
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

// parseIni gives the values of an INI file by section, the comments and the
// order do not matter. The lines of a here-doc value are joined with "\n".
// The line ends are normalized: a "\r" in a value is written by Perl and Go
// but dropped when they read it, it is not compared.
func parseIni(content string) map[string]map[string]string {
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	out := map[string]map[string]string{}
	var section map[string]string
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			section = map[string]string{}
			out[strings.Trim(line, "[]")] = section
		default:
			k, v, _ := strings.Cut(line, "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if eot, ok := strings.CutPrefix(v, "<<"); ok {
				var vals []string
				for i++; i < len(lines) && strings.TrimRight(lines[i], "\r") != eot; i++ {
					vals = append(vals, lines[i])
				}

				v = strings.Join(vals, "\n")
			}

			if strings.HasPrefix(v, pfcrypt.PREFIX) {
				v = encrypted
			}

			section[k] = v
		}
	}

	return out
}

func TestParseIni(t *testing.T) {
	got := parseIni("# c\n[a]\nk = v\nm= <<EOT\nl1\n l2\nEOT\n[b]\nx=\n")
	want := map[string]map[string]string{"a": {"k": "v", "m": "l1\n l2"}, "b": {"x": ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

type scenario struct {
	File  string  `json:"file"`
	Steps [][]any `json:"steps"`
}

type scenarioResult struct {
	Code int `json:"code"`
	Body any `json:"body"`
}

type scenarioGolden struct {
	Results []scenarioResult `json:"results"`
	File    string           `json:"file"`
}

// replayScenarios replays the scenarios of the fixtures directory dir on the
// environments of newEnv and compares the results and the config file with
// the Perl ones of golden.json.
//
// divergences are the scenarios where Go does not do what Perl does, and why:
// their expected results are the Go ones, in overrides.json.
// WRITE_OVERRIDES=1 rewrites that file from the Go results: review its diff.
func replayScenarios(t *testing.T, dir string, divergences map[string]string, newEnv func(t *testing.T, content string) *testEnv) {
	t.Helper()
	var scenarios map[string]scenario
	golden := map[string]scenarioGolden{}
	overrides := map[string]scenarioGolden{}
	for name, v := range map[string]any{"scenarios.json": &scenarios, "golden.json": &golden, "overrides.json": &overrides} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) && name == "overrides.json" {
			continue
		}

		if os.IsNotExist(err) && name == "golden.json" {
			t.Fatalf("%s: no golden.json: capture the Perl responses with testdata/capture.pl (see PORTING.md)", dir)
		}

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

	for name := range divergences {
		if _, ok := scenarios[name]; !ok {
			t.Errorf("divergence %s is not a scenario", name)
		}
	}

	write := os.Getenv("WRITE_OVERRIDES") != ""
	written := map[string]scenarioGolden{}
	sort.Strings(names)
	for _, name := range names {
		s, g := scenarios[name], golden[name]
		why, diverges := divergences[name]
		want := g
		if diverges {
			want = overrides[name]
		}

		env := newEnv(t, s.File)
		var results []scenarioResult
		samePerl := len(g.Results) == len(s.Steps)
		for i, step := range s.Steps {
			method, path := step[0].(string), step[1].(string)
			body := ""
			if step[2] != nil {
				b, _ := json.Marshal(step[2])
				body = string(b)
			}

			code, got, _ := env.do(method, path, body)
			if sortHash := hashOrderFixtures[dir]; sortHash != nil {
				// Perl lists the values of a hash in hash order
				sortHash(got)
				for _, r := range append(append([]scenarioResult{}, g.Results...), want.Results...) {
					sortHash(r.Body)
				}
			}
			results = append(results, scenarioResult{Code: code, Body: got})
			samePerl = samePerl && i < len(g.Results) && code == g.Results[i].Code && sameJSON(any(got), g.Results[i].Body)
			if write && diverges {
				continue
			}

			if i >= len(want.Results) || code != want.Results[i].Code || !sameJSON(any(got), want.Results[i].Body) {
				label := fmt.Sprintf("%s step %d: %s %s %s", name, i, method, path, body)
				if diverges {
					label += " (diverges from Perl: " + why + ")"
				}

				var w scenarioResult
				if i < len(want.Results) {
					w = want.Results[i]
				}

				t.Errorf("%s\ngot  %d %s\nwant %d %s", label, code, asJSON(got), w.Code, asJSON(w.Body))
			}
		}

		file := env.file()
		samePerl = samePerl && reflect.DeepEqual(parseFile(dir, file), parseFile(dir, g.File))
		if diverges {
			written[name] = scenarioGolden{Results: results, File: file}
			if samePerl {
				t.Errorf("%s: no longer diverges from Perl, remove it from the divergences", name)
			}

			if write {
				continue
			}
		}

		if got := parseFile(dir, file); !reflect.DeepEqual(got, parseFile(dir, want.File)) {
			t.Errorf("%s: file\ngot  %q\nwant %q", name, got, parseFile(dir, want.File))
		}
	}

	if write {
		b, _ := json.MarshalIndent(written, "", " ")
		if err := os.WriteFile(filepath.Join(dir, "overrides.json"), append(b, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
}
