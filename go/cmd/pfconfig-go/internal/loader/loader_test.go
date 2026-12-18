package loader

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfBasic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, "[zeta]\nk=1\n\n[alpha]\nk = two \nempty=\n\n[mid]\n")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"zeta", "alpha", "mid"}; !slices.Equal(c.SectionsOrdered, want) {
		t.Errorf("order %v want %v", c.SectionsOrdered, want)
	}
	if c.Sections["alpha"]["k"] != "two" {
		t.Errorf("value not trimmed: %q", c.Sections["alpha"]["k"])
	}
	if v, ok := c.Sections["alpha"]["empty"]; !ok || v != "" {
		t.Error("empty value must be kept")
	}
	if s, ok := c.GetSection("mid"); !ok || len(s) != 0 {
		t.Error("empty section must exist")
	}
	if !c.HasSection("zeta") || c.HasSection("nope") {
		t.Error("HasSection")
	}
	if c.ReadAt.IsZero() {
		t.Error("ReadAt not set")
	}
	if got := c.GetSectionsKeys(); !slices.Equal(got, c.SectionsOrdered) {
		t.Error("GetSectionsKeys")
	}
	secs := c.GetSections()
	if len(secs) < 3 || secs[len(secs)-3]["k"] != "1" {
		t.Errorf("GetSections %v", secs)
	}
}

func TestLoadConfNoDefaultLeak(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, "[a]\nx=1\n[b]\ny=2\n")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.HasSection(defaultIniSectionName) {
		t.Errorf("section %q leaked", defaultIniSectionName)
	}
	if len(c.Sections) != 2 {
		t.Errorf("sections: %v", c.Sections)
	}
}

func TestLoadConfDefaultsFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.conf")
	write(t, p+".defaults", "[a]\nx=default\nonly_default=1\n[b]\nz=3\n")
	write(t, p, "[a]\nx=override\n")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Sections["a"]["x"] != "override" {
		t.Errorf("file must override defaults: %v", c.Sections["a"])
	}
	if c.Sections["a"]["only_default"] != "1" {
		t.Error("defaults must be merged")
	}
	if c.Sections["b"]["z"] != "3" {
		t.Error("default-only section must be present")
	}
}

func TestLoadConfEnvExpand(t *testing.T) {
	t.Setenv("PF_LC_SET", "envval")
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, "[a]\nx=[% ENV.env_or_default('PF_LC_SET','d') %]\ny=[% ENV.env_or_default('PF_LC_UNSET','d') %]\n")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Sections["a"]["x"] != "envval" || c.Sections["a"]["y"] != "d" {
		t.Errorf("got %v", c.Sections["a"])
	}
}

func TestLoadConfMissingFile(t *testing.T) {
	if _, err := LoadConf(filepath.Join(t.TempDir(), "nope.conf")); err == nil {
		t.Error("expected error for missing file")
	}
}

func TestLoadConfEmptyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, "")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.SectionsOrdered) != 0 {
		t.Errorf("got %v", c)
	}
}

func TestLoadConfComments(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, "# comment\n[a]\n; other\nk=v\n")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Sections["a"]) != 1 {
		t.Errorf("got %v", c.Sections["a"])
	}
}

func TestPerlExpandMultiple(t *testing.T) {
	t.Setenv("PF_PX_A", "A")
	if got := perlExpand(`[% ENV.env_or_default( 'PF_PX_A' , 'x' ) %]-[% ENV.env_or_default('PF_PX_NO','y') %]`); got != "A-y" {
		t.Errorf("got %q", got)
	}
	if got := perlExpand(`[% not a template %]`); got != "[% not a template %]" {
		t.Errorf("got %q", got)
	}
}

func TestPerlExpand(t *testing.T) {
	t.Setenv("PF_TEST_SET", "fromenv")
	t.Setenv("PF_TEST_EMPTY", "")
	tests := []struct{ in, want string }{
		{`plain`, "plain"},
		{`  spaced  `, "spaced"},
		{`[% ENV.env_or_default('PF_TEST_UNSET','1') %]`, "1"},
		{`[% ENV.env_or_default("PF_TEST_UNSET","1") %]`, "1"},
		{`[% ENV.env_or_default('PF_TEST_SET','1') %]`, "fromenv"},
		{`[% ENV.env_or_default("PF_TEST_SET",'1') %]`, "fromenv"},
		{`[% ENV.env_or_default('PF_TEST_UNSET','') %]`, ""},
		{`[% ENV.env_or_default('PF_TEST_EMPTY','1') %]`, "1"},
		{`[% ENV.env_or_default('PF_TEST_UNSET','it\'s') %]`, "it\\'s"},
		{`a[% ENV.env_or_default('PF_TEST_UNSET','x') %]b[% ENV.env_or_default('PF_TEST_SET','y') %]c`, "axbfromenvc"},
		{`[% ENV.env_or_default('PF_TEST_UNSET',"'\"a'b'") %]`, "'\\\"a'b'"},
	}
	for _, tt := range tests {
		if got := perlExpand(tt.in); got != tt.want {
			t.Errorf("perlExpand(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
