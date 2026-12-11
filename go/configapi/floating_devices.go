package configapi

import (
	"regexp"

	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/file_paths"
	"gorm.io/gorm"
)

var taggedVlanRe = regexp.MustCompile(`^(\d+,)*\d+$`)

// FloatingDeviceSchema is pfappserver::Form::Config::FloatingDevice
var FloatingDeviceSchema = &Schema{
	Fields: []Field{
		{
			Name:            "id",
			Label:           "MAC Address",
			Type:            "string",
			Required:        true,
			RequiredMessage: "Please specify the MAC address of the floating device.",
			Pattern: map[string]string{
				"message": "Mac Address",
				"regex":   "[0-9A-Fa-f][0-9A-Fa-f](:[0-9A-Fa-f][0-9A-Fa-f]){5}",
			},
			Actions: MACAddressActions(),
		},
		{
			Name:    "ip",
			Label:   "IP Address",
			Type:    "string",
			Actions: IPAddressActions(),
		},
		{
			Name:     "pvid",
			Label:    "Native VLAN",
			Type:     "integer",
			Required: true,
			Integer:  true,
			MinValue: intPtr(0),
			Actions:  PosIntegerActions(),
		},
		{
			Name:     "trunkPort",
			Label:    "Trunk Port",
			Type:     "string",
			Checkbox: true,
		},
		{
			Name:  "taggedVlan",
			Label: "Tagged VLANs",
			Type:  "string",
		},
	},
	// some tagged VLANs are required on a trunk port
	CrossValidate: func(value configstore.Item, addError func(field, message string)) {
		if value["trunkPort"] != "yes" {
			return
		}

		if v, _ := value["taggedVlan"].(string); !taggedVlanRe.MatchString(v) {
			addError("taggedVlan", "Please specify the VLANs to be tagged on the port.")
		}
	},
}

// NewFloatingDevices is the floating devices resource,
// pf::UnifiedApi::Controller::Config::FloatingDevices and
// pf::ConfigStore::FloatingDevice
func NewFloatingDevices(db **gorm.DB) *Resource {
	res := &Resource{
		Name:       "FloatingDevices",
		Collection: "/api/v1/config/floating_devices",
		Item:       "/api/v1/config/floating_device",
		Store: &configstore.Store{
			File:              file_paths.FLOATING_DEVICES_CONFIG_FILE,
			PfconfigNamespace: "config::FloatingDevices",
		},
		Schema: FloatingDeviceSchema,
	}

	if db != nil {
		res.Audit = GormAuditor(db)
	}

	return res
}
