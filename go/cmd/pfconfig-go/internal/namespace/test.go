package namespace

import (
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/utils"
)

func BuildTest(data *BuildData) (any, error) {
	tmp, ok := data.Deps["config::FloatingDevices"]
	if !ok {
		return nil, NewErrMissingDep("config::FloatingDevices")
	}
	fdConf, ok := tmp.(*HashData)
	if !ok {
		return nil, utils.NewErrWithHeader("BuildTest config::FloatingDevices", ErrExpectedHashData)
	}
	value := fdConf.Sections["11:22:33:44:55:66"]["ip"]
	return NewScalarData(value), nil
}
