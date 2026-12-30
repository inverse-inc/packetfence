package configstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakeSyncer struct {
	calls int
	err   error
}

func (f *fakeSyncer) Sync(ctx context.Context, s *Store) error {
	f.calls++
	return f.err
}

// newTestStore returns a store on a config file in a temp dir holding content
// (no file when content is empty)
func newTestStore(t *testing.T, content string) (*Store, *fakeSyncer) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "test.conf")
	if content != "" {
		if err := os.WriteFile(file, []byte(content), 0664); err != nil {
			t.Fatal(err)
		}
	}

	syncer := &fakeSyncer{}
	return &Store{
		File:              file,
		PfconfigNamespace: "config::Test",
		LockDir:           dir,
		LockTimeout:       200 * time.Millisecond,
		ConfigVersionFile: filepath.Join(dir, "config_version"),
		Syncer:            syncer,
	}, syncer
}

func readFile(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func openWrite(t *testing.T, s *Store) *Session {
	t.Helper()
	ss, err := s.Open(context.Background(), true)
	if err != nil {
		t.Fatalf("Open: %s", err)
	}

	t.Cleanup(ss.Close)
	return ss
}

const testConf = `[11:22:33:44:55:66]
ip=1.2.3.4
pvid=1

# a comment kept on write
[aa:bb:cc:dd:ee:ff]
# param comment
pvid=2
trunkPort=yes
taggedVlan=2,3
`

func TestReadAndIDs(t *testing.T) {
	s, _ := newTestStore(t, testConf)
	ss, err := s.Open(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()

	if got, want := ss.IDs(), []string{"11:22:33:44:55:66", "aa:bb:cc:dd:ee:ff"}; !reflect.DeepEqual(got, want) {
		t.Errorf("IDs %v, want %v", got, want)
	}

	if !ss.Exists("aa:bb:cc:dd:ee:ff") || ss.Exists("nope") {
		t.Errorf("Exists is wrong")
	}

	got := ss.Read("11:22:33:44:55:66", "id")
	want := Item{"id": "11:22:33:44:55:66", "ip": "1.2.3.4", "pvid": "1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Read %v, want %v", got, want)
	}

	if ss.Read("nope", "id") != nil {
		t.Errorf("Read of a missing section must be nil")
	}

	all := ss.ReadAll("id")
	if len(all) != 2 || all[1]["taggedVlan"] != "2,3" {
		t.Errorf("ReadAll %v", all)
	}
}

func TestMissingFile(t *testing.T) {
	s, syncer := newTestStore(t, "")
	ss := openWrite(t, s)
	if len(ss.IDs()) != 0 {
		t.Fatalf("expected no ids")
	}

	if err := ss.Create("aa:aa:aa:aa:aa:aa", Item{"pvid": "3"}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, s.File); !strings.Contains(got, "[aa:aa:aa:aa:aa:aa]\npvid=3\n") {
		t.Errorf("unexpected file %q", got)
	}

	if syncer.calls != 1 {
		t.Errorf("syncer called %d times", syncer.calls)
	}
}

func TestCreateUpdateRemoveRoundTrip(t *testing.T) {
	s, _ := newTestStore(t, testConf)
	ss := openWrite(t, s)

	if err := ss.Create("aa:bb:cc:dd:ee:ff", Item{"pvid": "5"}); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("duplicate create: got %v, want ErrAlreadyExists", err)
	}

	if err := ss.Create("00:00:00:00:00:01", Item{"pvid": "7", "ip": nil, "trunkPort": "0"}); err != nil {
		t.Fatal(err)
	}

	// a nil value deletes the key, a string sets it in place
	if err := ss.Update("aa:bb:cc:dd:ee:ff", Item{"pvid": "9", "taggedVlan": nil}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Update("nope", Item{"pvid": "9"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update of a missing section: got %v, want ErrNotFound", err)
	}

	if err := ss.Remove("11:22:33:44:55:66"); err != nil {
		t.Fatal(err)
	}

	if err := ss.Remove("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("remove of a missing section: got %v, want ErrNotFound", err)
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := readFile(t, s.File)
	for _, want := range []string{
		"# a comment kept on write\n[aa:bb:cc:dd:ee:ff]\n# param comment\npvid=9\ntrunkPort=yes\n",
		"[00:00:00:00:00:01]\npvid=7\ntrunkPort=0\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file does not contain %q:\n%s", want, got)
		}
	}

	for _, notWant := range []string{"11:22:33:44:55:66", "taggedVlan", "ip="} {
		if strings.Contains(got, notWant) {
			t.Errorf("file still contains %q:\n%s", notWant, got)
		}
	}

	// the order is kept: the new section is last
	if strings.Index(got, "[aa:bb:cc:dd:ee:ff]") > strings.Index(got, "[00:00:00:00:00:01]") {
		t.Errorf("sections out of order:\n%s", got)
	}
}

func TestMultiValues(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nv=<<EOT\nline1\nline2\nEOT\n")
	ss := openWrite(t, s)
	if got := ss.Read("a", ""); !reflect.DeepEqual(got, Item{"v": []string{"line1", "line2"}}) {
		t.Errorf("Read %#v", got)
	}

	if err := ss.Update("a", Item{"w": []string{"x", "y"}}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, s.File); !strings.Contains(got, "w= <<EOT\nx\ny\nEOT\n") {
		t.Errorf("unexpected file %q", got)
	}
}

func TestSort(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nk=1\n[b]\nk=2\n[c]\nk=3\n")
	ss := openWrite(t, s)
	if err := ss.Sort([]string{"c", "a", "b"}); err != nil {
		t.Fatal(err)
	}

	if got := ss.IDs(); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Errorf("IDs %v", got)
	}

	if err := ss.Sort([]string{"c", "nope"}); err == nil {
		t.Errorf("sorting an unknown section must fail")
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := readFile(t, s.File)
	if !(strings.Index(got, "[c]") < strings.Index(got, "[a]") && strings.Index(got, "[a]") < strings.Index(got, "[b]")) {
		t.Errorf("file not resorted:\n%s", got)
	}
}

func TestDefaultSection(t *testing.T) {
	s, _ := newTestStore(t, "[default]\nk=1\nother=x\n[a]\nk=2\n")
	s.DefaultSection = "default"
	ss := openWrite(t, s)

	// the default section values are inherited on read
	if got := ss.Read("a", "id"); !reflect.DeepEqual(got, Item{"id": "a", "k": "2", "other": "x"}) {
		t.Errorf("Read %v", got)
	}

	// a value equal to the default is removed instead of written
	if err := ss.Update("a", Item{"k": "1"}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Create("b", Item{"k": "1", "other": "y"}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Remove("default"); !errors.Is(err, ErrCannotDelete) {
		t.Errorf("removing the default section: got %v, want ErrCannotDelete", err)
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := readFile(t, s.File)
	if strings.Contains(got, "[a]\nk=") {
		t.Errorf("value equal to the default kept:\n%s", got)
	}

	if !strings.Contains(got, "[b]\nother=y\n") {
		t.Errorf("unexpected [b]:\n%s", got)
	}
}

func TestImportFile(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nk=local\n")
	s.ImportFile = filepath.Join(filepath.Dir(s.File), "test.conf.defaults")
	if err := os.WriteFile(s.ImportFile, []byte("[a]\nk=imported\nj=1\n[std]\nk=std\n"), 0664); err != nil {
		t.Fatal(err)
	}

	ss := openWrite(t, s)
	if !ss.InImport("std") || ss.InImport("other") {
		t.Errorf("InImport is wrong")
	}

	if got := ss.Read("a", ""); !reflect.DeepEqual(got, Item{"k": "local", "j": "1"}) {
		t.Errorf("Read %v", got)
	}

	if err := ss.Remove("std"); !errors.Is(err, ErrCannotDelete) {
		t.Errorf("removing an imported section: got %v, want ErrCannotDelete", err)
	}

	// back to the imported value: removed from the local file
	if err := ss.Update("a", Item{"k": "imported"}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Create("new", Item{"k": "n"}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := readFile(t, s.File)
	if strings.Contains(got, "k=imported") || strings.Contains(got, "[std]") || strings.Contains(got, "j=1") {
		t.Errorf("imported values written to the local file:\n%s", got)
	}

	if !strings.Contains(got, "[new]\nk=n\n") {
		t.Errorf("new section missing:\n%s", got)
	}
}

func TestLockContention(t *testing.T) {
	s, _ := newTestStore(t, testConf)
	ss := openWrite(t, s)
	_ = ss

	start := time.Now()
	_, err := s.Open(context.Background(), true)
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("second writer: got %v, want ErrLockTimeout", err)
	}

	if time.Since(start) < s.LockTimeout {
		t.Errorf("gave up before the timeout")
	}

	// readers do not lock
	r, err := s.Open(context.Background(), false)
	if err != nil {
		t.Fatalf("reader: %s", err)
	}
	r.Close()

	ss.Close()
	ss2, err := s.Open(context.Background(), true)
	if err != nil {
		t.Fatalf("after unlock: %s", err)
	}
	ss2.Close()
}

func TestLockFileName(t *testing.T) {
	got := lockFileName("/usr/local/pf/var/run", "/usr/local/pf/conf/floating_network_device.conf")
	want := "/usr/local/pf/var/run/configstore_usr_local_pf_conf_floating_network_device.conf.lock"
	if got != want {
		t.Errorf("lockFileName %q, want %q", got, want)
	}
}

func TestCommitConfigVersionAndSync(t *testing.T) {
	s, syncer := newTestStore(t, testConf)
	ss := openWrite(t, s)
	before := time.Now().Unix()
	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	v, err := strconv.ParseInt(readFile(t, s.ConfigVersionFile), 10, 64)
	if err != nil || v < before {
		t.Errorf("config_version %d (%v), want >= %d", v, err, before)
	}

	if syncer.calls != 1 {
		t.Errorf("syncer called %d times", syncer.calls)
	}

	syncer.err = errors.New("boom")
	if err := ss.Commit(context.Background()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("sync error not returned: %v", err)
	}
}

func TestCommitWriteErrorSkipsSync(t *testing.T) {
	s, syncer := newTestStore(t, testConf)
	ss := openWrite(t, s)
	// a directory in place of the file: the write fails
	s.File = t.TempDir()
	ss.cfg.SetFileName(s.File)
	err := ss.Commit(context.Background())
	if err == nil || !strings.Contains(err.Error(), "pfcmd fixpermissions") {
		t.Errorf("got %v, want the fixpermissions error", err)
	}

	if syncer.calls != 0 {
		t.Errorf("syncer called after a write error")
	}

	if _, err := os.Stat(s.ConfigVersionFile); err == nil {
		t.Errorf("config_version written after a write error")
	}
}

func TestReadInherited(t *testing.T) {
	s, _ := newTestStore(t, "[default]\nk=1\nother=x\n[a]\nk=2\n[b]\nk=3\n")
	ss := openWrite(t, s)
	// no default section and no import file: nothing is inherited
	if got := ss.ReadInherited("a"); got != nil {
		t.Errorf("ReadInherited without parent %v", got)
	}
	ss.Close()

	s.DefaultSection = "default"
	s.ImportFile = filepath.Join(filepath.Dir(s.File), "test.conf.defaults")
	if err := os.WriteFile(s.ImportFile, []byte("[a]\nk=imported\nj=1\nother=imported\n[std]\nk=std\n"), 0664); err != nil {
		t.Fatal(err)
	}

	ss = openWrite(t, s)
	// the values of the default section, then of the import file, without
	// the values of the section
	if got := ss.ReadInherited("a"); !reflect.DeepEqual(got, Item{"k": "1", "other": "x", "j": "1"}) {
		t.Errorf("ReadInherited a %v", got)
	}

	if got := ss.ReadInherited("std"); !reflect.DeepEqual(got, Item{"k": "1", "other": "x"}) {
		t.Errorf("ReadInherited std %v", got)
	}

	// the default section inherits only from the import file: not in it
	if got := ss.ReadInherited("default"); got == nil || len(got) != 0 {
		t.Errorf("ReadInherited default %#v", got)
	}

	if got := ss.ReadInherited("nope"); got != nil {
		t.Errorf("ReadInherited of a missing section %v", got)
	}

	if got := ss.ReadImported("a"); !reflect.DeepEqual(got, Item{"k": "imported", "j": "1", "other": "imported"}) {
		t.Errorf("ReadImported a %v", got)
	}

	if got := ss.ReadImported("b"); got != nil {
		t.Errorf("ReadImported of a section not in the import file %v", got)
	}
}

func TestCanDeleteHook(t *testing.T) {
	s, _ := newTestStore(t, "[used]\nk=1\n[free]\nk=2\n")
	s.CanDelete = func(ss *Session, id string) string {
		if ss.Read(id, "")["k"] == "1" {
			return "Used by " + id
		}

		return ""
	}

	ss := openWrite(t, s)
	if err := ss.Remove("used"); err == nil || err.Error() != "Used by used" {
		t.Errorf("Remove used: got %v, want the message of the hook", err)
	}

	if !ss.Exists("used") {
		t.Errorf("used was removed")
	}

	if err := ss.Remove("free"); err != nil {
		t.Errorf("Remove free: %s", err)
	}
}

func TestClearSection(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nkept=1\nextra=2\n")
	s.ClearSection = true
	ss := openWrite(t, s)
	if err := ss.Update("a", Item{"kept": "3"}); err != nil {
		t.Fatal(err)
	}

	if got := ss.Read("a", ""); !reflect.DeepEqual(got, Item{"kept": "3"}) {
		t.Errorf("got %v, want only kept", got)
	}
}

func TestSubSectionHooks(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nk=1\n\n[a sub x]\nv=1\n\n[b]\nk=2\n")
	s.SectionFilter = func(_ *Session, section string) bool { return !strings.Contains(section, " ") }
	s.AfterRead = func(ss *Session, id string, item Item) {
		var subs []string
		for _, section := range ss.Sections() {
			if name, ok := strings.CutPrefix(section, id+" sub "); ok {
				subs = append(subs, name)
			}
		}

		item["subs"] = subs
	}
	s.UpdateSection = func(ss *Session, section string, values Item) error {
		subs, _ := values["subs"].([]string)
		delete(values, "subs")
		if err := ss.WriteSection(section, values); err != nil {
			return err
		}

		for _, sub := range ss.Sections() {
			if strings.HasPrefix(sub, section+" sub ") {
				if err := ss.DeleteSection(sub); err != nil {
					return err
				}
			}
		}

		for _, name := range subs {
			if err := ss.WriteSection(section+" sub "+name, Item{"v": name}); err != nil {
				return err
			}
		}

		return nil
	}

	ss := openWrite(t, s)
	if got := ss.IDs(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("IDs: got %v", got)
	}

	if got := ss.Read("a", "")["subs"]; !reflect.DeepEqual(got, []string{"x"}) {
		t.Errorf("subs of a: got %v", got)
	}

	if err := ss.Update("a", Item{"k": "3", "subs": []string{"y", "z"}}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Create("c", Item{"k": "4", "subs": []string{"w"}}); err != nil {
		t.Fatal(err)
	}

	want := []string{"a", "b", "a sub y", "a sub z", "c", "c sub w"}
	if got := ss.Sections(); !reflect.DeepEqual(got, want) {
		t.Errorf("Sections: got %v, want %v", got, want)
	}
}

func TestFilterIDs(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nnext_hop=1\n\n[b]\ntype=x\n\n[c]\ntype=other\n")
	s.SectionFilter = func(ss *Session, section string) bool {
		item := ss.ReadRaw(section, "")
		_, hop := item["next_hop"]
		return hop || item["type"] == "other"
	}

	ss := openWrite(t, s)
	if got := ss.IDs(); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Errorf("IDs: got %v", got)
	}

	if !ss.Exists("b") {
		t.Error("b is a section, Exists is false without FilterIDs")
	}

	s.FilterIDs = true
	for id, want := range map[string]bool{"a": true, "b": false, "c": true, "d": false} {
		if got := ss.Exists(id); got != want {
			t.Errorf("Exists(%s) with FilterIDs: got %v, want %v", id, got, want)
		}
	}

	if !ss.SectionExists("b") {
		t.Error("SectionExists(b) is false")
	}
}

func TestCleanupBeforeCreate(t *testing.T) {
	s, _ := newTestStore(t, "[a]\nk=1\n")
	var calls []string
	s.CleanupBeforeCommit = func(id string, item Item) { calls = append(calls, "commit "+id) }
	s.CleanupBeforeCreate = func(id string, item Item) {
		calls = append(calls, "create "+id)
		item["new"] = "yes"
	}

	ss := openWrite(t, s)
	if err := ss.Create("b", Item{"k": "2"}); err != nil {
		t.Fatal(err)
	}

	if err := ss.Update("a", Item{"k": "3"}); err != nil {
		t.Fatal(err)
	}

	if want := []string{"create b", "commit a"}; !reflect.DeepEqual(calls, want) {
		t.Errorf("got %v, want %v", calls, want)
	}

	if got := ss.Read("b", "")["new"]; got != "yes" {
		t.Errorf("new of b: got %v", got)
	}
}

func TestAfterCommit(t *testing.T) {
	s, syncer := newTestStore(t, "[a]\nk=1\n")
	var got []string
	s.AfterCommit = func(ctx context.Context, ss *Session) {
		// the file is written and the namespace expired
		got = append(got, ss.ReadRaw("b", "")["k"].(string), strconv.Itoa(syncer.calls))
	}

	ss := openWrite(t, s)
	if err := ss.Create("b", Item{"k": "2"}); err != nil {
		t.Fatal(err)
	}

	if len(got) != 0 {
		t.Fatalf("called before the commit: %v", got)
	}

	if err := ss.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}

	if want := []string{"2", "1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	// even when the propagation fails
	syncer.err = errors.New("sync failed")
	if err := ss.Commit(context.Background()); err == nil {
		t.Fatal("no error")
	}

	if len(got) != 4 {
		t.Errorf("not called on a failed propagation: %v", got)
	}
}

func TestRemovable(t *testing.T) {
	s, _ := newTestStore(t, "[1]\nk=1\n[2]\nk=2\n")
	s.Removable = func(id string) bool { return id != "1" }
	ss := openWrite(t, s)
	if err := ss.Remove("1"); err != ErrNotRemovable {
		t.Errorf("1: got %v", err)
	}

	if err := ss.Remove("2"); err != nil {
		t.Errorf("2: got %v", err)
	}
}
