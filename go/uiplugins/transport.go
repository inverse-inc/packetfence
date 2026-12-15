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
// when its modification time or its size changed: adding, replacing or
// removing it needs no restart. The authorities of a plugin are trusted for
// that plugin only.
const CAFileName = "ca.pem"

// RootCAs are the authorities the certificate of the service of a plugin must
// chain to: the system ones and the CAFileName of its folder. A variable for
// the tests.
var RootCAs = func(name string) *x509.CertPool {
	ctx := context.Background()
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	dir, ok := PluginDir(name)
	if !ok {
		return pool
	}
	file := filepath.Join(dir, CAFileName)
	pem, err := ReadFile(file, maxCAFileSize)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		log.LoggerWContext(ctx).Error("UI plugin " + name + ": unable to read " + file + ", only the system authorities are trusted: " + err.Error())
	case !pool.AppendCertsFromPEM(pem):
		log.LoggerWContext(ctx).Error("UI plugin " + name + ": no certificate in " + file + ", only the system authorities are trusted")
	default:
		log.LoggerWContext(ctx).Info("UI plugin " + name + ": trusting the authorities of " + file + " and the system ones")
	}
	return pool
}

// newTransport is a transport to the service of a plugin: no proxy from the
// environment, short timeouts, the authorities of pool. It waits up to
// responseHeaderTimeout for the headers of an answer.
func newTransport(pool *x509.CertPool, responseHeaderTimeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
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

// the transports of a plugin, built for a state of its CAFileName with the
// authorities read then: the one of the manifest fetches and of the declared
// API, and the one of the bundle plugins, whose calls may take up to
// MaxPassthroughTimeout before answering (the context of the request bounds
// each one to its bundle.timeout)
type pluginTransports struct {
	state       FileState
	pool        *x509.CertPool
	shared      *http.Transport
	passthrough *http.Transport
}

var (
	transportsLock sync.Mutex
	transports     = map[string]*pluginTransports{}
)

// pluginTransport replaces the transports in the tests
var pluginTransport http.RoundTripper

// transportFor is the transport to the service of a plugin: one pool of idle
// connections per plugin, with the authorities of its CAFileName as it is
// now. When the file changed (FileState), the transports of the plugin are
// built again and the idle connections of the previous ones closed: a
// connection accepted with an authority that was removed is not used again.
// The file is read without the lock of the transports: reading the file of a
// plugin never holds the requests to the other plugins.
func transportFor(name string, passthrough bool) http.RoundTripper {
	if pluginTransport != nil {
		return pluginTransport
	}
	state := caStateOf(name)
	transportsLock.Lock()
	t := transports[name]
	if t == nil || t.state != state {
		transportsLock.Unlock()
		pool := RootCAs(name)
		transportsLock.Lock()
		// unless another request did it meanwhile
		if t = transports[name]; t == nil || t.state != state {
			if t != nil {
				for _, previous := range []*http.Transport{t.shared, t.passthrough} {
					if previous != nil {
						previous.CloseIdleConnections()
					}
				}
			}
			t = &pluginTransports{state: state, pool: pool}
			transports[name] = t
		}
	}
	defer transportsLock.Unlock()
	if passthrough {
		if t.passthrough == nil {
			t.passthrough = newTransport(t.pool, MaxPassthroughTimeout*time.Second)
		}
		return t.passthrough
	}
	if t.shared == nil {
		t.shared = newTransport(t.pool, 30*time.Second)
	}
	return t.shared
}

type pluginNameKey struct{}

// withPluginName names, in the context of a request, the plugin it is sent to
// (roundTripper)
func withPluginName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, pluginNameKey{}, name)
}

// roundTripper sends a request through the transport of its plugin
// (transportFor): the one of name, or the one named in the context of the
// request (withPluginName)
type roundTripper struct {
	name        string
	passthrough bool
}

func (rt roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	name := rt.name
	if name == "" {
		name, _ = r.Context().Value(pluginNameKey{}).(string)
	}
	return transportFor(name, rt.passthrough).RoundTrip(r)
}

var errRedirect = errors.New("a plugin service cannot redirect")

// newClient is the client of the manifest fetches, on the transport of the
// plugin named in the context of each request:
// its own timeout, redirects are refused
func newClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     roundTripper{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect },
	}
}
