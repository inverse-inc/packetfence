package manager

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/loader"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
)

type MethodFunc func(request Request, data any) (map[string]any, error)

var methodsFuncs = map[string]MethodFunc{
	"hash_element":       hashElement,
	"element":            element,
	"keys":               keys,
	"key_exists":         keyExists,
	"next_key":           nextKey,
	"array_element":      arrayElement,
	"array_size":         arraySize,
	"array_index_exists": arrayIndexExists,
	//"expire" and "pull_expire" treated before since it requires a lock
}

var ErrMethodNotSupported = errors.New("method not supported")

func (m *Manager) dispatchMethod(request Request, namespace any) (map[string]any, error) {
	fun, ok := methodsFuncs[request.Method]
	if !ok {
		return nil, ErrMethodNotSupported
	}
	return fun(request, namespace)
}

func arrayElement(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.ArrayData)
	if !ok {
		return nil, ns.ErrExpectedArrayData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	query, _ := ExtractQuery(request.Key) // already checked
	if len(query.Key) == 0 {
		return map[string]any{"element": conf.Values}, nil
	} else {
		index, err := strconv.ParseInt(query.Key, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid array key '%s'", query.Key)
		}
		if index < 0 || index >= int64(len(conf.Values)) {
			return nil, fmt.Errorf("invalid array key '%s'", query.Key)
		}
		return map[string]any{"element": conf.Values[index]}, nil
	}
}

func arrayIndexExists(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.ArrayData)
	if !ok {
		return nil, ns.ErrExpectedArrayData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	result := 1
	if request.Index < 0 || int(request.Index) >= len(conf.Values) {
		result = 0
	}
	return map[string]any{"result": result}, nil
}

func arraySize(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.ArrayData)
	if !ok {
		return nil, ns.ErrExpectedArrayData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	return map[string]any{"size": len(conf.Values)}, nil
}

func nextKey(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.HashData)
	if !ok {
		return nil, ns.ErrExpectedHashData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	var nextKey any = nil
	if len(request.LastKey) == 0 || request.LastKey == "0" { // perl compat
		if len(conf.SectionsOrdered) != 0 {
			nextKey = conf.SectionsOrdered[0]
		}
	} else {
		i := slices.Index(conf.SectionsOrdered, request.LastKey)
		if i == len(conf.SectionsOrdered)-1 {
			nextKey = nil // the end
		} else { // -1 => 0 etc
			nextKey = conf.SectionsOrdered[i+1]
		}
	}
	return map[string]any{"next_key": nextKey}, nil
}

func keyExists(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.HashData)
	if !ok {
		return nil, ns.ErrExpectedHashData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	tmp := 0
	if _, ok := conf.Sections[request.Search]; ok {
		tmp = 1
	}
	return map[string]any{
		"result": tmp,
	}, nil
}

func keys(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.HashData)
	if !ok {
		return nil, ns.ErrExpectedHashData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	return map[string]any{"keys": conf.SectionsOrdered}, nil
}

// element returns the scalar requested
func element(request Request, data any) (map[string]any, error) {
	if data == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	switch conf := data.(type) {
	case *ns.ScalarData:
		return map[string]any{"element": conf.Value}, nil
	case *ns.ArrayData:
		return map[string]any{"element": conf.Values}, nil
	case *ns.HashData:
		return map[string]any{"element": conf.Sections}, nil
	default:
		return nil, ns.ErrInvalidType // error here = code issue
	}
}

// hashElement returns the hash requested as a map[string]any
func hashElement(request Request, data any) (map[string]any, error) {
	conf, ok := data.(*ns.HashData)
	if !ok {
		return nil, ns.ErrExpectedHashData
	}
	if conf == nil {
		return nil, ns.ErrExpectedNonNilData
	}
	query, _ := ExtractQuery(request.Key) // already checked
	tmp := map[string]any{
		"element": nil,
	}
	if len(query.Key) == 0 { // whole conf
		if request.Encoding == "json" {
			tmp["element"] = conf.Sections
		} else {
			tmp["element"] = loader.IxHash(conf.Sections)
		}
	} else { // section
		section, ok := conf.Sections[query.Key]
		if !ok {
			return nil, fmt.Errorf("hash key '%s' does not exist", query.Key)
		}
		tmp["element"] = section
	}
	return tmp, nil
}
