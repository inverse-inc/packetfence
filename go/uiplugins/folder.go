package uiplugins

// The folder of a plugin: everything PacketFence knows of a plugin is in
// <PluginsConfDir>/<name>/, which its package (or what installs it) puts in
// place. A plugin is installed on a server when its folder is there, and
// removed when it is gone: nothing else records it.
//
//	plugin.conf    where its service is reached: host=<host>, port=<port>
//	manifest.json  its manifest (Manifest)
//	bundle.js      its UI code, for a manifest with the template "bundle"
//	ca.pem         the authorities of the certificate of its service (transport.go)
//
// The files are read when a request needs them and read again when they
// changed (FileState): no restart. The directory is root's (0755) and its
// files root's (0644): the packetfence package and its upgrade scripts leave
// it out when they give conf/ to the pf user.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// PluginsConfDir holds one folder per plugin (PluginDir), a variable for the
// tests
var PluginsConfDir = "/usr/local/pf/conf/plugins.d"

// The files of the folder of a plugin (and CAFileName)
const (
	DescriptorFileName = "plugin.conf"
	ManifestFileName   = "manifest.json"
	BundleFileName     = "bundle.js"
)

// the sizes of the files of a folder
const (
	maxDescriptorSize = 64 << 10
	maxManifestSize   = 1 << 20
	maxBundleSize     = 10 << 20
)

// PluginDir is the folder of a plugin. False for a name that is not one of a
// plugin (it is never joined to a path).
func PluginDir(name string) (string, bool) {
	if !ValidName(name) {
		return "", false
	}
	return filepath.Join(PluginsConfDir, name), true
}

// FileState is what tells that a file of the folder of a plugin changed:
// there or not, its size, its modification time, and its inode and change
// time. A file moved in place of another one is another inode, even with the
// size and the modification time of the previous one (a package, cp -p,
// rsync -t), and what is written in place changes the change time, which
// cannot be set.
type FileState struct {
	Exists  bool
	Size    int64
	ModTime int64
	Inode   uint64
	Ctime   int64
}

// StateOf is the FileState of a file. Only a regular file exists: a
// directory, a FIFO or a device is never opened (reading one could block).
func StateOf(file string) FileState {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return FileState{}
	}
	state := FileState{Exists: true, Size: info.Size(), ModTime: info.ModTime().UnixNano()}
	state.Inode, state.Ctime = fileIdentity(info)
	return state
}

// ReadFile reads a regular file of the folder of a plugin, of at most limit
// bytes. fs.ErrNotExist when there is no such file.
func ReadFile(file string, limit int64) ([]byte, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", file)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("unable to read %s: %w", file, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", file, limit)
	}
	return b, nil
}

// readFile is ReadFile, a variable for the tests
var readFile = ReadFile

// fileCache keeps what was made of a file, by its path, until the file
// changes (FileState): the files of the folders are looked at for every
// request, and read only when they changed.
type fileCache[T any] struct {
	lock    sync.Mutex
	entries map[string]fileCacheEntry[T]
}

type fileCacheEntry[T any] struct {
	state FileState
	value T
	err   error
}

// get is parse of the content of file, of at most limit bytes: the last
// result while the file did not change. A file that is not there is
// fs.ErrNotExist. The file is read without the lock: reading the file of a
// plugin never holds the requests for another one.
func (c *fileCache[T]) get(file string, limit int64, parse func([]byte) (T, error)) (T, error) {
	state := StateOf(file)
	c.lock.Lock()
	entry, found := c.entries[file]
	c.lock.Unlock()
	if found && entry.state == state {
		return entry.value, entry.err
	}
	entry = fileCacheEntry[T]{state: state}
	// what the content of the file gives is kept until the file changes. A
	// read that failed is not: it says nothing of the file (no descriptor
	// left, an I/O error), the next request reads it again
	keep := true
	if !state.Exists {
		entry.err = fmt.Errorf("no %s: %w", file, fs.ErrNotExist)
	} else if b, err := readFile(file, limit); err != nil {
		entry.err = err
		keep = false
	} else if entry.value, err = parse(b); err != nil {
		entry.err = fmt.Errorf("%s: %w", file, err)
	}
	c.lock.Lock()
	if c.entries == nil {
		c.entries = map[string]fileCacheEntry[T]{}
	}
	if state.Exists && keep {
		c.entries[file] = entry
	} else {
		// nothing is kept for a file that is gone (a removed plugin)
		delete(c.entries, file)
	}
	c.lock.Unlock()
	return entry.value, entry.err
}

// parseDescriptor reads a plugin.conf: "host=<host>" and "port=<port>", one
// per line. Blank lines and lines starting with # are skipped; anything else
// is an error (a file of an earlier layout is not half understood).
func parseDescriptor(b []byte) (Registration, error) {
	r := Registration{}
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !found || seen[key] {
			return r, fmt.Errorf("line %d: expected host=<host> or port=<port>, once each", n)
		}
		seen[key] = true
		switch key {
		case "host":
			r.Host = value
		case "port":
			// 1 to 5 digits, as pf::ui_plugins::address: no sign, no space
			port, err := strconv.Atoi(value)
			if err != nil || len(value) > 5 || strings.Trim(value, "0123456789") != "" {
				return r, fmt.Errorf("line %d: invalid port %q", n, value)
			}
			r.Port = port
		default:
			return r, fmt.Errorf("line %d: unknown key %q (host and port are the keys)", n, key)
		}
	}
	if err := scanner.Err(); err != nil {
		return r, err
	}
	if !seen["host"] || !seen["port"] {
		return r, errors.New("host and port are required")
	}
	return r, nil
}

var descriptors fileCache[Registration]

// RegistrationOf is where the service of an installed plugin is reached: the
// plugin.conf of its folder. fs.ErrNotExist when the plugin is not installed
// on this server.
func RegistrationOf(name string) (Registration, error) {
	dir, ok := PluginDir(name)
	if !ok {
		return Registration{}, fmt.Errorf("invalid name %q", name)
	}
	r, err := descriptors.get(filepath.Join(dir, DescriptorFileName), maxDescriptorSize, parseDescriptor)
	if err != nil {
		return Registration{}, err
	}
	r.Name = name
	if err := r.Validate(); err != nil {
		return Registration{}, fmt.Errorf("%s: %w", filepath.Join(dir, DescriptorFileName), err)
	}
	return r, nil
}

// FolderExists tells if a plugin has its folder on this server
func FolderExists(name string) bool {
	dir, ok := PluginDir(name)
	if !ok {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// Installed are the plugins installed on this server, by name: the folders of
// PluginsConfDir. A folder that is not the one of a plugin that can be
// reached (its name, its plugin.conf) is in invalid, with the reason. Hidden
// entries and files are not plugins.
func Installed() (plugins map[string]Registration, invalid map[string]error) {
	plugins, invalid = map[string]Registration{}, map[string]error{}
	entries, err := os.ReadDir(PluginsConfDir)
	if err != nil {
		return plugins, invalid
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if info, err := os.Stat(filepath.Join(PluginsConfDir, name)); err != nil || !info.IsDir() {
			continue
		}
		if !ValidName(name) {
			invalid[name] = fmt.Errorf("%q is not the name of a plugin (a lowercase letter, then lowercase letters, digits and \"-\")", name)
			continue
		}
		r, err := RegistrationOf(name)
		if err != nil {
			invalid[name] = err
			continue
		}
		plugins[name] = r
	}
	return plugins, invalid
}

// the manifests validated against DefaultCatalog
var manifests fileCache[*Manifest]

// LoadManifest is the valid manifest of an installed plugin: the
// manifest.json of its folder. A manifest with the template "bundle" needs
// the bundle.js of the folder.
func LoadManifest(name string, c *Catalog) (*Manifest, error) {
	dir, ok := PluginDir(name)
	if !ok {
		return nil, fmt.Errorf("invalid name %q", name)
	}
	parse := func(b []byte) (*Manifest, error) {
		m, err := ParseManifest(b)
		if err != nil {
			return nil, err
		}
		if err := m.Validate(c, name); err != nil {
			return nil, err
		}
		return m, nil
	}
	file := filepath.Join(dir, ManifestFileName)
	var m *Manifest
	var err error
	if c == DefaultCatalog {
		m, err = manifests.get(file, maxManifestSize, parse)
	} else {
		// another catalog (the tests): not the cache of the default one
		var uncached fileCache[*Manifest]
		m, err = uncached.get(file, maxManifestSize, parse)
	}
	if err != nil {
		return nil, err
	}
	if m.IsBundle() && !StateOf(filepath.Join(dir, BundleFileName)).Exists {
		return nil, fmt.Errorf("%s has the template \"bundle\" but there is no %s", file, filepath.Join(dir, BundleFileName))
	}
	return m, nil
}

// ErrNoBundle is a plugin without UI code on this server
var ErrNoBundle = errors.New("no bundle installed")

// BundleCode is the UI code of a plugin: the bundle.js of its folder
func BundleCode(name string) ([]byte, error) {
	dir, ok := PluginDir(name)
	if !ok {
		return nil, fmt.Errorf("invalid name %q", name)
	}
	code, err := ReadFile(filepath.Join(dir, BundleFileName), maxBundleSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no %s", ErrNoBundle, filepath.Join(dir, BundleFileName))
	}
	return code, err
}

// IsPublic tells if a request is for a public path of an installed plugin:
// one its manifest lists in "public" for this method. sub is the path under
// /api/v1/plugin/<name>, as the client wrote it. api-aaa lets such a request
// through without authentication, and the proxy passes it with no identity
// (AllowedPublic).
func IsPublic(name, method, sub string) bool {
	if _, err := RegistrationOf(name); err != nil {
		return false
	}
	m, err := LoadManifest(name, DefaultCatalog)
	if err != nil {
		return false
	}
	return m.IsPublic(method, sub)
}
