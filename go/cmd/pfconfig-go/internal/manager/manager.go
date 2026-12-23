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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/loader"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/utils"
)

type Request struct {
	Method           string                `json:"method,omitempty"`
	Key              string                `json:"key,omitempty"`      // NAME::SPACE[::SUBNAMESPACE][(overlay)][;KEY]
	Encoding         string                `json:"encoding,omitempty"` // "sereal" or "json"
	LastKey          string                `json:"last_key,omitempty"`
	Namespace        string                `json:"namespace,omitempty"`
	Search           string                `json:"search,omitempty"`
	NoLastTouchCache utils.JSONAnyBool     `json:"no_last_touch_cache,omitempty"`
	Light            utils.JSONAnyBool     `json:"light,omitempty"`
	Index            utils.JSONIntOrString `json:"index,omitempty"`
}

type Manager struct {
	logger         *slog.Logger
	namespaces     map[string]*ns.NamespaceInfos
	cache          *cache.ShardedCache[string, any]
	nsGraph        *Graph
	pfFolder       string
	lockReload     sync.RWMutex
	lastTouchCache atomic.Int64
}

type Query struct {
	CacheKey  string // NAME::SPACE(OVERLAY), never empty, normalized with overlay, even empty
	Namespace string // NAME::SPACE, never empty, no overlay, not normalized
	Overlay   string //(OVERLAY), can be empty
	Key       string // ;KEY, can be empty
}

var (
	ErrInvalidQuery = errors.New("invalid query")
	ErrNotInCache   = errors.New("namespace not in cache")
	queryRegex      = regexp.MustCompile(`^(\w+(?:\:\:\w+)*)(?:\(([^;]*)\))?(?:;([^;]+))?$`)
)

func ExtractQuery(s string) (Query, error) {
	data := queryRegex.FindStringSubmatch(strings.TrimSpace(s))
	if data == nil {
		return Query{}, fmt.Errorf("bad request key format '%s'", s)
	}
	// the normalized namespace is the PK
	return Query{
		CacheKey:  data[1] + "(" + data[2] + ")",
		Namespace: data[1],
		Overlay:   data[2],
		Key:       data[3],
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
		m.UpdateLastTouchCache()
	}
	return &m
}

func (m *Manager) getCache(query Query) (any, error) {
	m.lockReload.RLock()
	nsCache, ok := m.cache.Get(query.CacheKey)
	m.lockReload.RUnlock()
	if !ok {
		// TODO: new overlay or namespace not yet built
		return nil, ErrNotInCache
	}
	nsInfos := m.namespaces[query.Namespace] // already checked
	lastConfigUpdate := utils.LastFileUpdate(nsInfos.ControlFile)
	if lastConfigUpdate.After(nsCache.InsertedAt) {
		// TODO: improve lock perf, right now it lock everything, but it's 100% safe
		m.lockReload.Lock()
		defer m.lockReload.Unlock()
		// conf could have been updated in between
		doubleCheckCache, _ := m.cache.Get(query.CacheKey)
		if lastConfigUpdate.After(doubleCheckCache.InsertedAt) {
			nodes := m.nsGraph.GetNodesFrom(query.Namespace)
			if err := m.reloadConfs(nodes); err != nil {
				// return last known value
				return doubleCheckCache.Value, nil
			}
			m.UpdateLastTouchCache()
		}
		nsCache, _ = m.cache.Get(query.CacheKey)
	}
	return nsCache.Value, nil
}

func (m *Manager) LoadConfigs() error {
	graph, err := NamespacesToGraph(slices.Collect(maps.Values(m.namespaces)))
	if err != nil {
		return err
	}
	if err = graph.TopologicalOrder(); err != nil {
		return err
	}
	m.lockReload.Lock()
	defer m.lockReload.Unlock()
	m.nsGraph = graph
	return m.reloadConfs(m.nsGraph.GetNodesKeys())
}

func (m *Manager) loadNamespace(namespace string) (any, time.Time, error) {
	nsInfos := m.namespaces[namespace] // key exists at this point (else fatal)
	var conf any
	var readAt time.Time
	if nsInfos.Type() == ns.NamespaceConfig && nsInfos.ConfFile != nil {
		confFile, err := loader.LoadConf(*nsInfos.ConfFile)
		if err != nil {
			return nil, time.Time{}, err
		}
		_ = utils.TouchFile(*nsInfos.ConfFile)
		conf = ns.NewHashData(confFile.Sections, confFile.SectionsOrdered)
		readAt = confFile.ReadAt
	} else {
		conf = nil
		readAt = time.Now()
	}
	var data any
	var err error
	if nsInfos.Build != nil {
		bd := ns.BuildData{
			Data: conf,
		}
		if len(nsInfos.DepResources) > 0 {
			bd.Deps = make(map[string]any, len(nsInfos.DepResources))
			for _, dep := range nsInfos.DepResources {
				c, ok := m.cache.Get(dep + "()")
				if !ok { // topological order ensure we have the dependencies
					// (fatal) error here means bad namespace definition or cyclic dep, already checked before
					return nil, time.Time{}, fmt.Errorf("no dependency %s in cache", dep)
				}
				bd.Deps[dep] = c.Value
			}
		}
		data, err = nsInfos.Build(&bd)
		if err != nil {
			return nil, time.Time{}, err
		}
	}
	return data, readAt, nil
}

func (m *Manager) reloadConfs(namespaces []string) error {
	// preload confs outside of the lock, only update if no error
	newConfs := make(map[string]struct {
		data   any
		readAt time.Time
	}, len(namespaces))
	// sequential order is important
	for _, key := range namespaces {
		data, readAt, err := m.loadNamespace(key)
		if err != nil {
			return err
		}
		newConfs[key] = struct {
			data   any
			readAt time.Time
		}{data, readAt}
	}
	// update updated confs only if no errors
	for key, data := range newConfs {
		m.cache.SetWithTime(key+"()", data.data, data.readAt)
	}
	return nil
}

func (m *Manager) expire(namespace string) (map[string]any, error) {
	var nodes []string
	if namespace == "__all__" {
		nodes = m.nsGraph.GetNodesKeys()
	} else {
		nodes = m.nsGraph.GetNodesFrom(namespace)
	}
	m.lockReload.Lock()
	defer m.lockReload.Unlock()
	if err := m.reloadConfs(nodes); err != nil {
		return nil, err
	}
	m.UpdateLastTouchCache()
	return map[string]any{"status": "OK."}, nil
}

func (m *Manager) LastTouchCache() int64 {
	return m.lastTouchCache.Load()
}

func (m *Manager) UpdateLastTouchCache() {
	m.lastTouchCache.Store(time.Now().Unix())
}

func (m *Manager) Process(ctx context.Context, request Request) (map[string]any, error) {
	// special treatment for expire and pull_expire
	switch request.Method {
	case "expire":
		if request.Namespace == "__all__" {
			return m.expire("__all__")
		}
		query, err := ExtractQuery(request.Namespace)
		if err != nil {
			return nil, ErrInvalidQuery
		}
		if _, supported := m.namespaces[query.Namespace]; !supported {
			return nil, errors.ErrUnsupported
		}
		return m.expire(query.Namespace)
	case "pull_expire":
		return nil, errors.ErrUnsupported
	}
	query, err := ExtractQuery(request.Key)
	if err != nil {
		return nil, ErrInvalidQuery
	}
	if _, supported := m.namespaces[query.Namespace]; !supported {
		// if namespace not supported, proxy to Perl pfconfig
		return nil, errors.ErrUnsupported
	}
	nsCache, err := m.getCache(query)
	if err != nil {
		return nil, err
	}
	return m.dispatchMethod(request, nsCache)
}
