// Package configstore reads and writes the PacketFence INI configuration
// files, a port of pf::ConfigStore on top of go-config-inifiles.
//
// A Store describes one file. Open returns a Session holding the parsed file;
// a write session also holds the same flock as the Perl writers until Close.
package configstore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"time"

	inifiles "github.com/inverse-inc/go-config-inifiles"
	"github.com/inverse-inc/packetfence/go/file_paths"
)

var (
	ErrNotFound      = errors.New("item not found")
	ErrAlreadyExists = errors.New("item already exists")
	ErrCannotDelete  = errors.New("Cannot delete a standard item")
	// ErrNotRemovable is the error of a Removable returning false: the
	// remove of the Perl store returns undef, without a message
	ErrNotRemovable = errors.New("")
)

// DefaultLockTimeout is $pf::ConfigStore::LOCK_TIMEOUT
const DefaultLockTimeout = 30 * time.Second

// newFileMode is the mode of a config file created by a commit
const newFileMode = 0664

// Item is a section of a config file: values are string or []string
// (multi-line values). On writes, a nil value deletes the parameter.
type Item = map[string]any

// Syncer propagates a committed file: pfconfig expire, cluster sync
type Syncer interface {
	Sync(ctx context.Context, s *Store) error
}

// Store describes a config file, the attributes of a pf::ConfigStore class
type Store struct {
	// File is the config file (configFile)
	File string
	// ImportFile is the file of the standard items (importConfigFile), optional
	ImportFile string
	// DefaultSection is the section the others inherit from, optional
	DefaultSection string
	// PfconfigNamespace is expired after a commit
	PfconfigNamespace string

	// LockDir holds the lock files, file_paths.RUN_DIR when empty
	LockDir string
	// LockTimeout is DefaultLockTimeout when zero
	LockTimeout time.Duration
	// ConfigVersionFile is bumped on commit, file_paths.CONFIG_VERSION_FILE when empty
	ConfigVersionFile string
	// Syncer is DefaultSyncer when nil
	Syncer Syncer

	// CleanupAfterRead is called on every item read (cleanupAfterRead)
	CleanupAfterRead func(id string, item Item)
	// CleanupBeforeCommit is called on the values of a create or update (cleanupBeforeCommit)
	CleanupBeforeCommit func(id string, item Item)
	// CanDelete is an override of canDelete, checked by Remove before the
	// default section and the standard items: the message when id cannot be
	// removed, "" when it can
	CanDelete func(ss *Session, id string) string
	// Removable is an override of remove returning undef without a message
	// for some ids: Remove fails with ErrNotRemovable when it returns false.
	// It is checked first.
	Removable func(id string) bool
	// ClearSection clears the section before an update (the ClearSection of
	// a cleanupBeforeCommit): the parameters not in the values are removed
	ClearSection bool
	// SectionFilter is an override of _Sections: the sections that are
	// items (ex: not the sub-sections of an item), all when nil. It can read
	// the section with the session (ReadRaw).
	SectionFilter func(ss *Session, section string) bool
	// FilterIDs makes Exists use SectionFilter too: the items are only the
	// filtered sections (the hasId of pf::ConfigStore::Filtered)
	FilterIDs bool
	// CleanupBeforeCreate replaces CleanupBeforeCommit on a Create: the
	// branch of a cleanupBeforeCommit for a section that does not exist yet
	CleanupBeforeCreate func(id string, item Item)
	// AfterRead completes an item read with the session, after
	// CleanupAfterRead (ex: the sub-sections of an item)
	AfterRead func(ss *Session, id string, item Item)
	// UpdateSection is an override of _update_section, called by Create and
	// Update after CleanupBeforeCommit: it writes the values with
	// Session.WriteSection
	UpdateSection func(ss *Session, section string, values Item) error
	// AfterCommit is called by Commit once the file is written, with the
	// session reading it (ex: the copy of the items in the database of
	// pf::ConfigStore::SecurityEvents::commit)
	AfterCommit func(ctx context.Context, ss *Session)
}

func (s *Store) lockDir() string {
	if s.LockDir != "" {
		return s.LockDir
	}

	return file_paths.RUN_DIR
}

func (s *Store) lockTimeout() time.Duration {
	if s.LockTimeout > 0 {
		return s.LockTimeout
	}

	return DefaultLockTimeout
}

func (s *Store) configVersionFile() string {
	if s.ConfigVersionFile != "" {
		return s.ConfigVersionFile
	}

	return file_paths.CONFIG_VERSION_FILE
}

func (s *Store) syncer() Syncer {
	if s.Syncer != nil {
		return s.Syncer
	}

	return DefaultSyncer{}
}

// Session is an opened config file
type Session struct {
	store    *Store
	cfg      *inifiles.Config
	imported *inifiles.Config
	lock     *fileLock
}

// Open reads the config file. With write, the file is locked first, as
// pf::ConfigStore::lock_config does for the API write requests; the lock is
// released by Close.
func (s *Store) Open(ctx context.Context, write bool) (*Session, error) {
	ss := &Session{store: s}
	if write {
		lock, err := lockFile(ctx, lockFileName(s.lockDir(), s.File), s.lockTimeout())
		if err != nil {
			return nil, err
		}

		ss.lock = lock
	}

	if err := ss.load(); err != nil {
		ss.Close()
		return nil, err
	}

	return ss, nil
}

func (ss *Session) load() error {
	s := ss.store
	opts := []inifiles.Option{inifiles.WithAllowEmpty(true)}
	if s.ImportFile != "" {
		imported, err := readIni(s.ImportFile, inifiles.WithAllowEmpty(true))
		if err != nil {
			return err
		}

		ss.imported = imported
		opts = append(opts, inifiles.WithImport(imported))
	}

	cfg, err := readIni(s.File, opts...)
	if err != nil {
		return err
	}

	ss.cfg = cfg
	return nil
}

// readIni reads an INI file, a missing file is an empty config
func readIni(file string, opts ...inifiles.Option) (*inifiles.Config, error) {
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
		cfg := inifiles.New(opts...)
		cfg.SetFileName(file)
		cfg.SetWriteMode(newFileMode)
		return cfg, nil
	}

	cfg, err := inifiles.NewFromFile(file, opts...)
	if err != nil {
		return nil, fmt.Errorf("unable to read %s: %w", file, err)
	}

	return cfg, nil
}

// Close releases the lock of a write session
func (ss *Session) Close() {
	ss.lock.unlock()
	ss.lock = nil
}

// IDs are the sections, in the file order (readAllIds)
func (ss *Session) IDs() []string {
	if ss.store.SectionFilter == nil {
		return ss.cfg.Sections()
	}

	var ids []string
	for _, section := range ss.cfg.Sections() {
		if ss.store.SectionFilter(ss, section) {
			ids = append(ids, section)
		}
	}

	return ids
}

// Sections are all the sections of the file, the sub-sections included
func (ss *Session) Sections() []string {
	return ss.cfg.Sections()
}

// DeleteSection deletes a section of the file (a sub-section)
func (ss *Session) DeleteSection(section string) error {
	return ss.cfg.DeleteSection(section)
}

// Params are the params of a section of the file
func (ss *Session) Params(section string) []string {
	return ss.cfg.Parameters(section)
}

// DeleteParam deletes a param of a section of the file (delval)
func (ss *Session) DeleteParam(section, param string) error {
	return ss.cfg.DelVal(section, param)
}

// WriteSection is pf::ConfigStore::_update_section: it writes the values in
// a section, added when it does not exist
func (ss *Session) WriteSection(section string, values Item) error {
	if !ss.cfg.SectionExists(section) {
		if err := ss.cfg.AddSection(section); err != nil {
			return err
		}
	}

	return ss.updateSection(section, values)
}

// writeItem writes the values of an item: UpdateSection or WriteSection
func (ss *Session) writeItem(section string, values Item) error {
	if ss.store.UpdateSection != nil {
		return ss.store.UpdateSection(ss, section, values)
	}

	return ss.updateSection(section, values)
}

// Exists tells if a section exists (hasId)
func (ss *Session) Exists(id string) bool {
	if ss.store.FilterIDs && ss.store.SectionFilter != nil && !ss.store.SectionFilter(ss, id) {
		return false
	}

	return ss.cfg.SectionExists(id)
}

// SectionExists tells if the section is in the file, filtered or not
func (ss *Session) SectionExists(section string) bool {
	return ss.cfg.SectionExists(section)
}

// InImport tells if a section is a standard item of the import file
// (is_section_in_import)
func (ss *Session) InImport(id string) bool {
	return ss.imported != nil && ss.imported.SectionExists(id)
}

// IsDefault tells if id is the default section
func (ss *Session) IsDefault(id string) bool {
	return ss.store.DefaultSection != "" && ss.store.DefaultSection == id
}

// parentSection is the section id inherits from, "" when none (parentSections)
func (ss *Session) parentSection(id string) string {
	if d := ss.store.DefaultSection; d != "" && d != id {
		return d
	}

	return ""
}

// populate copies the defined values of params from section into item
func populate(cfg *inifiles.Config, section string, item Item, params []string) {
	for _, p := range params {
		vals, ok := cfg.Vals(section, p)
		if !ok {
			continue
		}

		if len(vals) == 1 {
			item[p] = vals[0]
		} else {
			item[p] = append([]string(nil), vals...)
		}
	}
}

// ReadRaw reads a section with the values inherited from the default section,
// without the cleanup. The id is added under idKey unless idKey is empty.
// Returns nil when the section does not exist.
func (ss *Session) ReadRaw(id, idKey string) Item {
	if !ss.cfg.SectionExists(id) {
		return nil
	}

	item := Item{}
	populate(ss.cfg, id, item, ss.cfg.Parameters(id))
	if parent := ss.parentSection(id); parent != "" {
		var missing []string
		for _, p := range ss.cfg.Parameters(parent) {
			if _, ok := item[p]; !ok {
				missing = append(missing, p)
			}
		}

		populate(ss.cfg, parent, item, missing)
	}

	if idKey != "" {
		item[idKey] = id
	}

	return item
}

// Read reads a section, see ReadRaw, then applies CleanupAfterRead
func (ss *Session) Read(id, idKey string) Item {
	item := ss.ReadRaw(id, idKey)
	if item != nil && ss.store.CleanupAfterRead != nil {
		ss.store.CleanupAfterRead(id, item)
	}

	if item != nil && ss.store.AfterRead != nil {
		ss.store.AfterRead(ss, id, item)
	}

	return item
}

// ReadAll reads all the sections, see Read
func (ss *Session) ReadAll(idKey string) []Item {
	ids := ss.IDs()
	items := make([]Item, 0, len(ids))
	for _, id := range ids {
		items = append(items, ss.Read(id, idKey))
	}

	return items
}

// ReadInherited is readInherited: the values a section inherits, from the
// default section then from its section in the import file, without its own.
// nil when the section does not exist or inherits from nothing.
func (ss *Session) ReadInherited(id string) Item {
	if !ss.cfg.SectionExists(id) {
		return nil
	}

	parent := ss.parentSection(id)
	if parent == "" && ss.imported == nil {
		return nil
	}

	item := Item{}
	if parent != "" {
		populate(ss.cfg, parent, item, ss.cfg.Parameters(parent))
	}

	if ss.imported != nil && ss.imported.SectionExists(id) {
		var missing []string
		for _, p := range ss.imported.Parameters(id) {
			if _, ok := item[p]; !ok {
				missing = append(missing, p)
			}
		}

		populate(ss.imported, id, item, missing)
	}

	if ss.store.CleanupAfterRead != nil {
		ss.store.CleanupAfterRead(id, item)
	}

	return item
}

// ReadImported reads a section of the import file as is, nil when it is not
// there
func (ss *Session) ReadImported(section string) Item {
	if ss.imported == nil || !ss.imported.SectionExists(section) {
		return nil
	}

	item := Item{}
	populate(ss.imported, section, item, ss.imported.Parameters(section))
	return item
}

// ReadDefaults reads the default section, nil when there is none (readDefaults)
func (ss *Session) ReadDefaults() Item {
	if ss.store.DefaultSection == "" {
		return nil
	}

	return ss.Read(ss.store.DefaultSection, "")
}

// Create adds a section, ErrAlreadyExists when it exists
func (ss *Session) Create(id string, values Item) error {
	if id == "" {
		return fmt.Errorf("invalid id")
	}

	if ss.cfg.SectionExists(id) {
		return ErrAlreadyExists
	}

	if ss.store.CleanupBeforeCreate != nil {
		ss.store.CleanupBeforeCreate(id, values)
	} else if ss.store.CleanupBeforeCommit != nil {
		ss.store.CleanupBeforeCommit(id, values)
	}

	if err := ss.cfg.AddSection(id); err != nil {
		return err
	}

	return ss.writeItem(id, values)
}

// Update changes the values of an existing section, ErrNotFound when it does
// not exist. A nil value deletes the parameter.
func (ss *Session) Update(id string, values Item) error {
	if id == "all" || !ss.cfg.SectionExists(id) {
		return ErrNotFound
	}

	if ss.store.CleanupBeforeCommit != nil {
		ss.store.CleanupBeforeCommit(id, values)
	}

	if ss.store.ClearSection {
		for _, param := range ss.cfg.Parameters(id) {
			if _, ok := values[param]; !ok {
				if err := ss.cfg.DelVal(id, param); err != nil {
					return err
				}
			}
		}
	}

	return ss.writeItem(id, values)
}

// toVals is the value of a parameter as INI values, ok is false for nil
func toVals(v any) ([]string, bool, error) {
	switch v := v.(type) {
	case nil:
		return nil, false, nil
	case string:
		return []string{v}, true, nil
	case []string:
		return v, true, nil
	default:
		return nil, false, fmt.Errorf("unsupported value type %T", v)
	}
}

// updateSection is pf::ConfigStore::_update_section: a value equal to the
// default section value is not written, nor kept unless the import file has
// another value.
func (ss *Session) updateSection(section string, values Item) error {
	cfg := ss.cfg
	parent := ss.parentSection(section)
	// sorted for a stable file, Perl writes the new params in hash order
	params := make([]string, 0, len(values))
	for param := range values {
		params = append(params, param)
	}

	sort.Strings(params)
	for _, param := range params {
		v := values[param]
		vals, defined, err := toVals(v)
		if err != nil {
			return fmt.Errorf("%s: %w", param, err)
		}

		exists := cfg.Exists(section, param)
		if !defined {
			if exists {
				if err := cfg.DelVal(section, param); err != nil {
					return err
				}
			}

			continue
		}

		// Perl compares the scalar values: a list never equals a default
		var defaultVal, importedVal *string
		if len(vals) == 1 {
			if parent != "" {
				if d, ok := cfg.Val(parent, param); ok {
					defaultVal = &d
				}
			}

			if ss.imported != nil {
				if i, ok := ss.imported.Val(section, param); ok {
					importedVal = &i
				}
			}
		}

		sameAsDefault := defaultVal != nil && *defaultVal == vals[0]
		if exists {
			if sameAsDefault && (importedVal == nil || *importedVal == vals[0]) {
				err = cfg.DelVal(section, param)
			} else {
				err = cfg.SetVal(section, param, vals...)
			}
		} else {
			if sameAsDefault {
				continue
			}

			err = cfg.NewVal(section, param, vals...)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// CanDelete tells if a section can be removed: not the default section, not
// a standard item (canDelete)
func (ss *Session) CanDelete(id string) bool {
	return !ss.IsDefault(id) && !ss.InImport(id)
}

// Remove deletes a section: the message of the CanDelete hook of the store,
// ErrNotFound when it does not exist, ErrCannotDelete for the default section
// and the standard items
func (ss *Session) Remove(id string) error {
	if ss.store.Removable != nil && !ss.store.Removable(id) {
		return ErrNotRemovable
	}

	if ss.store.CanDelete != nil {
		if msg := ss.store.CanDelete(ss, id); msg != "" {
			return errors.New(msg)
		}
	}

	if !ss.CanDelete(id) {
		return ErrCannotDelete
	}

	if !ss.cfg.SectionExists(id) {
		return ErrNotFound
	}

	return ss.cfg.DeleteSection(id)
}

// Sort reorders the sections (sortItems), the default section is ignored
func (ss *Session) Sort(ids []string) error {
	sections := make([]string, 0, len(ids))
	for _, id := range ids {
		if ss.IsDefault(id) {
			continue
		}

		// pf::IniFiles::ResortSections fails on an unknown section even for
		// a single one, inifiles.ResortSections returns early for it
		if !ss.cfg.SectionExists(id) {
			return fmt.Errorf("%s: %w", id, ErrNotFound)
		}

		sections = append(sections, id)
	}

	return ss.cfg.ResortSections(sections)
}
