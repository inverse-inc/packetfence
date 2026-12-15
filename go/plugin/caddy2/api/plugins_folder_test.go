package api

import "github.com/inverse-inc/packetfence/go/uiplugins"

// the tests register plugins without giving each one a folder
// (uiplugins.FolderInstalled, tested there)
func init() {
	uiplugins.FolderInstalled = func(string) bool { return true }
}
