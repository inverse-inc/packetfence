package main

import (
	"path/filepath"
	"testing"
)

// processArgs registers flags on the global FlagSet: it can only run once per test binary,
// so everything is checked from a single call.
func TestProcessArgs(t *testing.T) {
	var p Pfconfig
	// as if read from pfconfig.conf (proto not set)
	p.NetConfig.Port = "1234"
	p.NetConfig.Socket = "/abs/x.sock"
	if err := processArgs(&p); err != nil {
		t.Fatal(err)
	}
	// Perl pfconfig::config::get_proto: section("general")->{proto} || "unix"
	if p.NetConfig.Proto != "unix" {
		t.Errorf("default proto %q, want \"unix\" like Perl", p.NetConfig.Proto)
	}
	if p.NetConfig.Port != "1234" {
		t.Errorf("pfconfig.conf port overwritten: %q", p.NetConfig.Port)
	}
	if p.NetConfig.PerlPort != "44441" || p.NetConfig.Host != "127.0.0.1" {
		t.Errorf("defaults: %+v", p.NetConfig)
	}
	if want := filepath.Join(pfFolder, perlPfconfigSocketPath); p.NetConfig.PerlSocket != want {
		t.Errorf("perl socket %q want %q", p.NetConfig.PerlSocket, want)
	}
	// an absolute socket path must stay absolute, not be re-rooted under pfFolder
	if p.NetConfig.Socket != "/abs/x.sock" {
		t.Errorf("absolute socket path rewritten to %q", p.NetConfig.Socket)
	}
}
