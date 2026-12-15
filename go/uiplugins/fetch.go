package uiplugins

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// maximum size of a manifest
const maxManifestSize = 1 << 20

// how long a failure is cached
const errorTTL = 5 * time.Second

// A plugin that was fetched once keeps its last good manifest through failed
// refreshes (unreachable, invalid answer) until maxRefreshFailures
// consecutive refreshes failed or refreshGrace passed since the last success,
// whichever comes first: a network blip does not remove a working plugin.
// Each failure is logged. A plugin whose first fetch fails is left out at
// once.
const (
	maxRefreshFailures = 3
	refreshGrace       = 2 * time.Minute
)

// Plugin is a registered plugin with its valid manifest
type Plugin struct {
	ID       string    `json:"id"`
	Manifest *Manifest `json:"manifest"`
}

type cacheEntry struct {
	// the manifest answered: the last good one, also during the grace of
	// failed refreshes
	manifest *Manifest
	// the error answered when there is no manifest
	err error
	// the last successful fetch, and the failures since
	lastSuccess time.Time
	failures    int
	expires     time.Time
	refreshing  bool
}

// Fetcher fetches and validates the manifests of the registered plugins.
//
// A manifest, valid or not, is fetched once when its plugin registers: the
// concurrent requests for it share that fetch, which does not depend on the
// request that started it (an admin leaving the page does not cache a
// cancellation), the client timeout bounds it. After that the last result is
// answered at once and refreshed in the background when it is older than TTL
// (errorTTL for a failure): a slow or dead plugin does not slow down the admin
// UI loads. A working plugin whose refreshes fail is kept for a grace period
// (see maxRefreshFailures and refreshGrace), then disappears from the list.
type Fetcher struct {
	Client  *http.Client
	Catalog *Catalog
	TTL     time.Duration
	// Log receives what happens to a plugin that is not an error (a
	// WebSocket closed, a refresh that failed while its last manifest is
	// kept)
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

	lock  sync.Mutex
	cache map[string]cacheEntry
	// the plugins reported as not available, by name (report)
	reported map[string]reportedError
	// the fetches in flight, by cacheKey
	group singleflight.Group
	// the WebSockets open through Proxy, and by admin (acquireWebSocket)
	webSockets   int
	webSocketsOf map[string]int
}

func NewFetcher(log func(ctx context.Context, msg string)) *Fetcher {
	return &Fetcher{
		Client:  newClient(3 * time.Second),
		Catalog: DefaultCatalog,
		TTL:     30 * time.Second,
		Log:     log,
	}
}

func (f *Fetcher) fetch(ctx context.Context, r Registration) (*Manifest, error) {
	req, err := http.NewRequestWithContext(withPluginName(ctx, r.Name), http.MethodGet, r.ManifestURL(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d, a manifest is expected", r.ManifestURL(), resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxManifestSize {
		return nil, fmt.Errorf("the manifest of %s is larger than %d bytes", r.ManifestURL(), maxManifestSize)
	}
	m, err := ParseManifest(b)
	if err != nil {
		return nil, fmt.Errorf("the manifest of %s is refused: %w", r.ManifestURL(), err)
	}
	if err := m.Validate(f.Catalog, r.Name); err != nil {
		return nil, fmt.Errorf("the manifest of %s is refused: %w", r.ManifestURL(), err)
	}
	return m, nil
}

func cacheKey(r Registration) string {
	return r.Name + "|" + r.ManifestURL()
}

func (f *Fetcher) store(key string, r Registration, m *Manifest, err error) {
	now := time.Now()
	msg := ""
	// logged once the lock is released
	defer func() {
		if msg != "" {
			f.log(context.Background(), msg)
		}
	}()
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.cache == nil {
		f.cache = map[string]cacheEntry{}
	}
	// the TTL starts once the answer is known, not when the request was sent
	if err == nil {
		f.cache[key] = cacheEntry{manifest: m, lastSuccess: now, expires: now.Add(f.TTL)}
		return
	}
	ttl := f.TTL
	if ttl > errorTTL {
		ttl = errorTTL // a plugin that is starting must show up quickly
	}
	previous, found := f.cache[key]
	if found && previous.manifest != nil {
		failures := previous.failures + 1
		if failures < maxRefreshFailures && now.Sub(previous.lastSuccess) < refreshGrace {
			msg = fmt.Sprintf("UI plugin %q: refresh %d failed, keeping its last manifest: %s", r.Name, failures, err)
			f.cache[key] = cacheEntry{manifest: previous.manifest, lastSuccess: previous.lastSuccess, failures: failures, expires: now.Add(ttl)}
			return
		}
		msg = fmt.Sprintf("UI plugin %q: refresh %d failed, dropping its manifest: %s", r.Name, failures, err)
	}
	f.cache[key] = cacheEntry{err: err, expires: now.Add(ttl)}
}

// fetchAndStore fetches a manifest once for all the concurrent callers. Not
// the request context: the fetch outlives the request, the client timeout
// bounds it.
func (f *Fetcher) fetchAndStore(key string, r Registration) <-chan singleflight.Result {
	return f.group.DoChan(key, func() (any, error) {
		m, err := f.fetch(context.Background(), r)
		f.store(key, r, m, err)
		return m, err
	})
}

// get is the manifest of a plugin (cached), refused when it is a bundle and
// the package of the plugin did not install one on this server: the template
// a plugin service answers does not choose the bundle mode by itself (any
// path, the admin token), the package does. Checked at each use, not cached:
// removing the package ends the bundle mode at once.
func (f *Fetcher) get(ctx context.Context, r Registration) (*Manifest, error) {
	// every plugin has its folder on this server, even one with no file in
	// it: without it the plugin is not installed here, and its service is
	// not contacted. Checked at each use, as the bundle below.
	if !FolderInstalled(r.Name) {
		return nil, fmt.Errorf("no folder %s on this server", filepath.Join(PluginsConfDir, r.Name))
	}
	m, err := f.cached(ctx, r)
	if err != nil {
		return nil, err
	}
	if m.IsBundle() {
		if err := BundleProblem(r.Name); err != nil {
			return nil, fmt.Errorf("its manifest has the template \"bundle\" but no bundle is installed: %w", err)
		}
	}
	return m, nil
}

type reportedError struct {
	msg  string
	last time.Time
}

// how long the same reason a plugin is not available is not logged again
const reportInterval = time.Minute

// report logs why a plugin is not available, with what to look at: once when
// the reason appears or changes, then every reportInterval while requests
// still need the plugin, not at each request. With no error, it logs once
// that a plugin that was reported is available.
func (f *Fetcher) report(ctx context.Context, name string, err error) {
	now := time.Now()
	f.lock.Lock()
	previous, found := f.reported[name]
	if err == nil {
		delete(f.reported, name)
		f.lock.Unlock()
		if found {
			f.logWith(f.LogInfo, ctx, fmt.Sprintf("UI plugin %q is available", name))
		}
		return
	}
	msg := err.Error() + errorHint(name, err)
	if found && previous.msg == msg && now.Sub(previous.last) < reportInterval {
		f.lock.Unlock()
		return
	}
	if f.reported == nil {
		f.reported = map[string]reportedError{}
	}
	f.reported[name] = reportedError{msg: msg, last: now}
	f.lock.Unlock()
	f.logWith(f.LogError, ctx, fmt.Sprintf("UI plugin %q is not available: %s", name, msg))
}

// errorHint is what to look at for an error of the connection to the service
// of a plugin, when the error alone does not say it
func errorHint(name string, err error) string {
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &invalid) || errors.As(err, &verification) {
		return fmt.Sprintf(" (the certificate of the service must be for the registered host and from a system authority or one of %s)", filepath.Join(PluginsConfDir, name, CAFileName))
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return " (the service did not answer in time)"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return " (nothing answers at the registered host and port: is the service of the plugin running?)"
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

func (f *Fetcher) cached(ctx context.Context, r Registration) (*Manifest, error) {
	key := cacheKey(r)
	f.lock.Lock()
	if f.cache == nil {
		f.cache = map[string]cacheEntry{}
	}
	entry, found := f.cache[key]
	if found {
		if time.Now().After(entry.expires) && !entry.refreshing {
			entry.refreshing = true
			f.cache[key] = entry
			f.fetchAndStore(key, r)
		}
		f.lock.Unlock()
		if entry.manifest != nil {
			return entry.manifest, nil
		}
		return nil, entry.err
	}
	f.lock.Unlock()
	select {
	case result := <-f.fetchAndStore(key, r):
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.(*Manifest), nil
	case <-ctx.Done():
		// the fetch goes on and is cached for the next requests
		return nil, ctx.Err()
	}
}

// forget the plugins that are not registered anymore
func (f *Fetcher) prune(registrations map[string]Registration) {
	keys := map[string]bool{}
	for name, r := range registrations {
		if r.Name == "" {
			r.Name = name
		}
		keys[cacheKey(r)] = true
	}
	f.lock.Lock()
	defer f.lock.Unlock()
	for key := range f.cache {
		if !keys[key] {
			delete(f.cache, key)
		}
	}
	for name := range f.reported {
		if _, found := registrations[name]; !found {
			delete(f.reported, name)
		}
	}
}

// Plugins returns the plugins whose manifest could be fetched and is valid,
// sorted by name. The others are logged and left out: a plugin that stopped
// without deregistering disappears from the UI.
func (f *Fetcher) Plugins(ctx context.Context, registrations map[string]Registration) []Plugin {
	var wg sync.WaitGroup
	var lock sync.Mutex
	plugins := []Plugin{}
	for name, r := range registrations {
		if r.Name == "" {
			r.Name = name
		}
		wg.Add(1)
		go func(r Registration) {
			defer wg.Done()
			m, err := f.ManifestOrError(ctx, r)
			if err != nil {
				return
			}
			lock.Lock()
			plugins = append(plugins, Plugin{ID: r.Name, Manifest: m})
			lock.Unlock()
		}(r)
	}
	wg.Wait()
	f.prune(registrations)
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	return plugins
}

func (f *Fetcher) log(ctx context.Context, msg string) {
	if f.Log != nil {
		f.Log(ctx, msg)
	}
}

// Manifest returns the valid manifest of a registered plugin, from the cache
// like Plugins, nil when it cannot be fetched or is invalid (logged, see
// ManifestOrError)
func (f *Fetcher) Manifest(ctx context.Context, r Registration) *Manifest {
	m, _ := f.ManifestOrError(ctx, r)
	return m
}

// ManifestOrError is Manifest with the reason there is none. The reason is
// logged here (report): whatever needs the plugin, the list of the plugins,
// a call to its API or its bundle, the logs say why it is not available.
func (f *Fetcher) ManifestOrError(ctx context.Context, r Registration) (*Manifest, error) {
	err := r.Validate()
	var m *Manifest
	if err == nil {
		m, err = f.get(ctx, r)
	}
	if err != nil && errors.Is(err, context.Canceled) {
		// the admin left: says nothing of the plugin
		return nil, err
	}
	f.report(ctx, r.Name, err)
	if err != nil {
		return nil, err
	}
	return m, nil
}
