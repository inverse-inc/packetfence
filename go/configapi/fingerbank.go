package configapi

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/inverse-inc/go-utils/log"
	_ "github.com/mattn/go-sqlite3"
)

// FingerbankModel is a fingerbank::Model: a table of the Fingerbank
// databases
type FingerbankModel struct {
	// Table is the table of the model (its class name lower cased)
	Table string
	// ValueField is the column naming a row (value_field)
	ValueField string
	// Plural is the name of the model in the API: /api/v1/fingerbank/all/<Plural>
	Plural string
}

// The models of the FingerbankSelect fields
var (
	FingerbankDevice           = &FingerbankModel{Table: "device", ValueField: "name", Plural: "devices"}
	FingerbankDHCPFingerprint  = &FingerbankModel{Table: "dhcp_fingerprint", ValueField: "value", Plural: "dhcp_fingerprints"}
	FingerbankDHCP6Fingerprint = &FingerbankModel{Table: "dhcp6_fingerprint", ValueField: "value", Plural: "dhcp6_fingerprints"}
	FingerbankDHCP6Enterprise  = &FingerbankModel{Table: "dhcp6_enterprise", ValueField: "value", Plural: "dhcp6_enterprises"}
	FingerbankDHCPVendor       = &FingerbankModel{Table: "dhcp_vendor", ValueField: "value", Plural: "dhcp_vendors"}
	FingerbankMACVendor        = &FingerbankModel{Table: "mac_vendor", ValueField: "mac", Plural: "mac_vendors"}
	FingerbankUserAgent        = &FingerbankModel{Table: "user_agent", ValueField: "value", Plural: "user_agents"}
)

// FingerbankDBs are the Fingerbank databases (fingerbank::FilePath), read
// only: the local one has the ids prefixed with L
type FingerbankDBs struct {
	Local, Upstream string

	lock sync.Mutex
	dbs  map[string]*fingerbankDB
}

type fingerbankDB struct {
	db   *sql.DB
	info os.FileInfo
}

// Fingerbank are the databases the FingerbankSelect fields read
var Fingerbank = &FingerbankDBs{
	Local:    "/usr/local/fingerbank/db/fingerbank_Local.db",
	Upstream: "/usr/local/fingerbank/db/fingerbank_Upstream.db",
}

// open gives the database of the file, opened again when the file was
// replaced (an update of the upstream database)
func (f *FingerbankDBs) open(file string) (*sql.DB, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, err
	}

	f.lock.Lock()
	defer f.lock.Unlock()
	if d, ok := f.dbs[file]; ok {
		if os.SameFile(d.info, info) && d.info.ModTime().Equal(info.ModTime()) {
			return d.db, nil
		}

		d.db.Close()
		delete(f.dbs, file)
	}

	db, err := sql.Open("sqlite3", "file:"+file+"?mode=ro")
	if err != nil {
		return nil, err
	}

	if f.dbs == nil {
		f.dbs = map[string]*fingerbankDB{}
	}

	f.dbs[file] = &fingerbankDB{db: db, info: info}
	return db, nil
}

// has is whether the table of the database has the id
func (f *FingerbankDBs) has(file string, m *FingerbankModel, id string) (bool, error) {
	db, err := f.open(file)
	if err != nil {
		return false, err
	}

	var one int
	err = db.QueryRow(fmt.Sprintf(`SELECT 1 FROM "%s" WHERE id = ?`, m.Table), id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}

	return err == nil, err
}

// Read is whether fingerbank::Base::CRUD::read finds the id: in the local
// database for an id prefixed with L (upper cased), the upstream one
// otherwise. An error of the database is not found.
func (f *FingerbankDBs) Read(m *FingerbankModel, id string) bool {
	file := f.Upstream
	if strings.HasPrefix(strings.ToLower(id), "l") {
		file, id = f.Local, strings.ToUpper(id)
	}

	found, err := f.has(file, m, id)
	if err != nil {
		log.LoggerWContext(context.Background()).Error(fmt.Sprintf("Cannot read from the %s table of %s: %s", m.Table, file, err))
	}

	return found
}

// Exists is whether a row of the table has this id, as is, in one of the
// databases: an option of a FingerbankSelect (all)
func (f *FingerbankDBs) Exists(m *FingerbankModel, id string) bool {
	for _, file := range []string{f.Local, f.Upstream} {
		found, err := f.has(file, m, id)
		if err != nil {
			log.LoggerWContext(context.Background()).Error(fmt.Sprintf("Cannot read from the %s table of %s: %s", m.Table, file, err))
		}

		if found {
			return true
		}
	}

	return false
}

// FingerbankSelectField is pfappserver::Form::Field::FingerbankSelect: the
// id of a row of a Fingerbank model. Its options are the rows of the model;
// with noOptions, a value is read (read) instead. OPTIONS looks them up in
// the Fingerbank API. A multiple one drops the duplicates.
func FingerbankSelectField(name string, model *FingerbankModel, multiple, noOptions bool) Field {
	f := Field{
		Name:     name,
		Type:     "string",
		Multiple: multiple,
		AllowedLookup: map[string]any{
			"search_path": "/api/v1/fingerbank/all/" + model.Plural + "/search",
			"field_name":  model.ValueField,
			"value_name":  "id",
		},
		Lookup: func(v string) string {
			if noOptions {
				// the options are the value when it is read: both errors
				if !Fingerbank.Read(model, v) {
					return "'" + selectEntities.Replace(v) + "' is not a valid value '" + v + "' is not found"
				}

				return ""
			}

			if !Fingerbank.Exists(model, v) {
				return "'" + selectEntities.Replace(v) + "' is not a valid value"
			}

			return ""
		},
	}

	if multiple {
		f.Deflate = func(value any) any {
			values, _ := value.([]string)
			seen := map[string]bool{}
			unique := []string{}
			for _, v := range values {
				if !seen[v] {
					seen[v] = true
					unique = append(unique, v)
				}
			}

			return unique
		}
	}

	return f
}
