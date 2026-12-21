package configapi

import (
	"context"
	"testing"
)

// The fixtures in testdata/pki_providers are the responses of the Perl API
// (see replayScenarios).

const pkiProvidersFixtures = "testdata/pki_providers"

func newPkiProvidersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// no scenario uploads a file: they would be written in conf/uploads of
	// the server of the capture
	previousDir, previousSync := UploadsDir, syncUploadedFile
	UploadsDir = t.TempDir()
	syncUploadedFile = func(ctx context.Context, file string) error { return nil }
	t.Cleanup(func() { UploadsDir, syncUploadedFile = previousDir, previousSync })
	pointStore(t, provisioningStore, pkiProvidersFixtures, "provisioning.conf", "")
	return newFixtureEnv(t, NewPkiProviders(nil), pkiProvidersFixtures, "", content)
}

// pkiProvidersDivergences are the scenarios where Go does not do what Perl does,
// and why
var pkiProvidersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940): the empty uploads as empty values; Go keeps the stored files as an update does",
	"bulk_update": "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
}

func TestPkiProvidersScenarios(t *testing.T) {
	replayScenarios(t, pkiProvidersFixtures, pkiProvidersDivergences, newPkiProvidersEnv)
}
