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
	"sync"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/loader"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/utils"
)

type Request struct {
	Method           string `json:"method,omitempty"`
	Key              string `json:"key,omitempty"`      // NAME::SPACE[::SUBNAMESPACE][(overlay)][;KEY]
	Encoding         string `json:"encoding,omitempty"` // "sereal" or "json"
	LastKey          string `json:"last_key,omitempty"`
	Namespace        string `json:"namespace,omitempty"`
	Search           string `json:"search,omitempty"`
	NoLastTouchCache int    `json:"no_last_touch_cache,omitempty"`
	Light            int    `json:"light,omitempty"`
	Index            int    `json:"index,omitempty"`
}

type Manager struct {
	logger     *slog.Logger
	namespaces map[string]*ns.NamespaceInfos // read only, done at startup
	cache      *cache.ShardedCache[string, any]
	nsGraph    *Graph
	pfFolder   string // folder path of pf (usually /usr/local/pf/)
	lockReload sync.RWMutex
}

type Query struct {
	Namespace string // NAME::SPACE, never empty
	Overlay   string //(OVERLAY), can be empty
	Key       string // ;KEY, can be empty
	CacheKey  string // Namespace + (Overlay)
}

var queryRegex = regexp.MustCompile(`(\w+(?:\:\:\w+)*)(?:\((.*)\))?(?:;(.+))?`)

func ExtractQuery(s string) (Query, error) {
	data := queryRegex.FindStringSubmatch(s)
	if data == nil {
		return Query{}, fmt.Errorf("bad request key format '%s'", s)
	}
	// the namespace is the PK
	// namespace([overlay]) with optional overlay is the cache key (empty parenthesis if no overlay)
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

func NewManager(logger *slog.Logger, pfFolder string, cache *cache.ShardedCache[string, any]) *Manager {
	m := Manager{
		pfFolder:   pfFolder,
		namespaces: make(map[string]*ns.NamespaceInfos, len(ns.NamespaceDefinitions)),
		cache:      cache,
		logger:     logger,
	}
	for _, tmpNs := range ns.NamespaceDefinitions {
		if tmpNs.ConfFile != nil {
			tmpNs.ConfFile = new(filepath.Clean(filepath.Join(pfFolder, loader.ConfFilesDir, *tmpNs.ConfFile)))
		}
		tmpNs.ControlFile = filepath.Clean(filepath.Join(pfFolder, loader.ControlFilesDir, tmpNs.Name+"()-control"))
		m.namespaces[tmpNs.Name] = &tmpNs
	}
	return &m
}

func (m *Manager) getCache(ctx context.Context, query Query) (any, error) {
	m.lockReload.RLock()
	nsCache, ok := m.cache.Get(query.CacheKey)
	m.lockReload.RUnlock()
	if !ok {
		// TODO: new overlay or namespace not yet built
		return nil, fmt.Errorf("no %s in cache", query.CacheKey)
	}
	nsInfos := m.namespaces[query.Namespace] // already checked
	lastConfigUpdate, err := utils.LastFileUpdate(nsInfos.ControlFile)
	if err != nil {
		m.logger.ErrorContext(ctx, "cannot get modified time", "file", nsInfos.ControlFile, "err", err.Error())
		// treat it as expired
	}
	if err != nil || lastConfigUpdate.After(nsCache.InsertedAt) {
		// TODO: improve lock perf, right now it lock everything, but it's 100% safe
		m.logger.InfoContext(ctx, "outdated namespace, reloading", "ns", query.Namespace) // TODO:remove it
		m.lockReload.Lock()
		// conf could have beend updated in between
		doubleCheckCache, _ := m.cache.Get(query.CacheKey)
		if lastConfigUpdate.After(doubleCheckCache.InsertedAt) {
			nodes := m.nsGraph.GetNodesFrom(query.Namespace)
			if err = m.reloadConfs(ctx, nodes); err != nil {
				m.lockReload.Unlock()
				// critical error
				return nil, err
			}
		}
		nsCache, _ = m.cache.Get(query.CacheKey)
		m.lockReload.Unlock()

	}
	return nsCache.Value, nil
}

func (m *Manager) LoadConfigs(ctx context.Context) error {
	graph, err := NamespacesToGraph(slices.Collect(maps.Values(m.namespaces)))
	if err != nil {
		return err
	}
	if err = graph.TopologicalOrder(); err != nil {
		return err
	}
	m.nsGraph = graph
	return m.reloadConfs(ctx, m.nsGraph.GetNodesKeys())
}

func loadBaseConf(nsInfos *ns.NamespaceInfos) (any, error) {
	if nsInfos.Type() == ns.NamespaceConfig && nsInfos.ConfFile != nil {
		conf, err := loader.LoadConf(*nsInfos.ConfFile)
		if err != nil {
			return nil, err
		}
		return ns.NewHashData(conf.Sections, conf.SectionsOrdered), nil
	}
	return nil, nil
}

func (m *Manager) loadNamespace(ctx context.Context, namespace string) error {
	nsInfos := m.namespaces[namespace] // key exists at this point (else fatal)
	conf, err := loadBaseConf(nsInfos)
	if err != nil {
		return err
	}
	var data any
	if nsInfos.Build != nil {
		bd := ns.BuildData{
			Data: conf,
		}
		if len(nsInfos.DepResources) > 0 {
			bd.Deps = make(map[string]any, len(nsInfos.DepResources))
			for _, dep := range nsInfos.DepResources {
				c, ok := m.cache.Get(dep)
				if !ok { // topological order ensure we have the dependencies
					// (fatal) error here means bad namespace definition or cyclic dep, already checked before
					return fmt.Errorf("no dependency %s in cache", dep)
				}
				bd.Deps[dep] = c.Value
			}
		}
		data, err = nsInfos.Build(&bd)
		if err != nil {
			return err
		}
	}
	// touch file first, so the modTime is BEFORE cache insertion
	if err = utils.TouchFile(nsInfos.ControlFile); err != nil {
		m.logger.ErrorContext(ctx, "utils.TouchFile", "err", err.Error())
		// ignore error
	}
	if err := m.cache.Set(ctx, namespace, data); err != nil {
		return err
	}
	return nil
}

func (m *Manager) reloadConfs(ctx context.Context, namespaces []string) error {
	// sequential order is important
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
	m.lockReload.Lock()
	defer m.lockReload.Unlock()
	if err := m.reloadConfs(ctx, nodes); err != nil {
		return nil, err
	}
	return map[string]string{"status": "OK."}, nil
}

func (m *Manager) Process(ctx context.Context, request Request) (any, error) {
	// special treatment for expire and pull_expire
	switch request.Method {
	case "expire":
		return m.expire(ctx, request)
	case "pull_expire":
		return nil, errors.ErrUnsupported
	}
	query, err := ExtractQuery(request.Key)
	if err != nil {
		return nil, utils.NewErrWithHeader("Process", err)
	}
	if _, supported := m.namespaces[query.Namespace]; !supported {
		// if namespace not supported, proxy to Perl pfconfig
		return nil, errors.ErrUnsupported
	}
	nsCache, err := m.getCache(ctx, query)
	if err != nil {
		return nil, utils.NewErrWithHeader("Process", err)
	}
	data, err := m.dispatchMethod(request, nsCache)
	if err != nil {
		return nil, utils.NewErrWithHeader("Process", err)
	}
	return data, nil
}
