package uiplugins

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func certPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// a self-signed certificate that signed nothing
func otherAuthority(t *testing.T) []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "another authority"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM(der)
}

// The authorities of a plugin are the ca.pem of its folder, as it is when the
// plugin is contacted: the file is added, replaced and removed while the same
// Fetcher (the same process) answers, nothing is restarted. The authorities of
// a plugin are not trusted for another one.
func TestPluginCAWithoutRestart(t *testing.T) {
	seen := []pluginRequest{}
	server := httptest.NewTLSServer(pluginHandler(&seen))
	defer server.Close()
	savedPlain := plainHTTP
	defer func() { plainHTTP = savedPlain }()
	plainHTTP = func(string) bool { return false }
	pluginsDir(t)

	registrations := map[string]Registration{"acme": registrationOf(t, "acme", server)}
	f := NewFetcher(nil)
	call := func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugin/acme/items", nil)
		router(f, registrations)(w, withActions(r, "SYSLOG_READ"))
		return w.Code
	}
	// the answer follows the file at once, not a restart
	expect := func(step string, want int) {
		t.Helper()
		if got := call(); got != want {
			t.Fatalf("%s: got %d, expected %d", step, got, want)
		}
		t.Logf("%s: %d", step, want)
	}
	write := func(name string, content []byte) {
		t.Helper()
		writePluginFile(t, name, CAFileName, content)
	}
	trusted := certPEM(server.Certificate().Raw)

	expect("no ca.pem", http.StatusBadGateway)
	write("other", trusted)
	expect("ca.pem of another plugin only", http.StatusBadGateway)
	write("acme", trusted)
	expect("ca.pem added", http.StatusCreated)
	write("acme", otherAuthority(t))
	expect("ca.pem replaced by another authority", http.StatusBadGateway)
	write("acme", trusted)
	expect("ca.pem put back", http.StatusCreated)
	write("acme", []byte("not a certificate\n"))
	expect("ca.pem without a certificate", http.StatusBadGateway)

	// replaced by a file of the same size and the same modification time (a
	// package, cp -p): the authority that was removed is not trusted anymore
	untrusted := otherAuthority(t)
	padded := func(b []byte, size int) []byte {
		for len(b) < size {
			b = append(b, '\n')
		}
		return b
	}
	size := max(len(trusted), len(untrusted))
	write("acme", padded(append([]byte{}, trusted...), size))
	expect("ca.pem repaired", http.StatusCreated)
	caFile := filepath.Join(PluginsConfDir, "acme", CAFileName)
	before, err := os.Stat(caFile)
	if err != nil {
		t.Fatal(err)
	}
	untrusted = padded(untrusted, size)
	tmp := caFile + ".tmp"
	if err := os.WriteFile(tmp, untrusted, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, caFile); err != nil {
		t.Fatal(err)
	}
	expect("ca.pem replaced, same size and time", http.StatusBadGateway)

	// not a regular file: never opened (a FIFO would block), not trusted, and
	// the other plugins are not held
	if err := os.Remove(caFile); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(caFile, 0644); err != nil {
		t.Fatal(err)
	}
	expect("ca.pem is a FIFO", http.StatusBadGateway)
	if err := os.Remove(caFile); err != nil {
		t.Fatal(err)
	}
	write("acme", trusted)
	expect("ca.pem repaired", http.StatusCreated)
	if err := os.Remove(caFile); err != nil {
		t.Fatal(err)
	}
	expect("ca.pem removed", http.StatusBadGateway)
}

// the cost, for each request sent to a plugin, of looking at its ca.pem
func BenchmarkTransportFor(b *testing.B) {
	pluginsDir(b)
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	dir := filepath.Join(PluginsConfDir, "acme")
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, CAFileName), certPEM(server.Certificate().Raw), 0644)
	for _, name := range []string{"acme", "other"} {
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				transportFor(name)
			}
		})
	}
}
