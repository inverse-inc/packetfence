// Package namespace contains optional function to parse/alter/translate/munge data
// from ini files to memory
package namespace

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrExpectedScalarData = errors.New("expected ScalarData")
	ErrExpectedArrayData  = errors.New("expected ArrayData")
	ErrExpectedHashData   = errors.New("expected HashData")
	ErrExpectedNonNilData = errors.New("expected non-nil data")
	ErrEmptyHash          = errors.New("empty hash")
)

type (
	HashData struct {
		Sections        map[string]map[string]string // {section: {param: value, ...}, ...}
		SectionsOrdered []string                     // keep the order of section in file
	}

	ScalarData struct {
		Value string
	}

	ArrayData struct {
		Values []string
	}

	// BuildData contains all data to build a namespace
	BuildData struct {
		Data any            // optional initial data (actually data from conf file, else empty)
		Deps map[string]any // any other used namespaces (from cache) to build the current namespace, read-only, DO NOT EDIT HERE
		Args []string       // overlay params
	}

	BuildFunc = func(data *BuildData) (any, error)

	NamespaceType int

	// NamespaceInfos contains static data (loaded at startup then read-only)
	// about all managed namespaces
	NamespaceInfos struct {
		ConfFile     *string   // config file path relative path to pf/conf folder (updated to absolute full path at startup)
		ControlFile  string    // the file used to check conf updates
		Name         string    // name::space (as PrimaryKey)
		Build        BuildFunc // build function
		DepResources []string  // dependencies on other namespaces (injected at Build())
		// always -import .defaults, always -envsubst values
	}
)

const (
	NamespaceUnknown NamespaceType = iota
	NamespaceConfig
	NamespaceResource
	NamespaceInterfaces
	NamespaceFilterEngine
)

func NewErrMissingDep(s string) error {
	return fmt.Errorf("missing dependency '%s'", s)
}

func (n *NamespaceInfos) Type() NamespaceType {
	if strings.HasPrefix(n.Name, "config::") {
		return NamespaceConfig
	} else if strings.HasPrefix(n.Name, "resource::") {
		return NamespaceResource
	} else if strings.HasPrefix(n.Name, "interfaces::") {
		return NamespaceInterfaces
	} else if strings.HasPrefix(n.Name, "FilterEngine::") { // TODO: check on that
		return NamespaceFilterEngine
	} else {
		return NamespaceUnknown // should never happens, but check anyway
	}
}

func NewEmptyHashData() *HashData {
	var outData HashData
	outData.Sections = make(map[string]map[string]string, 0)
	outData.SectionsOrdered = make([]string, 0)
	return &outData
}

func NewHashData(sections map[string]map[string]string, sectionsOrdered []string) *HashData {
	var outData HashData
	outData.Sections = sections
	outData.SectionsOrdered = sectionsOrdered
	return &outData
}

func GetHashDataFrom(data any) (*HashData, error) {
	tmp, ok := data.(*HashData)
	if !ok {
		return nil, ErrExpectedHashData
	}
	if tmp == nil {
		return nil, ErrExpectedNonNilData
	}
	return &HashData{
		SectionsOrdered: tmp.SectionsOrdered,
		Sections:        tmp.Sections,
	}, nil
}

func NewArrayData(value []string) *ArrayData {
	return &ArrayData{Values: value}
}

func NewScalarData(value string) *ScalarData {
	return &ScalarData{Value: value}
}

func DefaultBuildFromConf(data *BuildData) (any, error) {
	tmp, ok := data.Data.(*HashData)
	if !ok {
		return nil, ErrExpectedHashData
	}
	if tmp == nil {
		return nil, ErrExpectedNonNilData
	}
	return &HashData{
		SectionsOrdered: tmp.SectionsOrdered,
		Sections:        tmp.Sections,
	}, nil
}

// NamespaceDefinitions contains definitions of all managed namespaces
var NamespaceDefinitions = []NamespaceInfos{
	{
		Name:     "config::FloatingDevices",
		ConfFile: new("floating_network_device.conf"),
		Build:    BuildFloatingDevices,
	},
	{
		Name:     "config::Cloud",
		ConfFile: new("cloud.conf"),
		Build:    DefaultBuildFromConf,
	},
	{
		Name:     "config::Mfa",
		ConfFile: new("mfa.conf"),
		Build:    DefaultBuildFromConf,
	},
	{
		Name:     "config::Syslog",
		ConfFile: new("syslog.conf"),
		Build:    DefaultBuildFromConf,
	},
	{
		Name:     "config::PKI_Provider",
		ConfFile: new("pki_provider.conf"),
		Build:    DefaultBuildFromConf,
	},
	{
		Name:     "config::Stats",
		ConfFile: new("stats.conf"),
		Build:    DefaultBuildFromConf,
	},
	// TODO: Cron, Kafka, Report, Survey
	{
		Name:         "resource::Test", // TODO: for testing
		Build:        BuildTest,
		DepResources: []string{"config::FloatingDevices"},
	},
}
