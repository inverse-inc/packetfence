// Package loader
package loader

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Sereal/Sereal/Go/sereal"
	inifiles "github.com/inverse-inc/go-config-inifiles"
)

const (
	ConfFilesDir     = "conf"
	ControlFilesDir  = "var/control"
	PfconfigFilePath = "pfconfig.conf"
	// orphanSection collects parameters found before any section header;
	// it is dropped from the result so such lines are ignored.
	orphanSection = "__PFCONFIG_ORPHAN__"
)

type (
	Conf struct {
		ReadAt          time.Time                    // LastRead time of File
		Sections        map[string]map[string]string // {section: {param: value, ...}, ...}
		SectionsOrdered []string                     // keep original order of sections in file
	}
)

var perlExpandRegex = regexp.MustCompile(`\[%\s*ENV\.env_or_default\(\s*(?:"(?P<g1>(?:[^"\\]|\\.)*)"|'(?P<g2>(?:[^'\\]|\\.)*)')\s*,\s*(?:"(?P<g3>(?:[^"\\]|\\.)*)"|'(?P<g4>(?:[^'\\]|\\.)*)')\s*\)\s*%\]`)

// expandEnv mirrors pf::IniFiles -envsubst: the whole file goes through
// Template Toolkit, where ENV.env_or_default(name, default) is the only
// construct used in PacketFence configuration files.
func expandEnv(text string) string {
	return perlExpandRegex.ReplaceAllStringFunc(text, func(m string) string {
		match := perlExpandRegex.FindStringSubmatch(m)
		envVar := match[1]
		if len(envVar) == 0 {
			envVar = match[2]
		}
		defaultVar := match[3]
		if len(defaultVar) == 0 {
			defaultVar = match[4]
		}
		if len(envVar) != 0 {
			// Apache leaves unset variables as the literal "${NAME}";
			// pf::IniFiles treats that value as unset too.
			if v, ok := os.LookupEnv(envVar); ok && len(v) != 0 && v != "${"+envVar+"}" {
				return v
			}
		}
		return defaultVar
	})
}

func loadIni(path string, opts ...inifiles.Option) (*inifiles.Config, error) {
	opts = append([]inifiles.Option{inifiles.WithAllowEmpty(true), inifiles.WithFallback(orphanSection)}, opts...)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, err := inifiles.NewFromBytes([]byte(expandEnv(string(data))), opts...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// LoadConf loads a configuration from file, importing its .defaults file
// (Config::IniFiles -import) when one exists.
func LoadConf(path string) (*Conf, error) {
	var opts []inifiles.Option
	defaultsFilePath := path + ".defaults"
	if _, err := os.Stat(defaultsFilePath); err == nil {
		defaults, err := loadIni(defaultsFilePath)
		if err != nil {
			return nil, err
		}
		opts = append(opts, inifiles.WithImport(defaults))
	}
	timeRead := time.Now()
	confFile, err := loadIni(path, opts...)
	if err != nil {
		return nil, err
	}
	sectionNames := confFile.Sections()
	sections := make(map[string]map[string]string, len(sectionNames))
	sectionsOrdered := make([]string, 0, len(sectionNames))
	for _, sectionName := range sectionNames {
		if sectionName == orphanSection {
			continue
		}
		params, _ := confFile.SectionMap(sectionName)
		tmp := make(map[string]string, len(params))
		for name, vals := range params {
			// pfconfig unarray_parameters: multi-values are joined with "\n".
			// Values are trimmed like pfconfig cleanup_whitespaces; the Go
			// namespaces rely on it.
			tmp[name] = strings.TrimSpace(strings.Join(vals, "\n"))
		}
		sectionsOrdered = append(sectionsOrdered, sectionName)
		sections[sectionName] = tmp
	}
	slices.Sort(sectionsOrdered)
	return &Conf{ReadAt: timeRead, Sections: sections, SectionsOrdered: sectionsOrdered}, nil
}

// HasSection check if a section exists
func (c *Conf) HasSection(key string) bool {
	_, ok := c.Sections[key]
	return ok
}

// GetSection returns a single section if any, works like a map
func (c *Conf) GetSection(key string) (map[string]string, bool) {
	v, ok := c.Sections[key]
	return v, ok
}

// GetSections return the list of section data in file order
// Allocate an array of map
func (c *Conf) GetSections() []map[string]string {
	tmp := make([]map[string]string, 0, len(c.SectionsOrdered))
	for _, sectionName := range c.SectionsOrdered {
		section := c.Sections[sectionName]
		tmp = append(tmp, section)
	}
	return tmp
}

// GetSectionsKeys returns the list of section names in file order
func (c *Conf) GetSectionsKeys() []string {
	return c.SectionsOrdered
}

// IxHash builds the Sereal form of Perl's Tie::IxHash with sorted keys,
// like pfconfig::manager::tie_ixhash_copied.
func IxHash(sections map[string]map[string]string) *sereal.PerlObject {
	keys := slices.Sorted(maps.Keys(sections))
	index := make(map[string]any, len(keys))
	ks := make([]any, len(keys))
	vals := make([]any, len(keys))
	for i, k := range keys {
		index[k] = i
		ks[i] = k
		vals[i] = sections[k]
	}
	obj := []any{index, ks, vals, 0}
	// Reference must be a pointer: a bare slice is sent as a non-ref and
	// Perl fails with "Can't bless non-reference value".
	return &sereal.PerlObject{Class: "Tie::IxHash", Reference: &obj}
}
