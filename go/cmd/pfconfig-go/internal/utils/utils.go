// Package utils contains various helpers
package utils

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"time"
	"unsafe"
)

var trueFalseValues = map[string]bool{
	"enabled":  true,
	"enable":   true,
	"yes":      true,
	"y":        true,
	"Y":        true,
	"true":     true,
	"1":        true,
	"disabled": false,
	"disable":  false,
	"false":    false,
	"no":       false,
	"n":        false,
	"N":        false,
	"0":        false,
	"":         false,
}

// IsEnabled retur true if [s] is an "enabled/true" value in PF
func IsEnabled(s string) bool {
	if v, ok := trueFalseValues[s]; ok {
		return v
	}
	return false
}

// StringToBytes is an efficient string to []byte conversion using unsafe underlying pointer
func StringToBytes(s string) []byte {
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// NewValueFromType Creates a zero value for generic type T:
// For pointer types, returns a pointer to a new instance of the underlying type;
// For non-pointer types, returns the zero value;
func NewValueFromType[T any]() T {
	var x T
	t := reflect.TypeOf(x)
	if t != nil && t.Kind() == reflect.Pointer {
		elemType := t.Elem()
		return reflect.New(elemType).Interface().(T)
	}
	return x
}

// LastFileUpdate returns the last time the file was updated on disk
func LastFileUpdate(path string) (time.Time, error) {
	fileInfo, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return time.Now().UTC(), nil
		}
		return time.Now().UTC(), err
	}
	return fileInfo.ModTime().UTC(), nil
}

func TouchFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	return file.Close()
}

// RemoveIfExists remove an element of a slice if it exists
func RemoveIfExists[S ~[]E, E comparable](s S, v E) S {
	if i := slices.Index(s, v); i != -1 {
		s = append(s[:i], s[i+1:]...)
	}
	return s
}

func NewErrWithHeader(s string, err error) error {
	return errors.Join(errors.New(s), err)
}
