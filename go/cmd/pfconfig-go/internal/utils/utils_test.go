package utils

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestIsEnabled(t *testing.T) {
	tests := map[string]bool{
		"enabled": true, "ENABLED": true, " yes ": true, "Y": true, "y": true, "true": true, "True": true, "1": true, "enable": true,
		"disabled": false, "no": false, "N": false, "0": false, "": false, "false": false, "disable": false,
		"garbage": false, "2": false, "   ": false,
	}
	for in, want := range tests {
		if got := IsEnabled(in); got != want {
			t.Errorf("IsEnabled(%q)=%v want %v", in, got, want)
		}
	}
}

func TestStringToBytes(t *testing.T) {
	if string(StringToBytes("hello")) != "hello" {
		t.Error("bad conversion")
	}
	if len(StringToBytes("")) != 0 {
		t.Error("empty string must give empty slice")
	}
}

func TestNewValueFromType(t *testing.T) {
	type s struct{ A int }
	p := NewValueFromType[*s]()
	if p == nil {
		t.Fatal("pointer type must be allocated")
	}
	p.A = 3
	if v := NewValueFromType[s](); v.A != 0 {
		t.Error("struct must be zero")
	}
	if v := NewValueFromType[int](); v != 0 {
		t.Error("int must be zero")
	}
	if v := NewValueFromType[any](); v != nil {
		t.Error("interface must be nil")
	}
	if v := NewValueFromType[[]string](); v != nil {
		t.Error("slice must be nil")
	}
}

func TestLastFileUpdate(t *testing.T) {
	dir := t.TempDir()
	// missing file: treated as old (no reload)
	got, err := LastFileUpdate(filepath.Join(dir, "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Before(time.Now().Add(-time.Hour)) {
		t.Errorf("missing file must be reported as old, got %v", got)
	}
	// existing file
	p := filepath.Join(dir, "f")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2021, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(p, want, want); err != nil {
		t.Fatal(err)
	}
	got, err = LastFileUpdate(p)
	if err != nil || !got.Equal(want) {
		t.Errorf("got %v %v want %v", got, err, want)
	}
	// other error (ENOTDIR)
	if _, err = LastFileUpdate(filepath.Join(p, "child")); err == nil {
		t.Error("expected error when parent is a file")
	}
}

func TestTouchFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ctl")
	if err := TouchFile(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("file must be created")
	}
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(p, old, old)
	if err := TouchFile(p); err != nil {
		t.Fatal(err)
	}
	mt, _ := LastFileUpdate(p)
	if time.Since(mt) > time.Minute {
		t.Errorf("mtime not updated: %v", mt)
	}
}

func TestTouchFileBadPath(t *testing.T) {
	// must return an error and must not panic (f is nil)
	if err := TouchFile(filepath.Join(t.TempDir(), "no", "such", "dir", "f")); err == nil {
		t.Error("expected error")
	}
}

func TestRemoveIfExists(t *testing.T) {
	tests := []struct {
		in   []string
		v    string
		want []string
	}{
		{[]string{"a", "b", "c"}, "b", []string{"a", "c"}},
		{[]string{"a", "b", "c"}, "a", []string{"b", "c"}},
		{[]string{"a", "b", "c"}, "c", []string{"a", "b"}},
		{[]string{"a", "b"}, "z", []string{"a", "b"}},
		{[]string{}, "z", []string{}},
		{nil, "z", nil},
		{[]string{"a", "a"}, "a", []string{"a"}},
	}
	for _, tt := range tests {
		if got := RemoveIfExists(tt.in, tt.v); !slices.Equal(got, tt.want) {
			t.Errorf("RemoveIfExists(%v,%q)=%v want %v", tt.in, tt.v, got, tt.want)
		}
	}
}

func TestNewErrWithHeader(t *testing.T) {
	base := errors.New("boom")
	err := NewErrWithHeader("hdr", base)
	if !errors.Is(err, base) {
		t.Error("must wrap")
	}
	if err.Error() != "hdr: boom" {
		t.Errorf("got %q", err.Error())
	}
}

func TestJsonSpecialTypes(t *testing.T) {
	type TestData struct {
		A JSONAnyBool     `json:"A"`
		B JSONIntOrString `json:"B"`
	}
	tests := []struct {
		Req      string
		Expected TestData
	}{
		{`{"A":true,"B":1}`, TestData{true, 1}},
		{`{"A":false,"B":0}`, TestData{false, 0}},
		{`{"A":"1","B":"-1"}`, TestData{true, -1}},
		{`{"A":0,"B":"-1024"}`, TestData{false, -1024}},
		{`{"A":"false","B":-38293}`, TestData{false, -38293}},
	}
	for _, toTest := range tests {
		var data TestData
		if err := json.Unmarshal(StringToBytes(toTest.Req), &data); err != nil {
			t.Fatal(err)
		}
		if !cmp.Equal(toTest.Expected, data) {
			t.Logf("diff expected: %s", cmp.Diff(toTest.Expected, data))
			t.Fail()
		}
	}
}
