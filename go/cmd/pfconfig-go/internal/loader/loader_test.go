package loader

import "testing"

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
		{`[% ENV.env_or_default('PF_TEST_EMPTY','1') %]`, ""},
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
