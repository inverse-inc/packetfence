package configapi

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// fingerbankFixture points Fingerbank at databases with the rows of the
// fingerbank cases of testdata/fields (copied from the upstream database)
func fingerbankFixture(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	rows := map[string][][2]string{
		"device": {{"1", "Windows OS"}, {"2", "Mac OS X or macOS"}, {"5", "Linux OS"}, {"33450", "iOS"},
			{"33453", "Android OS"}, {"33471", "Blackberry OS"}, {"33507", "Windows Phone OS"}},
		"dhcp_fingerprint": {{"2", "1,15,3,6,44,46,47,31,33,249,43"}},
		"mac_vendor":       {{"1", "000000"}},
	}

	create := func(file string, fill bool) {
		db, err := sql.Open("sqlite3", file)
		if err != nil {
			t.Fatal(err)
		}

		defer db.Close()
		for table, values := range rows {
			column := "value"
			if m := map[string]string{"device": "name", "mac_vendor": "mac"}[table]; m != "" {
				column = m
			}

			if _, err := db.Exec(`CREATE TABLE "` + table + `" (id varchar(11) NOT NULL PRIMARY KEY, ` + column + ` varchar(255))`); err != nil {
				t.Fatal(err)
			}

			if !fill {
				continue
			}

			for _, r := range values {
				if _, err := db.Exec(`INSERT INTO "`+table+`" VALUES (?, ?)`, r[0], r[1]); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	local, upstream := filepath.Join(dir, "fingerbank_Local.db"), filepath.Join(dir, "fingerbank_Upstream.db")
	create(local, false)
	create(upstream, true)
	previous := Fingerbank
	Fingerbank = &FingerbankDBs{Local: local, Upstream: upstream}
	t.Cleanup(func() { Fingerbank = previous })
}

func TestFingerbankReopensReplacedDB(t *testing.T) {
	fingerbankFixture(t)
	if !Fingerbank.Read(FingerbankDevice, "1") {
		t.Fatal("device 1 not found")
	}

	if Fingerbank.Read(FingerbankDevice, "L1") {
		t.Fatal("local device L1 found")
	}

	// an update replaces the file
	db, err := sql.Open("sqlite3", Fingerbank.Local+".new")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec(`CREATE TABLE "device" (id varchar(11) NOT NULL PRIMARY KEY, name varchar(255)); INSERT INTO "device" VALUES ('L1', 'local')`); err != nil {
		t.Fatal(err)
	}

	db.Close()
	if err := renameFile(Fingerbank.Local+".new", Fingerbank.Local); err != nil {
		t.Fatal(err)
	}

	if !Fingerbank.Read(FingerbankDevice, "l1") {
		t.Fatal("local device l1 not found after the update")
	}
}

func renameFile(from, to string) error { return os.Rename(from, to) }

// TestFingerbankLive reads the Fingerbank databases of a PacketFence
// server: FINGERBANK_LIVE=1 on a server
func TestFingerbankLive(t *testing.T) {
	if os.Getenv("FINGERBANK_LIVE") == "" {
		t.Skip("FINGERBANK_LIVE is not set")
	}

	for _, c := range []struct {
		model *FingerbankModel
		id    string
		read  bool
	}{
		{FingerbankDevice, "1", true},
		{FingerbankDevice, "33453", true},
		{FingerbankDevice, "999999999", false},
		{FingerbankDHCPFingerprint, "2", true},
		{FingerbankMACVendor, "1", true},
		{FingerbankDevice, "L999999", false},
	} {
		if got := Fingerbank.Read(c.model, c.id); got != c.read {
			t.Errorf("%s %s: read %v", c.model.Table, c.id, got)
		}

		if got := Fingerbank.Exists(c.model, c.id); got != c.read {
			t.Errorf("%s %s: exists %v", c.model.Table, c.id, got)
		}
	}
}
