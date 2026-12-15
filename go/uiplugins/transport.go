package uiplugins

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
)

// CAFileName is the file of the folder of a plugin (PluginDir) that holds the
// certificates of the authorities that sign the certificate of its service,
// in addition to the system ones (optional, PEM). The package of the plugin
// writes it.
//
// It is looked at (os.Stat) each time the plugin is contacted, and read again
// when it changed (FileState): adding, replacing or
// removing it needs no restart. The authorities of a plugin are trusted for
// that plugin only.
const CAFileName = "ca.pem"

// RootCAs are the authorities the certificate of the service of a plugin must
// chain to: the system ones and the CAFileName of its folder. A variable for
// the tests.
var RootCAs = func(name string) *x509.CertPool {
	pool, _ := rootCAs(name)
	return pool
}

// rootCAs is RootCAs, and whether the CAFileName was read: when the read
// failed (no descriptor left, an I/O error) the pool has the system
// authorities only and says nothing of the file, it is not kept
func rootCAs(name string) (pool *x509.CertPool, read bool) {
	ctx := context.Background()
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	dir, ok := PluginDir(name)
	if !ok {
		return pool, true
	}
	file := filepath.Join(dir, CAFileName)
	pem, err := readFile(file, maxCAFileSize)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		log.LoggerWContext(ctx).Error("UI plugin " + name + ": unable to read " + file + ", only the system authorities are trusted for this request: " + err.Error())
		return pool, !StateOf(file).Exists
	case !pool.AppendCertsFromPEM(pem):
		log.LoggerWContext(ctx).Error("UI plugin " + name + ": no certificate in " + file + ", only the system authorities are trusted")
	default:
		log.LoggerWContext(ctx).Info("UI plugin " + name + ": trusting the authorities of " + file + " and the system ones")
	}
	return pool, true
}

// newTransport is a transport to the service of a plugin: no proxy from the
// environment, short connection timeouts, the authorities of pool. How long
// an answer may take is the deadline of each request (Proxy).
func newTransport(pool *x509.CertPool) *http.Transport {
	return &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 3 * time.Second,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
}

// the largest CAFileName read
const maxCAFileSize = 1 << 20

func caStateOf(name string) FileState {
	dir, ok := PluginDir(name)
	if !ok {
		return FileState{}
	}
	return StateOf(filepath.Join(dir, CAFileName))
}

// the transport of a plugin, built for a state of its CAFileName with the
// authorities read then
type builtTransport struct {
	state     FileState
	transport *http.Transport
}

var (
	transportsLock sync.Mutex
	transports     = map[string]builtTransport{}
)

// pluginTransport replaces the transports in the tests
var pluginTransport http.RoundTripper

// transportFor is the transport to the service of a plugin: one pool of idle
// connections per plugin, with the authorities of its CAFileName as it is
// now. When the file changed (FileState), the transport of the plugin is
// built again and the idle connections of the previous one closed: a
// connection accepted with an authority that was removed is not used again.
// The file is read without the lock of the transports: reading the file of a
// plugin never holds the requests to the other plugins.
func transportFor(name string) http.RoundTripper {
	if pluginTransport != nil {
		return pluginTransport
	}
	state := caStateOf(name)
	transportsLock.Lock()
	t, found := transports[name]
	transportsLock.Unlock()
	if found && t.state == state {
		return t.transport
	}
	pool, read := rootCAs(name)
	if !read {
		// for this request only: the file is read again at the next one
		t := newTransport(pool)
		t.DisableKeepAlives = true
		return t
	}
	built := builtTransport{state: state, transport: newTransport(pool)}
	transportsLock.Lock()
	defer transportsLock.Unlock()
	// unless another request did it meanwhile
	if t, found = transports[name]; found && t.state == state {
		return t.transport
	}
	if found {
		t.transport.CloseIdleConnections()
	}
	transports[name] = built
	return built.transport
}

// roundTripper sends a request through the transport of a plugin
type roundTripper struct{ name string }

func (rt roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return transportFor(rt.name).RoundTrip(r)
}

// pruneTransports closes and forgets the transports of the plugins that keep
// does not hold: a removed plugin leaves no connection and no certificate
// pool behind
func pruneTransports(keep func(name string) bool) {
	transportsLock.Lock()
	defer transportsLock.Unlock()
	for name, t := range transports {
		if !keep(name) {
			t.transport.CloseIdleConnections()
			delete(transports, name)
		}
	}
}
