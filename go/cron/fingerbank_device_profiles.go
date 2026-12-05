package maint

import (
	"context"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/jsonrpc2"
)

// FingerbankDeviceProfiles fetches the expected communications of the device
// types seen by pfflow (device_communication_profile), through the Perl API
// (pf::fingerbank::update_device_communication_profiles). The admin API marks
// the stored communications a device's profile doesn't expect.
func NewFingerbankDeviceProfiles(config map[string]interface{}) JobSetupConfig {
	return &FingerbankDeviceProfiles{
		Task: SetupTask(config),
	}
}

type FingerbankDeviceProfiles struct {
	Task
}

func (j *FingerbankDeviceProfiles) Run() {
	ctx := context.Background()
	clientApi := jsonrpc2.NewClientFromConfig(ctx)
	// done by pfqueue: the Fingerbank requests don't hold an API worker
	if _, err := clientApi.Call(ctx, "fingerbank_device_profiles", []interface{}{"fork_to_queue", 1}); err != nil {
		log.LogError(ctx, "fingerbank_device_profiles: error calling "+clientApi.Host+": "+err.Error())
	}
}
