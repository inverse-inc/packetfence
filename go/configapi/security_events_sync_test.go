package configapi

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/inverse-inc/packetfence/go/configstore"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newClassDB is an in-memory database with the class and action tables of
// db/pf-schema-X.Y.sql
func newClassDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared&_foreign_keys=1"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}

	for _, stmt := range []string{
		"DROP TABLE IF EXISTS action",
		"DROP TABLE IF EXISTS class",
		`CREATE TABLE class (
  security_event_id int NOT NULL,
  description varchar(255) NOT NULL default "none",
  auto_enable char(1) NOT NULL default "Y",
  max_enables int NOT NULL default 0,
  grace_period int NOT NULL,
  window varchar(255) NOT NULL default 0,
  vclose int,
  priority int NOT NULL,
  template varchar(255),
  max_enable_url varchar(255),
  redirect_url varchar(255),
  button_text varchar(255),
  enabled char(1) NOT NULL default "N",
  vlan varchar(255),
  target_category varchar(255),
  delay_by int NOT NULL default 0,
  external_command varchar(255) DEFAULT NULL,
  PRIMARY KEY (security_event_id))`,
		`CREATE TABLE action (
  security_event_id int NOT NULL,
  action varchar(255) NOT NULL,
  PRIMARY KEY (security_event_id,action),
  FOREIGN KEY (security_event_id) REFERENCES class (security_event_id) ON DELETE CASCADE ON UPDATE CASCADE)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})

	return db
}

// openSecurityEvents opens a store of security events with these files
func openSecurityEvents(t *testing.T, content, defaults string) *configstore.Session {
	t.Helper()
	dir := t.TempDir()
	file, imported := filepath.Join(dir, "security_events.conf"), filepath.Join(dir, "security_events.conf.defaults")
	for f, c := range map[string]string{file: content, imported: defaults} {
		if err := os.WriteFile(f, []byte(c), 0644); err != nil {
			t.Fatal(err)
		}
	}

	store := &configstore.Store{File: file, ImportFile: imported, DefaultSection: "defaults", LockDir: dir}
	ss, err := store.Open(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(ss.Close)
	return ss
}

type classRow struct {
	SecurityEventID int
	Description     string
	AutoEnable      string
	MaxEnables      int
	GracePeriod     int
	Window          string
	Vclose          *int
	Priority        int
	Template        *string
	MaxEnableURL    *string `gorm:"column:max_enable_url"`
	RedirectURL     *string `gorm:"column:redirect_url"`
	ButtonText      *string
	Enabled         string
	Vlan            *string
	TargetCategory  *string
	DelayBy         int
	ExternalCommand *string
}

func classRows(t *testing.T, db *gorm.DB) map[int]classRow {
	t.Helper()
	var rows []classRow
	if err := db.Table("class").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}

	out := map[int]classRow{}
	for _, r := range rows {
		out[r.SecurityEventID] = r
	}

	return out
}

func actionRows(t *testing.T, db *gorm.DB) map[int][]string {
	t.Helper()
	var rows []struct {
		SecurityEventID int
		Action          string
	}
	if err := db.Table("action").Order("security_event_id, action").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}

	out := map[int][]string{}
	for _, r := range rows {
		out[r.SecurityEventID] = append(out[r.SecurityEventID], r.Action)
	}

	return out
}

const syncDefaults = `[defaults]
priority=4
max_enable=3
actions=email_admin
auto_enable=Y
enabled=N
grace=120m
window=0s
delay_by=0s
button_text=Enable Network
vlan=isolation
template=generic

[1100001]
desc=Nessus Scan
max_enable=4
actions=reevaluate_access, email_admin
enabled=Y
`

func TestSyncSecurityEvents(t *testing.T) {
	db := newClassDB(t)
	// a class no longer configured, with its actions
	for _, stmt := range []string{
		"INSERT INTO class (security_event_id, grace_period, priority, description) VALUES (1600000, 1, 1, 'stale')",
		"INSERT INTO action (security_event_id, action) VALUES (1600000, 'log')",
		// the actions of a class are replaced
		"INSERT INTO class (security_event_id, grace_period, priority, description) VALUES (1100001, 1, 1, 'old')",
		"INSERT INTO action (security_event_id, action) VALUES (1100001, 'log')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	ss := openSecurityEvents(t, `[1500001]
desc=Custom
grace=2D
window=dynamic
delay_by=junk
vclose=1100001
priority=1
external_command=
actions=close,log,log
whitelisted_roles=guest,default

[1500002]
desc=
window=3W
max_enable_url=http://example.com
actions=
`, syncDefaults)

	syncSecurityEvents(context.Background(), db, ss)

	str := func(s string) *string { return &s }
	one := 1100001
	want := map[int]classRow{
		0: {Description: "", AutoEnable: "Y", MaxEnables: 3, GracePeriod: 7200, Window: "0", Priority: 4,
			Template: str("generic"), ButtonText: str("Enable Network"), Enabled: "N", Vlan: str("isolation")},
		1100001: {SecurityEventID: 1100001, Description: "Nessus Scan", AutoEnable: "Y", MaxEnables: 4, GracePeriod: 7200, Window: "0", Priority: 4,
			Template: str("generic"), ButtonText: str("Enable Network"), Enabled: "Y", Vlan: str("isolation")},
		// the trailing whitespaces are removed, an unknown time is 0, an
		// empty value is an empty string
		1500001: {SecurityEventID: 1500001, Description: "Custom", AutoEnable: "Y", MaxEnables: 3, GracePeriod: 172800, Window: "dynamic", Vclose: &one, Priority: 1,
			Template: str("generic"), ButtonText: str("Enable Network"), Enabled: "N", Vlan: str("isolation"), ExternalCommand: str("")},
		1500002: {SecurityEventID: 1500002, Description: "", AutoEnable: "Y", MaxEnables: 3, GracePeriod: 7200, Window: "1814400", Priority: 4,
			Template: str("generic"), MaxEnableURL: str("http://example.com"), ButtonText: str("Enable Network"), Enabled: "N", Vlan: str("isolation")},
	}

	if got := classRows(t, db); !reflect.DeepEqual(got, want) {
		t.Errorf("class:\n got %+v\nwant %+v", got, want)
	}

	wantActions := map[int][]string{
		0:       {"email_admin"},
		1100001: {"email_admin", "reevaluate_access"},
		1500001: {"close", "log"},
	}
	if got := actionRows(t, db); !reflect.DeepEqual(got, wantActions) {
		t.Errorf("action:\n got %v\nwant %v", got, wantActions)
	}
}

// A class is updated: the values set to undef in a column that is not
// nullable are left as they are, the nullable ones are set to NULL
func TestSyncSecurityEventsUpdate(t *testing.T) {
	db := newClassDB(t)
	if err := db.Exec("INSERT INTO class (security_event_id, grace_period, priority, description, template, enabled) VALUES (1500001, 1, 9, 'old', 'tpl', 'Y')").Error; err != nil {
		t.Fatal(err)
	}

	ss := openSecurityEvents(t, "[1500001]\ndesc=new\ngrace=5\npriority=2\n", "")
	syncSecurityEvents(context.Background(), db, ss)
	got := classRows(t, db)[1500001]
	want := classRow{SecurityEventID: 1500001, Description: "new", AutoEnable: "Y", GracePeriod: 5, Window: "0", Priority: 2, Enabled: "Y"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// An empty configuration does not remove every class
func TestSyncSecurityEventsEmpty(t *testing.T) {
	db := newClassDB(t)
	if err := db.Exec("INSERT INTO class (security_event_id, grace_period, priority) VALUES (1500001, 1, 1)").Error; err != nil {
		t.Fatal(err)
	}

	syncSecurityEvents(context.Background(), db, openSecurityEvents(t, "", ""))
	if got := classRows(t, db); len(got) != 1 {
		t.Errorf("got %v", got)
	}
}

func TestNextSecurityEventID(t *testing.T) {
	db := newClassDB(t)
	if got := nextSecurityEventID(context.Background(), db); got != nil {
		t.Errorf("empty table: got %v", got)
	}

	if err := db.Exec("INSERT INTO class (security_event_id, grace_period, priority) VALUES (1500001, 1, 1), (12, 1, 1)").Error; err != nil {
		t.Fatal(err)
	}

	if got := nextSecurityEventID(context.Background(), db); got != int64(1500002) {
		t.Errorf("got %#v", got)
	}
}
