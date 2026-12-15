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
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: no %s", ErrNoBundle, file)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	code, err := io.ReadAll(io.LimitReader(f, maxBundleSize+1))
	if err != nil {
		return nil, fmt.Errorf("unable to read %s: %w", file, err)
	}
	if len(code) > maxBundleSize {
		return nil, fmt.Errorf("%s is larger than %d bytes", file, maxBundleSize)
	}
	sum := sha256.Sum256(code)
	if got := hex.EncodeToString(sum[:]); subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return nil, fmt.Errorf("the SHA-256 of %s is %s, %s names %s", file, got, filepath.Join(dir, DescriptorFileName), expected)
	}
	return code, nil
}
