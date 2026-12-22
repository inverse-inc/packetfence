package configapi

import (
	"fmt"
	"slices"
	"sort"
	"testing"
)

// The fixtures in testdata/admin_roles are the responses of the Perl API
// (see replayScenarios).

const adminRolesFixtures = "testdata/admin_roles"

func newAdminRolesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	pointStore(t, rolesStore, adminRolesFixtures, "roles.conf", "roles.conf.defaults")
	return newFixtureEnv(t, NewAdminRoles(nil), adminRolesFixtures, "", content)
}

// adminRolesDivergences are the scenarios where Go does not do what Perl does,
// and why
var adminRolesDivergences = map[string]string{
	"bulk_import": "Perl answers the items as it writes them (#9940): the lists flattened in place; Go answers the validated values",
}

func init() {
	hashOrderFixtures[adminRolesFixtures] = sortAdminRolesHashOrder
}

// sortAdminRolesHashOrder sorts what Perl lists in hash order: the allowed
// lists of OPTIONS and the actions of the built-in admin roles
func sortAdminRolesHashOrder(body any) {
	sortAllowed(body)
	m, _ := body.(map[string]any)
	items, _ := m["items"].([]any)
	for _, i := range items {
		item, _ := i.(map[string]any)
		if a, ok := item["actions"].([]any); ok && slices.Contains(adminRolesBuiltin, fmt.Sprint(item["id"])) {
			sort.Slice(a, func(i, j int) bool { return fmt.Sprint(a[i]) < fmt.Sprint(a[j]) })
		}
	}
}

func TestAdminRolesScenarios(t *testing.T) {
	replayScenarios(t, adminRolesFixtures, adminRolesDivergences, newAdminRolesEnv)
}
