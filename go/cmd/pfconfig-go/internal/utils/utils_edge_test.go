package utils

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJSONAnyBoolPerlValues(t *testing.T) {
	tests := []struct {
		in      string
		want    JSONAnyBool
		wantErr bool
	}{
		{`true`, true, false},
		{`false`, false, false},
		{`1`, true, false},
		{`0`, false, false},
		{`"1"`, true, false},
		{`"0"`, false, false},
		{`"true"`, true, false},
		{`"false"`, false, false},
		// Perl undef
		{`null`, false, false},
		// Perl truthiness: "" is false, any other number is true
		{`""`, false, false},
		{`2`, true, false},
		{`-1`, true, false},
		{`"2"`, true, false},
		{`0.0`, false, false},
		// not booleans at all
		{`[]`, false, false},
		{`{}`, false, false},
	}
	for _, tt := range tests {
		var got JSONAnyBool = !tt.want // make sure the value is written
		err := json.Unmarshal([]byte(tt.in), &got)
		if (err != nil) != tt.wantErr {
			t.Errorf("%s: err=%v wantErr=%v", tt.in, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && tt.in != "null" && got != tt.want {
			t.Errorf("%s: got %v want %v", tt.in, got, tt.want)
		}
	}
}

func TestJSONIntOrStringValues(t *testing.T) {
	tests := []struct {
		in      string
		want    JSONIntOrString
		wantErr bool
	}{
		{`3`, 3, false},
		{`"3"`, 3, false},
		{`-7`, -7, false},
		{`"-7"`, -7, false},
		{`null`, 0, false}, // Perl undef
		{`1.0`, 1, false},  // Perl may numify to a float
		{`"abc"`, 0, true},
		{`""`, 0, true},
		{`true`, 0, true},
	}
	for _, tt := range tests {
		var got JSONIntOrString
		err := json.Unmarshal([]byte(tt.in), &got)
		if (err != nil) != tt.wantErr {
			t.Errorf("%s: err=%v wantErr=%v", tt.in, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && got != tt.want {
			t.Errorf("%s: got %v want %v", tt.in, got, tt.want)
		}
	}
}

func TestJSONIntOrStringInStruct(t *testing.T) {
	var s struct {
		I JSONIntOrString `json:"i,omitempty"`
		B JSONAnyBool     `json:"b,omitempty"`
	}
	if err := json.Unmarshal([]byte(`{}`), &s); err != nil || s.I != 0 || s.B {
		t.Errorf("missing fields: %+v %v", s, err)
	}
}

func TestIsEnabledEdge(t *testing.T) {
	for in, want := range map[string]bool{
		"  YES  ": true, "Enabled": true, "\ttrue\n": true,
		"on": false, "2": false, "yes please": false, "ye": false,
	} {
		if got := IsEnabled(in); got != want {
			t.Errorf("IsEnabled(%q)=%v want %v", in, got, want)
		}
	}
}

func TestLastFileUpdateNotADirectory(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// stat error other than "not exist" must be reported
	if _, err := LastFileUpdate(filepath.Join(f, "child")); err == nil {
		t.Error("ENOTDIR must be returned as an error")
	}
}

func TestLastFileUpdateIsUTC(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LastFileUpdate(f)
	if err != nil || got.Location() != time.UTC {
		t.Errorf("%v %v", got, err)
	}
	if time.Since(got) > time.Minute || time.Since(got) < -time.Minute {
		t.Errorf("mtime far from now: %v", got)
	}
}

func TestTouchFileExistingKeepsContent(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(f, old, old)
	if err := TouchFile(f); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f)
	if string(b) != "data" {
		t.Errorf("content changed: %q", b)
	}
	fi, _ := os.Stat(f)
	if fi.ModTime().Before(time.Now().Add(-time.Minute)) {
		t.Error("mtime not updated")
	}
}

func TestStringToBytesEmpty(t *testing.T) {
	if b := StringToBytes(""); len(b) != 0 {
		t.Errorf("%v", b)
	}
}

func TestRemoveIfExistsOnlyFirst(t *testing.T) {
	got := RemoveIfExists([]int{1, 2, 1}, 1)
	if len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Errorf("%v", got)
	}
	if got := RemoveIfExists([]int(nil), 1); len(got) != 0 {
		t.Errorf("%v", got)
	}
}
