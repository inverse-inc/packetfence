package uiplugins

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// ManifestPath is where the plugin services of the tests give their manifest:
// registrationOf copies it to the folder of the plugin, as a package would
// (core never asks a service for its manifest)
const ManifestPath = "/" + ManifestFileName

var testDirs sync.Map

// pluginsDir is PluginsConfDir for a test: a temporary directory, the same
// for the whole test
func pluginsDir(t testing.TB) string {
	t.Helper()
	if dir, found := testDirs.Load(t); found {
		return dir.(string)
	}
	dir := t.TempDir()
	saved := PluginsConfDir
	PluginsConfDir = dir
	testDirs.Store(t, dir)
	t.Cleanup(func() {
		PluginsConfDir = saved
		testDirs.Delete(t)
	})
	return dir
}

// writePluginFile writes a file of the folder of a plugin as an install does:
// moved in place
func writePluginFile(t testing.TB, name, file string, content []byte) {
	t.Helper()
	dir := filepath.Join(pluginsDir(t), name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "."+file+".tmp")
	if err := os.WriteFile(tmp, content, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, file)); err != nil {
		t.Fatal(err)
	}
}

// installPlugin writes the folder of a plugin: its plugin.conf with the
// address of server and its manifest ("" for none)
func installPlugin(t testing.TB, name string, server *httptest.Server, manifest string) Registration {
	t.Helper()
	host, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	writePluginFile(t, name, DescriptorFileName, []byte(fmt.Sprintf("# the service of %s\nhost=%s\nport=%d\n", name, host, p)))
	if manifest != "" {
		writePluginFile(t, name, ManifestFileName, []byte(manifest))
	}
	return Registration{Name: name, Host: host, Port: p}
}

// registrationOf installs the plugin of a test service: its folder, with the
// manifest the service gives at ManifestPath
func registrationOf(t testing.TB, name string, server *httptest.Server) Registration {
	t.Helper()
	manifest := ""
	if resp, err := server.Client().Get(server.URL + ManifestPath); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			manifest = string(b)
		}
	}
	return installPlugin(t, name, server, manifest)
}

// what a Fetcher logs, by level
type logs struct {
	lock          sync.Mutex
	errors, infos []string
	errorf, infof func(ctx context.Context, msg string)
}

func newLogs() *logs {
	l := &logs{}
	l.errorf = func(ctx context.Context, msg string) {
		l.lock.Lock()
		defer l.lock.Unlock()
		l.errors = append(l.errors, msg)
	}
	l.infof = func(ctx context.Context, msg string) {
		l.lock.Lock()
		defer l.lock.Unlock()
		l.infos = append(l.infos, msg)
	}
	return l
}

func (l *logs) fetcher() *Fetcher {
	f := NewFetcher(nil)
	f.LogError, f.LogInfo = l.errorf, l.infof
	return f
}

// the errors logged since the last call
func (l *logs) takeErrors() []string {
	l.lock.Lock()
	defer l.lock.Unlock()
	errors := l.errors
	l.errors = nil
	return errors
}

func (l *logs) takeInfos() []string {
	l.lock.Lock()
	defer l.lock.Unlock()
	infos := l.infos
	l.infos = nil
	return infos
}
