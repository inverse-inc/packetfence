// Package loader
package loader

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	ini "go/ini"
)

const (
	ConfFilesDir          = "conf"
	ControlFilesDir       = "var/control"
	PfconfigFilePath      = "pfconfig.conf"
	defaultIniSectionName = "__DEFAULT__"
)

type (
	Conf struct {
		ReadAt          time.Time                    // LastRead time of File
		Sections        map[string]map[string]string // {section: {param: value, ...}, ...}
		SectionsOrdered []string                     // keep original order of sections in file
	}
)

var perlExpandRegex = regexp.MustCompile(`\[%\s*ENV\.env_or_default\(\s*(?:"(?P<g1>(?:[^"\\]|\\.)*)"|'(?P<g2>(?:[^'\\]|\\.)*)')\s*,\s*(?:"(?P<g3>(?:[^"\\]|\\.)*)"|'(?P<g4>(?:[^'\\]|\\.)*)')\s*\)\s*%\]`)

func perlExpand(value string) string {
	data := perlExpandRegex.FindAllStringSubmatch(value, -1)
	if len(data) == 0 {
		return strings.TrimSpace(value)
	}
	for _, match := range data {
		envVar := match[1]
		if len(envVar) == 0 {
			envVar = match[2]
		}
		defaultVar := match[3]
		if len(defaultVar) == 0 {
			defaultVar = match[4]
		}
		var newVar string
		if len(envVar) != 0 {
			var ok bool
			newVar, ok = os.LookupEnv(envVar)
			if !ok || len(newVar) == 0 {
				newVar = defaultVar
			}
		} else {
			newVar = defaultVar
		}
		value = strings.Replace(value, match[0], newVar, 1)
	}
	return strings.TrimSpace(value)
}

// LoadConf loads a configuration from file and its defaults if applicable.
func LoadConf(path string) (*Conf, error) {
	var err error
	var confFile *ini.File
	defaultsFilePath := path + ".defaults"
	var sources []any
	if _, err = os.Stat(defaultsFilePath); err == nil {
		sources = append(sources, defaultsFilePath)
	}
	sources = append(sources, path)
	timeRead := time.Now()
	confFile, err = ini.LoadSources(
		sources,
		ini.IgnoreContinuation(true),
		ini.PreserveSurroundingQuotes(true),
		ini.IgnoreInlineComment(true),
		ini.ValueMapping(perlExpand), // values
		ini.NameMapping(perlExpand),  // struct map names
		ini.AllowHeredocMultilineValues(true),
		ini.DefaultSectionName(defaultIniSectionName), // some conf have [DEFAULT] sections, so use an other one
	)
	if err != nil {
		return nil, err
	}
	iniSections := confFile.Sections()
	sections := make(map[string]map[string]string, len(iniSections)-1)
	sectionsOrdered := make([]string, 0, len(iniSections)-1)
	for _, section := range iniSections {
		sectionName := section.Name()
		if sectionName == defaultIniSectionName {
			// ignore default section when params are not in any section, should be empty
			if len(section.Keys()) != 0 {
				return nil, fmt.Errorf("file %s contains field outside of a section", path)
			}
			continue
		}
		sectionName = perlExpand(sectionName)
		keys := section.Keys()
		tmp := make(map[string]string, len(keys))
		sectionsOrdered = append(sectionsOrdered, sectionName)
		for _, key := range keys {
			tmp[key.Name()] = key.MustString("")
		}
		sections[sectionName] = tmp
	}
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
