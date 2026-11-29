// Package manager
package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/loader"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
)

type Request struct {
	Method           string `json:"method,omitempty"`
	Key              string `json:"key,omitempty"`      // NAME::SPACE[::SUBNAMESPACE][(overlay)][;KEY]
	Encoding         string `json:"encoding,omitempty"` // "sereal" or "json"
	LastKey          string `json:"last_key,omitempty"`
	Namespace        string `json:"namespace,omitempty"`
	NoLastTouchCache string `json:"no_last_touch_cache,omitempty"`
	Search           string `json:"search,omitempty"`
	Light            int    `json:"light,omitempty"`
	Index            int    `json:"index,omitempty"`
}

type Manager struct {
	logger     *slog.Logger
	namespaces map[string]*ns.NamespaceInfos // read only, done at startup
	cache      *cache.ShardedCache[string, any]
	nsGraph    *Graph
	confFolder string // folder path of pf conf files (usually /usr/local/pf/conf)
}

type Query struct {
	Namespace string // NAME::SPACE, never empty
	Overlay   string //(OVERLAY), can be empty
	Key       string // ;KEY, can be empty
	CacheKey  string // Namespace + (Overlay)
}

var queryRegex = regexp.MustCompile(`(\w+(?:\:\:\w+)*)(?:\((.*)\))?(?:;([:\w]+))?`)

func ExtractQuery(s string) (Query, error) {
	data := queryRegex.FindStringSubmatch(s)
	if data == nil {
		return Query{}, fmt.Errorf("bad query key format '%s'", s)
	}
	cacheKey := data[1]
	if len(data[2]) > 0 {
		cacheKey += "(" + data[2] + ")"
	}
	return Query{
		Namespace: data[1],
		Overlay:   data[2],
		Key:       data[3],
		CacheKey:  cacheKey,
	}, nil
}

func NewManager(logger *slog.Logger, confFolder string, cache *cache.ShardedCache[string, any]) *Manager {
	m := Manager{
		confFolder: confFolder,
		namespaces: make(map[string]*ns.NamespaceInfos, len(ns.NamespaceDefinitions)),
		cache:      cache,
		logger:     logger,
	}
	for _, ns := range ns.NamespaceDefinitions {
		if ns.Path != nil { // a conf file
			ns.Path = new(filepath.Clean(filepath.Join(confFolder, *ns.Path)))
		}
		m.namespaces[ns.Name] = &ns
	}
	return &m
}

func (m *Manager) getCache(s string) (any, bool) {
	return m.cache.Get(s)
}

func loadBaseConf(nsInfos *ns.NamespaceInfos) (any, error) {
	switch nsInfos.Type() {
	case ns.NamespaceConfig:
		// .Path pointer has been checked already
		return loader.LoadConf(*nsInfos.Path)
	default:
		return nil, nil
	}
}

func (m *Manager) LoadConfigs(ctx context.Context) error {
	graph, err := NamespacesToGraph(slices.Collect(maps.Values(m.namespaces)))
	if err != nil {
		return err
	}
	err = graph.TopologicalOrder()
	if err != nil {
		return err
	}
	m.nsGraph = graph
	return m.reloadConfs(ctx, m.nsGraph.GetNodesKeys())
}

func (m *Manager) loadNamespace(ctx context.Context, namespace string) error {
	tmp, _ := m.namespaces[namespace] // key exists at this point
	conf, err := loadBaseConf(tmp)
	if err != nil {
		return err
	}
	var data any
	if tmp.Build != nil {
		bd := ns.BuildData{
			Data: conf,
		}
		if len(tmp.DepResources) > 0 {
			bd.Deps = make(map[string]any, len(tmp.DepResources))
			for _, dep := range tmp.DepResources {
				c, ok := m.cache.Get(dep)
				if !ok { // topological order ensure we have the dependencies
					// error here means bad namespace definition or cyclic dep, already check before
					return fmt.Errorf("no dependency %s in cache", dep)
				}
				bd.Deps[dep] = c
			}
		}
		data, err = tmp.Build(&bd)
		if err != nil {
			return err
		}
	}
	if err := m.cache.Set(ctx, namespace, data); err != nil {
		return err
	}
	return nil
}

func (m *Manager) reloadConfs(ctx context.Context, namespaces []string) error {
	for _, key := range namespaces {
		if err := m.loadNamespace(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) expire(ctx context.Context, request Request) (any, error) {
	var nodes []string
	if request.Namespace == "__all__" {
		nodes = m.nsGraph.GetNodesKeys()
	} else {
		nodes = m.nsGraph.GetNodesFrom(request.Namespace)
	}
	if err := m.reloadConfs(ctx, nodes); err != nil {
		return nil, err
	}
	return map[string]string{"status": "OK."}, nil
}

func (m *Manager) Process(ctx context.Context, request Request) (any, error) {
	var err error
	var data any
	// special treatment for expire and pull_expire
	if request.Method == "expire" {
		data, err = m.expire(ctx, request)
		if err != nil {
			return nil, err
		}
	} else {
		query, err := ExtractQuery(request.Key)
		if err != nil {
			return nil, err
		}
		if _, supported := m.namespaces[query.Namespace]; !supported {
			// if namespace not supported, proxy to Perl pfconfig
			return nil, errors.ErrUnsupported
		}
		namespace, ok := m.getCache(query.CacheKey)
		if !ok {
			// new overlay, build it
			return nil, fmt.Errorf("no %s in cache", query.CacheKey)
		}
		// check for validity
		// conf file or filecontrol
		data, err = m.dispatchMethod(request, namespace)
		if err != nil {
			return nil, err
		}
	}
	return data, nil
}
