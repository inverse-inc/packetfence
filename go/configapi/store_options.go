package configapi

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/file_paths"
)

// storeIDOptions are the ids of the sections of store, the imported ones
// included, as options: the options_ methods of the forms built from
// pf::ConfigStore::readAllIds. what names the items in the error log.
func storeIDOptions(store *configstore.Store, what string) []Option {
	ss, err := store.Open(context.Background(), false)
	if err != nil {
		log.LoggerWContext(context.Background()).Error("Unable to read the " + what + ": " + err.Error())
		return nil
	}
	defer ss.Close()

	ids := ss.IDs()
	options := make([]Option, 0, len(ids))
	for _, id := range ids {
		options = append(options, Option{Value: id, Label: id})
	}

	return options
}

// rolesStore is pf::ConfigStore::Roles
var rolesStore = &configstore.Store{
	File:       file_paths.ROLES_CONFIG_FILE,
	ImportFile: file_paths.ROLES_DEFAULT_CONFIG_FILE,
}

// roleOptions are the roles sorted by name, the options of the role fields
// (pfappserver::Role::Form::RolesAttribute)
func roleOptions() []Option {
	options := storeIDOptions(rolesStore, "roles")
	sort.Slice(options, func(i, j int) bool { return options[i].Value < options[j].Value })
	return options
}

// profilesStore is pf::ConfigStore::Profile
var profilesStore = &configstore.Store{
	File:           file_paths.PROFILES_CONFIG_FILE,
	ImportFile:     file_paths.PROFILES_DEFAULT_CONFIG_FILE,
	DefaultSection: "default",
}

var profileListSeparatorRe = regexp.MustCompile(`\s*,\s*`)

// profilesUsing is the profiles of pf::ConfigStore::Role::ReverseLookup's
// isInProfile (resource::ProfileReverseLookup, built by config::Profiles):
// the connection profiles listing id in their field, with the values they
// inherit from the default profile
func profilesUsing(field, id string) ([]string, error) {
	ss, err := profilesStore.Open(context.Background(), false)
	if err != nil {
		return nil, err
	}
	defer ss.Close()

	var users []string
	for _, profile := range ss.IDs() {
		value, _ := ss.ReadRaw(profile, "")[field].(string)
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}

		for _, v := range profileListSeparatorRe.Split(value, -1) {
			if v == id {
				users = append(users, profile)
				break
			}
		}
	}

	return users, nil
}
