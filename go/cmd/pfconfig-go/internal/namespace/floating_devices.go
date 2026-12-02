package namespace

import (
	"errors"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/utils"
)

func BuildFloatingDevices(data *BuildData) (any, error) {
	tmp, ok := data.Data.(*HashData)
	if !ok {
		return nil, errors.New("expexted *HashData BuildData.data type")
	}
	conf := NewHashData(tmp.Sections, tmp.SectionsOrdered)
	for _, section := range conf.Sections {
		key, ok := section["trunkPort"]
		if !ok {
			key = "0"
		}
		if utils.IsEnabled(key) {
			section["trunkPort"] = "1"
		} else {
			section["trunkPort"] = "0"
		}
	}
	return conf, nil
}
