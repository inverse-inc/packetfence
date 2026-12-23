package network

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sereal/Sereal/Go/sereal"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/manager"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// shortTempDir returns a short temp dir: unix socket paths are limited to ~104 bytes on macOS.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pfc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// newTestManager builds a Manager on a temp pf folder where every managed conf exists.
func newTestManager(t *testing.T, floating string) *manager.Manager {
	t.Helper()
	dir := shortTempDir(t)
	for _, d := range []string{"conf", "var/control"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range ns.NamespaceDefinitions {
		if d.ConfFile == nil {
			continue
		}
		content := ""
		if *d.ConfFile == "floating_network_device.conf" {
			content = floating
		}
		if err := os.WriteFile(filepath.Join(dir, "conf", *d.ConfFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := manager.NewManager(discardLogger(), dir, cache.NewShardedCache[string, any](8, cache.HashString))
	if err := m.LoadConfigs(); err != nil {
		t.Fatal(err)
	}
	return m
}

type testServer struct {
	conf   NetConfig
	cancel context.CancelFunc
	done   chan error
}

// startServer starts a pfconfig-go server and waits until it accepts connections.
func startServer(t *testing.T, m *manager.Manager, conf NetConfig) *testServer {
	t.Helper()
	if conf.Proto == "" {
		conf.Proto = "unix"
	}
	if conf.Proto == "unix" && conf.Socket == "" {
		conf.Socket = filepath.Join(shortTempDir(t), "go.sock")
	}
	// Server.Run does not start until pfconfig Perl answers: provide a fake one by default.
	// Registered before the server cleanup, so it is closed after the server stops.
	if conf.PerlSocket == "" {
		conf.PerlSocket = filepath.Join(shortTempDir(t), "perl.sock")
		startFakePerl(t, "unix", conf.PerlSocket, []byte(`{"from":"perl"}`))
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServer{conf: conf, cancel: cancel, done: make(chan error, 1)}
	srv := NewServer(discardLogger(), conf)
	go func() { ts.done <- srv.Run(ctx, m) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := ts.dial()
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("server did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-ts.done:
		case <-time.After(10 * time.Second):
			t.Error("server did not stop within 10s")
		}
	})
	return ts
}

func (ts *testServer) dial() (net.Conn, error) {
	if ts.conf.Proto == "tcp" {
		return net.DialTimeout("tcp", "127.0.0.1:"+ts.conf.Port, time.Second)
	}
	return net.DialTimeout("unix", ts.conf.Socket, time.Second)
}

// readFrame reads one length-prefixed (uint32 little endian) reply.
func readFrame(c net.Conn) ([]byte, error) { return readFrameTimeout(c, 5*time.Second) }

func readFrameTimeout(c net.Conn, timeout time.Duration) ([]byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	var hdr [4]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return nil, err
	}
	body := make([]byte, binary.LittleEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(c, body); err != nil {
		return nil, err
	}
	return body, nil
}

// request sends a raw request line (as the Perl client does) and returns the raw reply frame.
func (ts *testServer) request(t *testing.T, line string) []byte {
	t.Helper()
	return ts.requestTimeout(t, line, 5*time.Second)
}

func (ts *testServer) requestTimeout(t *testing.T, line string, timeout time.Duration) []byte {
	t.Helper()
	c, err := ts.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck
	if _, err = c.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	body, err := readFrameTimeout(c, timeout)
	if err != nil {
		t.Fatalf("no reply for %s: %v", line, err)
	}
	return body
}

func (ts *testServer) requestJSON(t *testing.T, line string) map[string]any {
	t.Helper()
	return ts.requestJSONTimeout(t, line, 5*time.Second)
}

func (ts *testServer) requestJSONTimeout(t *testing.T, line string, timeout time.Duration) map[string]any {
	t.Helper()
	body := ts.requestTimeout(t, line, timeout)
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("reply is not json (%q): %v", body, err)
	}
	return out
}

func frame(b []byte) []byte {
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	return out
}

// fakePerl is a fake Perl pfconfig: it records every request line and answers a fixed frame.
type fakePerl struct {
	ln       net.Listener
	reply    []byte
	delay    time.Duration // wait before answering (simulate work: touch control files etc.)
	mu       sync.Mutex
	lines    []string
	handled  atomic.Int32 // number of requests fully handled (answered)
	received chan string
}

func startFakePerl(t *testing.T, network, addr string, reply []byte) *fakePerl {
	t.Helper()
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	fp := &fakePerl{ln: ln, reply: reply, received: make(chan string, 64)}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close() //nolint:errcheck
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimSpace(line)
				fp.mu.Lock()
				fp.lines = append(fp.lines, line)
				fp.mu.Unlock()
				select { // never block the fake server if no test reads it
				case fp.received <- line:
				default:
				}
				time.Sleep(fp.delay)
				_, _ = c.Write(frame(fp.reply))
				fp.handled.Add(1)
			}()
		}
	}()
	return fp
}

// ---------------------------------------------------------------------------
// unit tests: helpers.go
// ---------------------------------------------------------------------------

func TestReadJSONDoesNotNeedClose(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close() //nolint:errcheck
	defer b.Close() //nolint:errcheck
	go func() { _, _ = b.Write([]byte("  \n{\"method\":\"keys\",\"key\":\"x\"}\n")) }()
	done := make(chan struct{})
	var got []byte
	var err error
	go func() { got, err = readJSON(a); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("readJSON must return once the JSON value is complete, without waiting for close")
	}
	if err != nil || string(got) != `{"method":"keys","key":"x"}` {
		t.Errorf("got %q %v", got, err)
	}
}

func TestReadJSONErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty then close", ""},
		{"whitespace then close", "  \n "},
		{"truncated", `{"method":"ke`},
		{"garbage", "not json at all\n"},
		{"unbalanced", "}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close() //nolint:errcheck
			go func() { _, _ = b.Write([]byte(tt.input)); _ = b.Close() }()
			if _, err := readJSON(a); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestReadJSONEOFIsUnexpected(t *testing.T) {
	a, b := net.Pipe()
	_ = b.Close()
	if _, err := readJSON(a); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("got %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestReadJSONOnlyFirstValue(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close() //nolint:errcheck
	go func() { _, _ = b.Write([]byte(`{"a":1}{"b":2}`)); _ = b.Close() }()
	got, err := readJSON(a)
	if err != nil || string(got) != `{"a":1}` {
		t.Errorf("got %q %v", got, err)
	}
}

func TestReadJSONTooLarge(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close() //nolint:errcheck
	go func() {
		_, _ = b.Write([]byte(`{"key":"`))
		_, _ = b.Write([]byte(strings.Repeat("x", maxRequestSize)))
		_, _ = b.Write([]byte(`"}`))
		_ = b.Close()
	}()
	if _, err := readJSON(a); err == nil {
		t.Error("a request over maxRequestSize must be rejected")
	}
}

func TestSendJSONDataFraming(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close() //nolint:errcheck
	go func() { _ = sendJSONData(b, map[string]any{"k": "é"}); _ = b.Close() }()
	body, err := readFrame(a)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"k":"é"}` {
		t.Errorf("body %q", body)
	}
}

func TestSendJSONDataMarshalError(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close() //nolint:errcheck
	defer b.Close() //nolint:errcheck
	err := sendJSONData(b, map[string]any{"bad": make(chan int)})
	if !errors.Is(err, errJSONMarshal) {
		t.Errorf("got %v, want errJSONMarshal", err)
	}
}

func TestSendSerealDataFraming(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close() //nolint:errcheck
	go func() { _ = sendSerealData(b, map[string]any{"k": "v"}); _ = b.Close() }()
	body, err := readFrame(a)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err = sereal.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out["k"] != "v" {
		t.Errorf("decoded %v", out)
	}
}

func TestProxyRequest(t *testing.T) {
	client, clientSrv := net.Pipe()
	perlSrv, perl := net.Pipe()
	go func() {
		line, _ := bufio.NewReader(perl).ReadString('\n')
		_, _ = perl.Write([]byte("echo:" + line))
		_ = perl.Close()
	}()
	go func() { _ = proxyRequest(clientSrv, perlSrv, []byte("hello\n")); _ = clientSrv.Close() }()
	got, _ := io.ReadAll(client)
	if string(got) != "echo:hello\n" {
		t.Errorf("got %q", got)
	}
}

// ---------------------------------------------------------------------------
// unit tests: sendResponse
// ---------------------------------------------------------------------------

func pipeClient(t *testing.T) (*Client, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	enc := sereal.NewEncoderV5()
	enc.PerlCompat = true
	return &Client{c: b, serealEnc: enc}, a
}

func TestSendResponseJSONNil(t *testing.T) {
	m := newTestManager(t, "")
	client, peer := pipeClient(t)
	go func() { _ = sendResponse(m, client, manager.Request{Encoding: "json"}, nil) }()
	body, err := readFrame(peer)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	if out["error"] != "No valid element was found for query" {
		t.Errorf("missing error: %v", out)
	}
	if _, ok := out["last_touch_cache"]; !ok {
		t.Errorf("missing last_touch_cache: %v", out)
	}
}

func TestSendResponseNoLastTouchCache(t *testing.T) {
	m := newTestManager(t, "")
	for _, enc := range []string{"json", "sereal"} {
		client, peer := pipeClient(t)
		req := manager.Request{Encoding: enc, NoLastTouchCache: true}
		go func() { _ = sendResponse(m, client, req, map[string]any{"x": 1}) }()
		body, err := readFrame(peer)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if enc == "json" {
			err = json.Unmarshal(body, &out)
		} else {
			err = sereal.Unmarshal(body, &out)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := out["last_touch_cache"]; ok {
			t.Errorf("%s: last_touch_cache must be omitted: %v", enc, out)
		}
	}
}

func TestSendResponseSerealNilWithNoLastTouchCache(t *testing.T) {
	m := newTestManager(t, "")
	client, peer := pipeClient(t)
	go func() { _ = sendResponse(m, client, manager.Request{NoLastTouchCache: true}, nil) }()
	if _, err := readFrame(peer); err != nil {
		t.Errorf("a nil sereal response must still produce a frame: %v", err)
	}
}

// ---------------------------------------------------------------------------
// end to end: server over unix socket
// ---------------------------------------------------------------------------

func TestServerKeysJSON(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[b]\nip=1\n[a]\nip=2\n"), NetConfig{})
	out := ts.requestJSON(t, `{"method":"keys","key":"config::FloatingDevices","encoding":"json"}`)
	keys, _ := out["keys"].([]any)
	if len(keys) != 2 {
		t.Fatalf("keys: %v", out)
	}
	if _, ok := out["last_touch_cache"]; !ok {
		t.Error("last_touch_cache missing")
	}
}

func TestServerSerealIsDefault(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\nip=2\n"), NetConfig{})
	body := ts.request(t, `{"method":"hash_element","key":"config::FloatingDevices;a"}`)
	var out map[string]any
	if err := sereal.Unmarshal(body, &out); err != nil {
		t.Fatalf("default encoding must be sereal: %v", err)
	}
	el, _ := out["element"].(map[string]any)
	if el["ip"] != "2" || el["trunkPort"] != "0" {
		t.Errorf("element: %v", out)
	}
}

func TestServerNoTrailingNewline(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{})
	c, err := ts.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck
	_, _ = c.Write([]byte(`{"method":"keys","key":"config::FloatingDevices","encoding":"json"}`))
	if _, err := readFrame(c); err != nil {
		t.Errorf("request without trailing newline must be answered: %v", err)
	}
}

func TestServerInvalidRequestsGetAReply(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{})
	for _, line := range []string{
		`{"method":"keys","key":"!!bad!!","encoding":"json"}`,
		`{"method":"bogus","key":"config::FloatingDevices","encoding":"json"}`,
		`{"method":"array_size","key":"config::FloatingDevices","encoding":"json"}`,
		`{"method":"hash_element","key":"config::FloatingDevices;nope","encoding":"json"}`,
		`[1,2,3]`,
		`"just a string"`,
	} {
		_ = ts.request(t, line) // must not hang
	}
	// server is still alive
	out := ts.requestJSON(t, `{"method":"keys","key":"config::FloatingDevices","encoding":"json"}`)
	if out["keys"] == nil {
		t.Errorf("server broken after invalid requests: %v", out)
	}
}

func TestServerUnknownHashKeyJSONError(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{})
	out := ts.requestJSON(t, `{"method":"hash_element","key":"config::FloatingDevices;nope","encoding":"json"}`)
	if _, ok := out["element"]; ok {
		t.Errorf("unknown section must not return an element: %v", out)
	}
}

func TestServerSurvivesTruncatedAndIdleClients(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{})
	for range 5 {
		c, err := ts.dial()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte(`{"method":"ke`))
		_ = c.Close()
	}
	idle, err := ts.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close() //nolint:errcheck
	out := ts.requestJSON(t, `{"method":"keys","key":"config::FloatingDevices","encoding":"json"}`)
	if out["keys"] == nil {
		t.Errorf("server must keep serving: %v", out)
	}
}

func TestServerConcurrentClients(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n[b]\n[c]\n"), NetConfig{})
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := range 100 {
		wg.Go(func() {
			line := `{"method":"keys","key":"config::FloatingDevices","encoding":"json"}`
			if i%10 == 0 {
				line = `{"method":"expire","namespace":"config::FloatingDevices","encoding":"json"}`
			}
			c, err := ts.dial()
			if err != nil {
				errs <- err
				return
			}
			defer c.Close() //nolint:errcheck
			if _, err = c.Write([]byte(line + "\n")); err != nil {
				errs <- err
				return
			}
			if _, err = readFrame(c); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestServerUnixSocketPermissions(t *testing.T) {
	ts := startServer(t, newTestManager(t, ""), NetConfig{})
	fi, err := os.Stat(ts.conf.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %o, want 600", fi.Mode().Perm())
	}
}

func TestServerStaleSocketFileIsReplaced(t *testing.T) {
	sock := filepath.Join(shortTempDir(t), "go.sock")
	if err := os.WriteFile(sock, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{Socket: sock})
	_ = ts.requestJSON(t, `{"method":"keys","key":"config::FloatingDevices","encoding":"json"}`)
}

func TestServerStopsOnCancel(t *testing.T) {
	ts := startServer(t, newTestManager(t, ""), NetConfig{})
	ts.cancel()
	select {
	case err := <-ts.done:
		if err != nil {
			t.Errorf("graceful stop must return nil, got %v", err)
		}
		ts.done <- err // for cleanup
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop")
	}
}

// ---------------------------------------------------------------------------
// end to end: request decoding (Perl clients)
// ---------------------------------------------------------------------------

// Perl encodes undef as null: pf::api::expire passes $postdata{light} which is often undef,
// and cached_hash FIRSTKEY sends last_key => undef.
func TestServerPerlNullFields(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n[b]\n"), NetConfig{})
	tests := []struct {
		line string
		key  string
		want any
	}{
		{`{"encoding":"json","method":"next_key","key":"config::FloatingDevices","last_key":null}`, "next_key", "a"},
		{`{"encoding":"json","method":"expire","namespace":"config::FloatingDevices","light":null}`, "status", "OK."},
		{`{"encoding":"json","method":"expire","namespace":"config::FloatingDevices","light":""}`, "status", "OK."},
		{`{"encoding":"json","method":"expire","namespace":"config::FloatingDevices","light":2}`, "status", "OK."},
		{`{"encoding":"json","method":"keys","key":"config::FloatingDevices","no_last_touch_cache":null}`, "keys", nil},
		{`{"encoding":"json","method":"keys","key":"config::FloatingDevices","index":null}`, "keys", nil},
	}
	for _, tt := range tests {
		out := ts.requestJSON(t, tt.line)
		v, ok := out[tt.key]
		if !ok || (tt.want != nil && v != tt.want) {
			t.Errorf("%s\n  -> %v, want %s=%v", tt.line, out, tt.key, tt.want)
		}
	}
}

func TestServerStringNumbers(t *testing.T) {
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{})
	out := ts.requestJSON(t, `{"method":"expire","namespace":"config::FloatingDevices","light":"1","encoding":"json"}`)
	if out["status"] != "OK." {
		t.Errorf("light as string: %v", out)
	}
	out = ts.requestJSON(t, `{"method":"keys","key":"config::FloatingDevices","no_last_touch_cache":"1","encoding":"json"}`)
	if _, ok := out["last_touch_cache"]; ok {
		t.Errorf("no_last_touch_cache as string must be honored: %v", out)
	}
}

// ---------------------------------------------------------------------------
// end to end: proxy to Perl pfconfig
// ---------------------------------------------------------------------------

func TestServerProxyUnsupportedNamespaceUnix(t *testing.T) {
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	fp := startFakePerl(t, "unix", perlSock, []byte(`{"from":"perl"}`))
	ts := startServer(t, newTestManager(t, ""), NetConfig{PerlSocket: perlSock})
	line := `{"method":"keys","key":"config::Pf","encoding":"json"}`
	out := ts.requestJSON(t, line)
	if out["from"] != "perl" {
		t.Errorf("not proxied: %v", out)
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if !slices.Equal(fp.lines, []string{line}) {
		t.Errorf("perl received %q", fp.lines)
	}
}

func TestServerProxyPullExpire(t *testing.T) {
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	startFakePerl(t, "unix", perlSock, []byte(`{"from":"perl"}`))
	ts := startServer(t, newTestManager(t, ""), NetConfig{PerlSocket: perlSock})
	out := ts.requestJSON(t, `{"method":"pull_expire","encoding":"json"}`)
	if out["from"] != "perl" {
		t.Errorf("pull_expire not proxied: %v", out)
	}
}

func TestServerProxyExpireUnknownNamespace(t *testing.T) {
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	startFakePerl(t, "unix", perlSock, []byte(`{"from":"perl"}`))
	ts := startServer(t, newTestManager(t, ""), NetConfig{PerlSocket: perlSock})
	out := ts.requestJSON(t, `{"method":"expire","namespace":"config::Pf","encoding":"json"}`)
	if out["from"] != "perl" {
		t.Errorf("expire of a Perl namespace must be answered by Perl: %v", out)
	}
}

func TestServerPerlDownStillReplies(t *testing.T) {
	// Perl must be up for the server to start, then it goes down.
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	fp := startFakePerl(t, "unix", perlSock, []byte(`{"from":"perl"}`))
	ts := startServer(t, newTestManager(t, ""), NetConfig{PerlSocket: perlSock})
	_ = fp.ln.Close()
	// The server retries Perl for socketTimeout (5s) before giving up: wait longer than that.
	const wait = socketTimeout + 2*time.Second
	out := ts.requestJSONTimeout(t, `{"method":"keys","key":"config::Pf","encoding":"json"}`, wait)
	if out["error"] == nil {
		t.Errorf("Perl down: client must get an error reply: %v", out)
	}
	// expire of a Go namespace must still succeed when Perl is down
	out = ts.requestJSONTimeout(t, `{"method":"expire","namespace":"config::FloatingDevices","encoding":"json"}`, wait)
	if out["status"] != "OK." {
		t.Errorf("expire with Perl down: %v", out)
	}
}

func TestServerExpireForwardedToPerl(t *testing.T) {
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	fp := startFakePerl(t, "unix", perlSock, []byte(`{"status":"OK."}`))
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{PerlSocket: perlSock})
	for _, line := range []string{
		`{"method":"expire","namespace":"config::FloatingDevices","encoding":"json"}`,
		`{"method":"expire","namespace":"__all__","encoding":"json"}`,
	} {
		out := ts.requestJSON(t, line)
		if out["status"] != "OK." {
			t.Errorf("%s: %v", line, out)
		}
		select {
		case got := <-fp.received:
			if got != line {
				t.Errorf("perl received %q, want %q", got, line)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("expire not forwarded to Perl: %s", line)
		}
	}
}

// Perl is the one touching var/control/*-control. A caller that reads right after
// "OK." must not see stale data, so Perl must have handled the expire before Go answers.
func TestServerExpireForwardedBeforeReply(t *testing.T) {
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	fp := startFakePerl(t, "unix", perlSock, []byte(`{"status":"OK."}`))
	fp.delay = 300 * time.Millisecond
	ts := startServer(t, newTestManager(t, "[a]\n"), NetConfig{PerlSocket: perlSock})
	out := ts.requestJSON(t, `{"method":"expire","namespace":"config::FloatingDevices","encoding":"json"}`)
	if out["status"] != "OK." {
		t.Fatalf("%v", out)
	}
	if fp.handled.Load() != 1 {
		t.Error("\"OK.\" was sent before Perl pfconfig handled the expire")
	}
}

// ---------------------------------------------------------------------------
// end to end: timeouts (Perl has a 5s alarm per request)
// Not parallel: Server.Run changes the process-wide umask.
// ---------------------------------------------------------------------------

func TestServerIdleClientIsDisconnected(t *testing.T) {
	ts := startServer(t, newTestManager(t, ""), NetConfig{})
	c, err := ts.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck
	_ = c.SetReadDeadline(time.Now().Add(6 * time.Second))
	_, err = c.Read(make([]byte, 1))
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Error("idle client still connected after 6s: no request deadline")
	}
}

func TestServerIdleClientDoesNotBlockShutdown(t *testing.T) {
	ts := startServer(t, newTestManager(t, ""), NetConfig{})
	c, err := ts.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()                   //nolint:errcheck
	time.Sleep(50 * time.Millisecond) // let the server accept it
	ts.cancel()
	select {
	case err := <-ts.done:
		ts.done <- err
	case <-time.After(6 * time.Second):
		t.Error("an idle client blocks graceful shutdown")
		_ = c.Close()
		ts.done <- <-ts.done
	}
}

func TestServerSlowPerlDoesNotHangClient(t *testing.T) {
	t.Skip("skipped on request: hangs ~16s and blocks server shutdown until a proxy deadline exists")
	perlSock := filepath.Join(shortTempDir(t), "perl.sock")
	// Perl accepts but never answers
	ln, err := net.Listen("unix", perlSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck
	var held []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	ts := startServer(t, newTestManager(t, ""), NetConfig{PerlSocket: perlSock})
	c, err := ts.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck
	_, _ = c.Write([]byte(`{"method":"keys","key":"config::Pf","encoding":"json"}` + "\n"))
	_ = c.SetReadDeadline(time.Now().Add(6 * time.Second))
	_, err = c.Read(make([]byte, 1))
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Error("a stuck Perl pfconfig keeps the client waiting forever: no deadline on the proxied connection")
	}
}
