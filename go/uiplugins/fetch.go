package uiplugins

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"sync"
)

// Plugin is an installed plugin with its valid manifest
type Plugin struct {
	ID       string    `json:"id"`
	Manifest *Manifest `json:"manifest"`
}

// Fetcher gives the installed plugins (the folders of PluginsConfDir, see
// folder.go) and passes the requests to their services (Proxy).
type Fetcher struct {
	Catalog *Catalog
	// Log receives what happens to a plugin that is not an error (a
	// WebSocket closed, a request its admin canceled)
	Log func(ctx context.Context, msg string)
	// LogError receives the reason a plugin is not available (see report),
	// LogInfo that it is available again. Log when nil.
	LogError func(ctx context.Context, msg string)
	LogInfo  func(ctx context.Context, msg string)
	// WebSockets are the limits of the WebSockets passed by Proxy
	WebSockets WebSocketLimits
	// Recheck gives, for a request that opens a WebSocket, how the session
	// of its admin is checked again while it is open (Identity.Recheck), nil
	// when there is nothing to check again (nobody was identified)
	Recheck func(r *http.Request, identity Identity) func(ctx context.Context) (actions map[string]bool, ok bool)

	lock sync.Mutex
	// why a plugin is not available, by the name of its folder (report)
	reported map[string]string
	// the WebSockets open through Proxy, and by admin (acquireWebSocket)
	webSockets   int
	webSocketsOf map[string]int
}

func NewFetcher(log func(ctx context.Context, msg string)) *Fetcher {
	return &Fetcher{Catalog: DefaultCatalog, Log: log}
}

// report logs why a plugin is not available, with the file to look at: once
// when the reason appears or changes, not at each request. With no error, it
// logs once that a plugin that was reported is available.
func (f *Fetcher) report(ctx context.Context, name string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	f.lock.Lock()
	previous, found := f.reported[name]
	if msg == "" {
		delete(f.reported, name)
	} else {
		if f.reported == nil {
			f.reported = map[string]string{}
		}
		f.reported[name] = msg
	}
	f.lock.Unlock()
	switch {
	case msg == "" && found:
		f.logWith(f.LogInfo, ctx, fmt.Sprintf("UI plugin %q is available", name))
	case msg != "" && msg != previous:
		f.logWith(f.LogError, ctx, fmt.Sprintf("UI plugin %q is not available: %s", name, msg))
	}
}

// errorHint is what to look at for an error of the connection to the service
// of a plugin, when the error alone does not say it
func errorHint(name string, err error) string {
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &invalid) || errors.As(err, &verification) {
		return fmt.Sprintf(" (the certificate of the service must be for the host of %s and from a system authority or one of %s)",
			filepath.Join(PluginsConfDir, name, DescriptorFileName), filepath.Join(PluginsConfDir, name, CAFileName))
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return " (the service did not answer in time)"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return fmt.Sprintf(" (nothing answers at the host and port of %s: is the service of the plugin running?)", filepath.Join(PluginsConfDir, name, DescriptorFileName))
	}
	return ""
}

func (f *Fetcher) logWith(log func(ctx context.Context, msg string), ctx context.Context, msg string) {
	if log == nil {
		log = f.Log
	}
	if log != nil {
		log(ctx, msg)
	}
}

func (f *Fetcher) log(ctx context.Context, msg string) {
	if f.Log != nil {
		f.Log(ctx, msg)
	}
}

// Registrations are the plugins installed on this server that can be reached,
// by name. A folder that is not one of such a plugin is logged (report), and
// what was reported for a folder that is gone is forgotten.
func (f *Fetcher) Registrations(ctx context.Context) map[string]Registration {
	plugins, invalid := Installed()
	for name, err := range invalid {
		f.report(ctx, name, err)
	}
	f.lock.Lock()
	for name := range f.reported {
		if _, found := plugins[name]; !found && invalid[name] == nil {
			delete(f.reported, name)
		}
	}
	f.lock.Unlock()
	// the connections to the services of the plugins that are gone
	pruneTransports(func(name string) bool {
		_, found := plugins[name]
		return found || invalid[name] != nil
	})
	return plugins
}

// Registration is where an installed plugin is reached, false when it is not
// installed on this server or its plugin.conf is refused (logged)
func (f *Fetcher) Registration(ctx context.Context, name string) (Registration, bool) {
	if _, ok := PluginDir(name); !ok {
		return Registration{}, false
	}
	if !FolderExists(name) {
		return Registration{}, false
	}
	r, err := RegistrationOf(name)
	if err != nil {
		f.report(ctx, name, err)
		return Registration{}, false
	}
	return r, true
}

// Plugins are the installed plugins whose manifest is valid, sorted by name.
// The others are logged and left out.
func (f *Fetcher) Plugins(ctx context.Context, registrations map[string]Registration) []Plugin {
	plugins := []Plugin{}
	for name, r := range registrations {
		if r.Name == "" {
			r.Name = name
		}
		if m, err := f.ManifestOrError(ctx, r); err == nil {
			plugins = append(plugins, Plugin{ID: r.Name, Manifest: m})
		}
	}
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	return plugins
}

// Manifest is the valid manifest of an installed plugin, nil when there is
// none (logged, see ManifestOrError)
func (f *Fetcher) Manifest(ctx context.Context, r Registration) *Manifest {
	m, _ := f.ManifestOrError(ctx, r)
	return m
}

// ManifestOrError is Manifest with the reason there is none. The reason is
// logged here (report): whatever needs the plugin, the list of the plugins,
// a call to its API or its UI code, the logs say why it is not available.
func (f *Fetcher) ManifestOrError(ctx context.Context, r Registration) (*Manifest, error) {
	err := r.Validate()
	var m *Manifest
	if err == nil {
		m, err = LoadManifest(r.Name, f.Catalog)
	}
	f.report(ctx, r.Name, err)
	if err != nil {
		return nil, err
	}
	return m, nil
}
