package uiplugins

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// PluginsConfDir holds one folder per plugin installed on top of PacketFence
// (PluginDir), a variable for the tests
var PluginsConfDir = "/usr/local/pf/conf/plugins.d"

// The files of the folder of a plugin that hold its bundle: the descriptor,
// with the sha256 of the code in its [bundle] section, and the code
const (
	DescriptorFileName = "plugin.conf"
	BundleFileName     = "bundle.js"
)

// PluginDir is the folder of a plugin: <name> of PluginsConfDir, where its
// package installs everything PacketFence reads for it. False for a name that
// is not one of a plugin (it is never joined to a path).
func PluginDir(name string) (string, bool) {
	if !nameRe.MatchString(name) {
		return "", false
	}
	return filepath.Join(PluginsConfDir, name), true
}

// the size of a bundle
const maxBundleSize = 10 << 20

// ErrNoBundle is a plugin without a bundle installed on this server
var ErrNoBundle = errors.New("no bundle installed")

// descriptorBundleSHA256 reads the sha256 of the [bundle] section of a
// descriptor (conf/plugins.d/<name>/plugin.conf)
func descriptorBundleSHA256(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = strings.TrimSpace(line[1 : len(line)-1])
		case section == "bundle":
			if key, value, found := strings.Cut(line, "="); found && strings.TrimSpace(key) == "sha256" {
				return strings.ToLower(strings.TrimSpace(value)), nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", nil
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
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		state.Inode = sys.Ino
		state.Ctime = sys.Ctim.Nano()
	}
	return state
}

// ReadFile reads a regular file of the folder of a plugin, of at most limit
// bytes. fs.ErrNotExist when there is no such regular file.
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

// FolderInstalled tells whether a plugin has its folder on this server
// (PluginDir). Every plugin needs it, even one with no file to put in it:
// a plugin without its folder is not available here, so that removing the
// folder always turns the plugin off. A variable for the tests.
var FolderInstalled = func(name string) bool {
	dir, ok := PluginDir(name)
	if !ok {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// BundleInstalled tells whether the package of a plugin installed a bundle on
// this server: the descriptor of its folder (DescriptorFileName) has a
// [bundle] sha256. Only then is a plugin whose manifest has the template "bundle"
// accepted (Fetcher), passed through and given the admin token (Proxy).
func BundleInstalled(name string) bool {
	return BundleProblem(name) == nil
}

// BundleProblem is why a plugin has no bundle installed on this server (see
// BundleInstalled), for the logs: the file, and what is wrong with it. nil
// when it has one.
func BundleProblem(name string) error {
	dir, ok := PluginDir(name)
	if !ok {
		return fmt.Errorf("invalid name %q", name)
	}
	file := filepath.Join(dir, DescriptorFileName)
	sum, err := descriptorBundleSHA256(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("no folder %s on this server", dir)
		}
		return fmt.Errorf("no %s", file)
	case err != nil:
		return fmt.Errorf("unable to read %s: %w", file, err)
	case sum == "":
		return fmt.Errorf("no sha256 in the [bundle] section of %s", file)
	}
	return nil
}

// BundleCode is the code of the bundle of a plugin: the BundleFileName of its
// folder, served only when its SHA-256 is the sha256 of the [bundle] section
// of its descriptor. The package that installs the plugin writes both;
// a plugin service only registers a host and a port, it does not serve its
// UI code. The SHA-256 detects a changed or partly written file. The
// directory is root's (0755) and its files root's (0644): only the packages
// (run as root) write there, the packetfence package and its upgrade scripts
// leave it out when they give conf/ to the pf user.
func BundleCode(name string) ([]byte, error) {
	dir, ok := PluginDir(name)
	if !ok {
		return nil, fmt.Errorf("invalid name %q", name)
	}
	expected, err := descriptorBundleSHA256(filepath.Join(dir, DescriptorFileName))
	if errors.Is(err, os.ErrNotExist) || (err == nil && expected == "") {
		return nil, ErrNoBundle
	}
	if err != nil {
		return nil, err
	}
	file := filepath.Join(dir, BundleFileName)
	code, err := ReadFile(file, maxBundleSize)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: no %s", ErrNoBundle, file)
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(code)
	if got := hex.EncodeToString(sum[:]); subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return nil, fmt.Errorf("the SHA-256 of %s is %s, %s names %s", file, got, filepath.Join(dir, DescriptorFileName), expected)
	}
	return code, nil
}
