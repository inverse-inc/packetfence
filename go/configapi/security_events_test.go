package configapi

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/inverse-inc/packetfence/go/configstore"
	"gorm.io/gorm"
)

// The fixtures in testdata/security_events are the responses of the Perl API
// (see replayScenarios), with the roles, the switches, the guest access
// durations of pf.conf and the portal templates of that server
// (templates.txt). Its management address is replaced by 192.0.2.10 in
// golden.json.

const securityEventsFixtures = "testdata/security_events"

func init() {
	hashOrderFixtures[securityEventsFixtures] = sortAllowed
	hashOrderFiles[securityEventsFixtures] = sortTriggerConditions
}

// sortTriggerConditions sorts the conditions of the triggers "(a&b)": Perl
// writes them in hash order
func sortTriggerConditions(ini map[string]map[string]string) {
	for _, section := range ini {
		v, ok := section["trigger"]
		if !ok {
			continue
		}

		triggers := strings.Split(v, ",")
		for i, t := range triggers {
			if inner, ok := strings.CutPrefix(t, "("); ok {
				conditions := strings.Split(strings.TrimSuffix(inner, ")"), "&")
				sort.Strings(conditions)
				triggers[i] = "(" + strings.Join(conditions, "&") + ")"
			}
		}

		section["trigger"] = strings.Join(triggers, ",")
	}
}

// fakeSecurityEventsHost gives the configuration of the server of the
// capture, the commits do not reach the database
func fakeSecurityEventsHost(t *testing.T) {
	t.Helper()
	pointStore(t, rolesStore, securityEventsFixtures, "roles.conf", "roles.conf.defaults")
	pointStore(t, profilesStore, securityEventsFixtures, "profiles.conf", "")
	pointStore(t, pfConfWithDefaults, securityEventsFixtures, "pf.conf", "pf.conf.defaults")

	// the templates of the portal, empty files
	tmp := t.TempDir()
	f, err := os.Open(filepath.Join(securityEventsFixtures, "templates.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	for lines := bufio.NewScanner(f); lines.Scan(); {
		file := filepath.Join(tmp, lines.Text())
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}

	savedTemplates, savedProfileTemplates := captivePortalTemplatesPath, captivePortalProfileTemplatesPath
	captivePortalTemplatesPath = filepath.Join(tmp, "templates")
	captivePortalProfileTemplatesPath = filepath.Join(tmp, "profile-templates")

	savedSwitches, savedGroups := switchListKeys, switchGroupKeys
	switchListKeys = func(context.Context) ([]string, error) {
		return []string{"100.64.0.1", "192.0.2.10", "192.168.0.1", "192.168.0.2", "192.168.1.0/24", "192.168.8.1"}, nil
	}
	switchGroupKeys = func(context.Context) ([]string, error) { return nil, nil }

	// the class table is the security events of the file after a commit:
	// the next id is the highest one plus one
	savedNextID, savedSync, savedClear := securityEventNextID, syncSecurityEventsAfterCommit, fingerbankClearCache
	securityEventNextID = func(ctx context.Context, db **gorm.DB, ss *configstore.Session) any {
		var max int64
		for _, id := range ss.Sections() {
			if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > max {
				max = n
			}
		}

		return max + 1
	}
	syncSecurityEventsAfterCommit = func(context.Context, **gorm.DB, *configstore.Session) {}
	fingerbankClearCache = func(context.Context) {}

	t.Cleanup(func() {
		captivePortalTemplatesPath, captivePortalProfileTemplatesPath = savedTemplates, savedProfileTemplates
		switchListKeys, switchGroupKeys = savedSwitches, savedGroups
		securityEventNextID, syncSecurityEventsAfterCommit, fingerbankClearCache = savedNextID, savedSync, savedClear
	})
}

func newSecurityEventsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeSecurityEventsHost(t)
	return newFixtureEnv(t, NewSecurityEvents(nil), securityEventsFixtures, "security_events.conf.defaults", content)
}

// securityEventsDivergences are the scenarios where Go does not do what Perl
// does, and why
var securityEventsDivergences = map[string]string{
	"bulk_import":          "Perl writes the items as sent (#9940): the lists not flattened, the durations HASH(0x...); Go writes the validated values",
	"bulk_update":          "Perl validates the stored item: its window becomes dynamic (window_dynamic is the stored window), its durations and its triggers (under trigger) are emptied; Go keeps them",
	"create_defaults_desc": "a PATCH without window_dynamic makes the window dynamic in Perl (window_dynamic is the window of the item read); Go keeps the window",
	"custom_reads":         "the first item Perl formats with its cached form, after the start of the API, has its triggers; Go leaves them out of every item of a list",
	"patch_triggers_value": "Perl writes an empty trigger for a trigger given as a string; Go reads it as a stored trigger",
}

func TestSecurityEventsScenarios(t *testing.T) {
	replayScenarios(t, securityEventsFixtures, securityEventsDivergences, newSecurityEventsEnv)
}
