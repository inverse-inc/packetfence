package configapi

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/file_paths"
	"github.com/inverse-inc/packetfence/go/switchtypes"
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
	return sectionsUsing(profilesStore, field, id, profileListSeparatorRe)
}

// provisioningStore is pf::ConfigStore::Provisioning
var provisioningStore = &configstore.Store{
	File: file_paths.PROVISIONING_CONFIG_FILE,
}

// provisionersUsing is the provisioners of isInProvisioning
// (resource::ProvisioningReverseLookup, built by config::Provisioning): the
// provisioners with id as the value of their field
func provisionersUsing(field, id string) ([]string, error) {
	return sectionsUsing(provisioningStore, field, id, nil)
}

// sectionsUsing is the sections of store with id in their field: its value,
// or one of the values split by separator
func sectionsUsing(store *configstore.Store, field, id string, separator *regexp.Regexp) ([]string, error) {
	ss, err := store.Open(context.Background(), false)
	if err != nil {
		return nil, err
	}
	defer ss.Close()

	var users []string
	for _, section := range ss.IDs() {
		value, _ := ss.ReadRaw(section, "")[field].(string)
		if separator == nil {
			if value == id {
				users = append(users, section)
			}
			continue
		}

		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}

		for _, v := range separator.Split(value, -1) {
			if v == id {
				users = append(users, section)
				break
			}
		}
	}

	return users, nil
}

// domainsStore is pf::ConfigStore::Domain
var domainsStore = &configstore.Store{
	File: file_paths.DOMAIN_CONFIG_FILE,
}

// sourceOptions are the authentication sources of these types, sorted (the
// keys of the resource::authentication_sources_* hashes)
func sourceOptions(types ...string) []Option {
	ss, err := authenticationStore.Open(context.Background(), false)
	if err != nil {
		log.LoggerWContext(context.Background()).Error("Unable to read the authentication sources: " + err.Error())
		return nil
	}
	defer ss.Close()

	options := []Option{}
	for _, id := range ss.IDs() {
		if strings.Contains(id, " ") {
			// a rule: "<source> rule <name>"
			continue
		}

		t, _ := ss.ReadRaw(id, "")["type"].(string)
		for _, want := range types {
			if t == want {
				options = append(options, Option{Value: id, Label: id})
				break
			}
		}
	}

	sort.Slice(options, func(i, j int) bool { return options[i].Value < options[j].Value })
	return options
}

// templateSwitchesStore is pf::ConfigStore::TemplateSwitch, the template
// switches of the switch types
var templateSwitchesStore = &configstore.Store{
	File:       file_paths.TEMPLATE_SWITCHES_CONFIG_FILE,
	ImportFile: file_paths.TEMPLATE_SWITCHES_DEFAULT_CONFIG_FILE,
}

// switchTypeOptions is pf::SwitchFactory::form_options: the switch types
// grouped by vendor, sorted, the switch modules (switchtypes.VendorTypes)
// and the template switches (the ::VENDORS of config::TemplateSwitches)
func switchTypeOptions() []Option {
	vendors := map[string][]Option{}
	for vendor, types := range switchtypes.VendorTypes {
		for _, t := range types {
			vendors[vendor] = append(vendors[vendor], Option{Value: t.Value, Label: t.Label, Extra: map[string]any{
				"supports": stringsToAny(t.Supports), "driver_id": t.DriverID,
			}})
		}
	}

	ss, err := templateSwitchesStore.Open(context.Background(), false)
	if err != nil {
		log.LoggerWContext(context.Background()).Error("Unable to read the template switches: " + err.Error())
	} else {
		defer ss.Close()
		for _, id := range ss.IDs() {
			item := ss.ReadRaw(id, "id")
			// buildEntry of pf::config::builder::template_switches
			supports := append([]string{}, switchtypes.TemplateSupports...)
			// a heredoc is a list of lines
			switch voip := item["voip"].(type) {
			case string:
				if voip != "" {
					supports = append(supports, "RadiusVoip")
				}
			case []string:
				if len(voip) > 0 {
					supports = append(supports, "RadiusVoip")
				}
			}

			sort.Strings(supports)
			driverID, _ := item["driver_id"].(string)
			if driverID == "" {
				driverID = "unknown"
			}

			label, _ := item["description"].(string)
			vendor, _, _ := strings.Cut(id, "::")
			vendors[vendor] = append(vendors[vendor], Option{Value: id, Label: label, Extra: map[string]any{
				"supports": stringsToAny(supports), "is_template": 1, "driver_id": driverID,
			}})
		}
	}

	names := make([]string, 0, len(vendors))
	for vendor := range vendors {
		names = append(names, vendor)
	}

	sort.Strings(names)
	options := make([]Option, 0, len(names))
	for _, vendor := range names {
		types := vendors[vendor]
		sort.SliceStable(types, func(i, j int) bool { return types[i].Value < types[j].Value })
		options = append(options, Option{Label: vendor, Group: types})
	}

	return options
}

func stringsToAny(l []string) []any {
	out := make([]any, 0, len(l))
	for _, s := range l {
		out = append(out, s)
	}

	return out
}
