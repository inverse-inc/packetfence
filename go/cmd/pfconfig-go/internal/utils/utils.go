// Package utils contains various helpers
package utils

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

var trueFalseValues = map[string]bool{
	"enabled":  true,
	"yes":      true,
	"y":        true,
	"true":     true,
	"1":        true,
	"disabled": false,
	"false":    false,
	"no":       false,
	"n":        false,
	"0":        false,
	"":         false,
}

// IsEnabled return true if [s] is an "enabled/true" value in PF
func IsEnabled(s string) bool {
	if v, ok := trueFalseValues[strings.ToLower(strings.TrimSpace(s))]; ok {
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
			return time.Time{}, nil
		}
		return time.Now().UTC(), err
	}
	return fileInfo.ModTime().UTC(), nil
}

func TouchFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o660)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck
	tn := time.Now()
	return os.Chtimes(path, tn, tn)
}

// RemoveIfExists remove an element of a slice if it exists
func RemoveIfExists[S ~[]E, E comparable](s S, v E) S {
	if i := slices.Index(s, v); i != -1 {
		s = slices.Delete(s, i, i+1)
	}
	return s
}

func NewErrWithHeader(s string, err error) error {
	return fmt.Errorf("%s: %w", s, err)
}

type (
	JSONAnyBool     bool
	JSONIntOrString int
)

func (j *JSONAnyBool) UnmarshalJSON(data []byte) error {
	asString := strings.ReplaceAll(string(data), "\"", "")
	switch asString {
	case "0", "false", "null", "", "0.0":
		*j = false
	case "true", "1", "1.0":
		*j = true
	default:
		i, err := strconv.ParseInt(asString, 10, 64)
		if err != nil {
			*j = false
		} else {
			if i != 0 {
				*j = true
			} else {
				*j = false
			}
		}
	}
	return nil
}

func (j *JSONIntOrString) UnmarshalJSON(data []byte) error {
	if len(data) == 0 {
		*j = 0
		return errors.New("jsonIntOrString unmarshal error: empty input")
	}
	asString := strings.ReplaceAll(string(data), "\"", "")
	if asString == "null" {
		*j = JSONIntOrString(0)
		return nil
	}
	i, err := strconv.ParseInt(asString, 10, 64)
	if err != nil {
		tmp, err := strconv.ParseFloat(asString, 64)
		if err != nil {
			return fmt.Errorf("jsonIntOrString unmarshal error: invalid input %s", asString)
		}
		i = int64(tmp)
	}
	*j = JSONIntOrString(i) // note: we cast int64 to int
	return nil
}
