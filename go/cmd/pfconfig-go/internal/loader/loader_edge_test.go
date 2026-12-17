package loader

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The expected values below are what pf::IniFiles / Config::IniFiles (used by Perl
// pfconfig) produce, with pf's unarray_parameters joining multi-values with "\n".

func loadString(t *testing.T, content string) *Conf {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, content)
	c, err := LoadConf(p)
	if err != nil {
		t.Fatalf("LoadConf: %v", err)
	}
	return c
}

func TestLoadConfInlineCommentsKept(t *testing.T) {
	c := loadString(t, "[s]\npass=ab#cd;ef\nurl=http://x/a#frag\nnote=a ; b\nhash=a # b\n")
	want := map[string]string{
		"pass": "ab#cd;ef",
		"url":  "http://x/a#frag",
		"note": "a ; b",
		"hash": "a # b",
	}
	for k, v := range want {
		if got := c.Sections["s"][k]; got != v {
			t.Errorf("%s=%q, want %q (Config::IniFiles keeps trailing text)", k, got, v)
		}
	}
}

func TestLoadConfFullLineComments(t *testing.T) {
	c := loadString(t, "# top\n; top2\n[s]\n# inside\n;inside2\nk=v\n  # indented\n")
	if len(c.Sections["s"]) != 1 || c.Sections["s"]["k"] != "v" {
		t.Errorf("got %v", c.Sections["s"])
	}
}

func TestLoadConfQuotesKept(t *testing.T) {
	c := loadString(t, "[s]\nd=\"quoted\"\nq='single'\nb=`back`\nmid=a\"b\"c\n")
	want := map[string]string{
		"d":   `"quoted"`,
		"q":   `'single'`,
		"b":   "`back`",
		"mid": `a"b"c`,
	}
	for k, v := range want {
		if got := c.Sections["s"][k]; got != v {
			t.Errorf("%s=%q, want %q (Perl keeps quotes)", k, got, v)
		}
	}
}

func TestLoadConfRepeatedKeysJoined(t *testing.T) {
	c := loadString(t, "[s]\nk=a\nk=b\nk=c\n")
	if got := c.Sections["s"]["k"]; got != "a\nb\nc" {
		t.Errorf("k=%q, want %q (Perl multi-value joined with \\n)", got, "a\nb\nc")
	}
}

func TestLoadConfBackslashNotContinuation(t *testing.T) {
	c := loadString(t, "[s]\npath=C:\\dir\\\nnext=1\n")
	if got := c.Sections["s"]["path"]; got != `C:\dir\` {
		t.Errorf("path=%q, want %q", got, `C:\dir\`)
	}
	if got, ok := c.Sections["s"]["next"]; !ok || got != "1" {
		t.Errorf("next=%q ok=%v: line swallowed by continuation", got, ok)
	}
}

func TestLoadConfHeredoc(t *testing.T) {
	c := loadString(t, "[s]\nmsg=<<EOT\nline1\n  line2\n\nline4\nEOT\nafter=1\n")
	if got := c.Sections["s"]["msg"]; got != "line1\n  line2\n\nline4" {
		t.Errorf("msg=%q", got)
	}
	if c.Sections["s"]["after"] != "1" {
		t.Errorf("after heredoc: %v", c.Sections["s"])
	}
}

func TestLoadConfHeredocWithCommentChars(t *testing.T) {
	c := loadString(t, "[s]\nmsg=<<EOT\na # not a comment\n; nor this\n[notasection]\nEOT\n")
	if got := c.Sections["s"]["msg"]; got != "a # not a comment\n; nor this\n[notasection]" {
		t.Errorf("msg=%q", got)
	}
	if c.HasSection("notasection") {
		t.Error("heredoc content parsed as a section")
	}
}

func TestLoadConfCRLF(t *testing.T) {
	c := loadString(t, "[s]\r\nk=v\r\nempty=\r\n[t]\r\n")
	if got := c.Sections["s"]["k"]; got != "v" {
		t.Errorf("k=%q", got)
	}
	if !slices.Equal(c.SectionsOrdered, []string{"s", "t"}) {
		t.Errorf("sections %q", c.SectionsOrdered)
	}
	for _, sec := range c.Sections {
		for k, v := range sec {
			if strings.ContainsRune(k+v, '\r') {
				t.Errorf("\\r left in %q=%q", k, v)
			}
		}
	}
}

func TestLoadConfUTF8AndBOM(t *testing.T) {
	c := loadString(t, "\xEF\xBB\xBF[sé]\nname=café ünï 日本\n")
	if got := c.Sections["sé"]["name"]; got != "café ünï 日本" {
		t.Errorf("name=%q sections=%q", got, c.SectionsOrdered)
	}
}

func TestLoadConfValueWithEquals(t *testing.T) {
	c := loadString(t, "[s]\nurl=http://h/?a=b&c=d\nk = = x\n")
	if got := c.Sections["s"]["url"]; got != "http://h/?a=b&c=d" {
		t.Errorf("url=%q", got)
	}
	if got := c.Sections["s"]["k"]; got != "= x" {
		t.Errorf("k=%q", got)
	}
}

func TestLoadConfKeyCasePreserved(t *testing.T) {
	c := loadString(t, "[Sect]\ntrunkPort=1\nIP=2\n")
	if !c.HasSection("Sect") || c.HasSection("sect") {
		t.Errorf("section case: %q", c.SectionsOrdered)
	}
	if c.Sections["Sect"]["trunkPort"] != "1" || c.Sections["Sect"]["IP"] != "2" {
		t.Errorf("key case: %v", c.Sections["Sect"])
	}
}

func TestLoadConfSectionNameEdge(t *testing.T) {
	c := loadString(t, "[a b]\n[00:11:22:33:44:55]\n[x.y-z]\n[DEFAULT]\nk=1\n")
	for _, name := range []string{"a b", "00:11:22:33:44:55", "x.y-z", "DEFAULT"} {
		if !c.HasSection(name) {
			t.Errorf("missing section %q in %q", name, c.SectionsOrdered)
		}
	}
	if c.Sections["DEFAULT"]["k"] != "1" {
		t.Error("[DEFAULT] must be a regular section")
	}
}

func TestLoadConfDuplicateSectionsMerged(t *testing.T) {
	c := loadString(t, "[s]\na=1\n[t]\n[s]\nb=2\n")
	if c.Sections["s"]["a"] != "1" || c.Sections["s"]["b"] != "2" {
		t.Errorf("s=%v", c.Sections["s"])
	}
	if !slices.Equal(c.SectionsOrdered, []string{"s", "t"}) {
		t.Errorf("order %q", c.SectionsOrdered)
	}
}

func TestLoadConfKeyWithoutValue(t *testing.T) {
	c := loadString(t, "[s]\nk=\nspaces=   \n")
	if v, ok := c.Sections["s"]["k"]; !ok || v != "" {
		t.Errorf("k=%q ok=%v", v, ok)
	}
	if v := c.Sections["s"]["spaces"]; v != "" {
		t.Errorf("spaces=%q", v)
	}
}

func TestLoadConfDefaultsOverride(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.conf")
	write(t, p+".defaults", "[s]\na=default\nb=default\n[only_defaults]\n")
	write(t, p, "[s]\na=mine\n")
	c, err := LoadConf(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Sections["s"]["a"] != "mine" || c.Sections["s"]["b"] != "default" {
		t.Errorf("merge: %v", c.Sections["s"])
	}
	if !c.HasSection("only_defaults") {
		t.Error("section from .defaults missing")
	}
}

func TestLoadConfOnlyDefaultsNoFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.conf")
	write(t, p+".defaults", "[s]\n")
	if _, err := LoadConf(p); err == nil {
		t.Error("main file missing: error expected (Perl -allowempty is handled by the caller)")
	}
}

func TestLoadConfDirectoryInsteadOfFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.conf")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConf(p); err == nil {
		t.Error("a directory must not load")
	}
}

func TestLoadConfUnclosedSection(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.conf")
	write(t, p, "[s\nk=v\n")
	if _, err := LoadConf(p); err == nil {
		t.Error("unclosed section header must fail")
	}
}

// ---------------------------------------------------------------------------
// envsubst: pf::IniFiles runs the whole file through Template Toolkit
// ---------------------------------------------------------------------------

func TestEnvOrDefaultEmptyEnvUsesDefault(t *testing.T) {
	// pf::IniFiles env_or_default: empty value -> default
	t.Setenv("PFCONFIG_TEST_EMPTY", "")
	if got := perlExpand(`[% ENV.env_or_default("PFCONFIG_TEST_EMPTY", "dflt") %]`); got != "dflt" {
		t.Errorf("got %q, want dflt", got)
	}
}

func TestEnvOrDefaultUnexpandedApacheVar(t *testing.T) {
	// pf::IniFiles env_or_default: a value equal to ${NAME} means unset -> default
	t.Setenv("PFCONFIG_TEST_APACHE", "${PFCONFIG_TEST_APACHE}")
	if got := perlExpand(`[% ENV.env_or_default("PFCONFIG_TEST_APACHE", "dflt") %]`); got != "dflt" {
		t.Errorf("got %q, want dflt", got)
	}
}

func TestEnvOrDefaultEscapedQuotes(t *testing.T) {
	if got := perlExpand(`[% ENV.env_or_default("PFCONFIG_TEST_UNSET_X", "a\"b") %]`); got != `a"b` {
		t.Errorf("got %q, want %q", got, `a"b`)
	}
	if got := perlExpand(`[% ENV.env_or_default('PFCONFIG_TEST_UNSET_X', 'it\'s') %]`); got != "it's" {
		t.Errorf("got %q, want %q", got, "it's")
	}
}

func TestEnvOrDefaultEmptyDefault(t *testing.T) {
	if got := perlExpand(`x[% ENV.env_or_default("PFCONFIG_TEST_UNSET_X", "") %]y`); got != "xy" {
		t.Errorf("got %q", got)
	}
}

func TestEnvOrDefaultMalformedLeftAlone(t *testing.T) {
	for _, in := range []string{
		`[% ENV.env_or_default("A") %]`,
		`[% ENV.env_or_default("A", "b" %]`,
		`[% ENV.other("A", "b") %]`,
		`ENV.env_or_default("A", "b")`,
	} {
		if got := perlExpand(in); got != in {
			t.Errorf("perlExpand(%q)=%q, must be left untouched", in, got)
		}
	}
}

func TestEnvOrDefaultInKey(t *testing.T) {
	t.Setenv("PFCONFIG_TEST_KEY", "realkey")
	c := loadString(t, "[s]\n[% ENV.env_or_default(\"PFCONFIG_TEST_KEY\", \"k\") %]=v\n")
	if c.Sections["s"]["realkey"] != "v" {
		t.Errorf("keys are templated too in Perl: %v", c.Sections["s"])
	}
}

func TestEnvOrDefaultInSectionAndValue(t *testing.T) {
	t.Setenv("PFCONFIG_TEST_SECT", "prod")
	t.Setenv("PFCONFIG_TEST_HOST", "db.local")
	c := loadString(t, "[[% ENV.env_or_default(\"PFCONFIG_TEST_SECT\", \"dev\") %]]\nhost=[% ENV.env_or_default(\"PFCONFIG_TEST_HOST\", \"localhost\") %]:5432\n")
	if c.Sections["prod"]["host"] != "db.local:5432" {
		t.Errorf("got %v", c.Sections)
	}
}
