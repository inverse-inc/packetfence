package uiplugins

import (
	"os"
	"sync/atomic"
	"testing"
)

// The tests register plugins without giving each one a folder: the folder
// every plugin needs (FolderInstalled) is only required by the tests of it,
// which call requireFolders.
var foldersRequired atomic.Bool

func requireFolders(t *testing.T) {
	foldersRequired.Store(true)
	t.Cleanup(func() { foldersRequired.Store(false) })
}

func TestMain(m *testing.M) {
	installed := FolderInstalled
	FolderInstalled = func(name string) bool { return !foldersRequired.Load() || installed(name) }
	os.Exit(m.Run())
}
