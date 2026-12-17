package configapi

import (
	"context"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/configstore"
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
