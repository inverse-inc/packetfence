package namespace

import (
	"errors"
	"fmt"
)

func BuildTest(data *BuildData) (any, error) {
	tmp, ok := data.Deps["config::FloatingDevices"]
	if !ok {
		return nil, fmt.Errorf("missing dependency %s", "config::FloatingDevices")
	}
	fdConf, ok := tmp.(*HashData)
	if !ok {
		return nil, errors.New("bad dependency type")
	}
	value := fdConf.Sections["11:22:33:44:55:66"]["ip"]
	return NewScalarData(value), nil
}
