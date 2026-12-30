package configstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/cluster"
	"github.com/inverse-inc/packetfence/go/jsonrpc2"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
)

// CommitError is the message returned when the file cannot be written
const CommitError = "Unable to commit changes to file please run '/usr/local/pf/bin/pfcmd fixpermissions' and try again"

// Commit writes the file then propagates it, pf::ConfigStore::commit:
// the file is rewritten, the configuration version is bumped then the
// namespace is expired (Syncer). On a write error, the in-memory changes are
// dropped.
func (ss *Session) Commit(ctx context.Context) error {
	s := ss.store
	if err := ss.write(); err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Unable to write %s: %s", s.File, err))
		ss.load()
		return fmt.Errorf("%s", CommitError)
	}

	// the cluster sync pulls the file as a pf process
	chownFromEnv(ctx, s.File)
	if err := ss.load(); err != nil {
		return err
	}

	if s.AfterCommit != nil {
		// after the propagation, even when it fails, as Perl does
		defer s.AfterCommit(ctx, ss)
	}

	if err := writeConfigVersion(s.configVersionFile(), time.Now().Unix()); err != nil {
		log.LoggerWContext(ctx).Error("Can't increment configuration version: " + err.Error())
		return fmt.Errorf("Can't increment configuration version.")
	}

	if err := s.syncer().Sync(ctx, s); err != nil {
		log.LoggerWContext(ctx).Error(err.Error())
		return err
	}

	return nil
}

// write is pf::ConfigStore::rewriteConfig
func (ss *Session) write() error {
	if ss.imported != nil {
		ss.removeDefaultValues()
	}

	return ss.cfg.WriteFile(ss.store.File)
}

// removeDefaultValues is pf::IniFiles::removeDefaultValues: the values equal
// to the imported ones are not written, nor the sections left empty
func (ss *Session) removeDefaultValues() {
	cfg, imported := ss.cfg, ss.imported
	for _, section := range cfg.Sections() {
		if !imported.SectionExists(section) {
			continue
		}

		for _, p := range cfg.Parameters(section) {
			if !imported.Exists(section, p) {
				continue
			}

			v, ok := cfg.Val(section, p)
			iv, _ := imported.Val(section, p)
			if !ok || v == iv {
				cfg.DelVal(section, p)
			}
		}

		if len(cfg.Parameters(section)) == 0 {
			cfg.DeleteSection(section)
		}
	}
}

// chownFromEnv gives the file to PF_UID:PF_GID when set, as the Perl
// controller commit does
func chownFromEnv(ctx context.Context, file string) {
	uid, gid := os.Getenv("PF_UID"), os.Getenv("PF_GID")
	if uid == "" || gid == "" {
		return
	}

	u, err1 := strconv.Atoi(uid)
	g, err2 := strconv.Atoi(gid)
	if err1 != nil || err2 != nil {
		return
	}

	if err := os.Chown(file, u, g); err != nil {
		log.LoggerWContext(ctx).Warn(fmt.Sprintf("Unable to chown %s: %s", file, err))
	}
}

// writeConfigVersion is pf::config::cluster::set_config_version
func writeConfigVersion(file string, version int64) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), ".config_version-*")
	if err != nil {
		return err
	}

	name := tmp.Name()
	_, err = tmp.WriteString(strconv.FormatInt(version, 10))
	if err == nil {
		err = tmp.Chmod(0660)
	}

	if cerr := tmp.Close(); err == nil {
		err = cerr
	}

	if err == nil {
		err = os.Rename(name, file)
	}

	if err != nil {
		os.Remove(name)
	}

	return err
}

// DefaultSyncer is pf::ConfigStore::commitPfconfig: in a cluster, the
// expire_cluster API expires the namespace on every member and pushes the
// file to them; otherwise the namespace is expired on the local pfconfig.
type DefaultSyncer struct{}

func (DefaultSyncer) Sync(ctx context.Context, s *Store) error {
	if s.PfconfigNamespace == "" {
		log.LoggerWContext(ctx).Warn("Can't expire pfconfig for " + s.File + " because the pfconfig namespace is not defined.")
		return nil
	}

	if _, clustered := cluster.EnabledServers(ctx); clustered {
		_, err := jsonrpc2.NewClientFromConfig(ctx).Call(
			ctx,
			"expire_cluster",
			[]any{"namespace", s.PfconfigNamespace, "conf_file", s.File},
		)
		if err != nil {
			return fmt.Errorf("Could not synchronize cluster (%s).", err)
		}

		return nil
	}

	// TODO: commit to the git storage when it is enabled (commitGitStorage)
	return pfconfigdriver.ExpireNamespace(ctx, s.PfconfigNamespace, false)
}

// SafeFileUpdate is safe_file_update of pf::util: the content is written to
// a temporary file of the directory (created when missing), renamed to the
// file, readable by its group and given to PF_UID:PF_GID
func SafeFileUpdate(ctx context.Context, file string, content []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0770); err != nil {
		return err
	}

	chownFromEnv(ctx, dir)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(file)+"-*")
	if err != nil {
		return err
	}

	name := tmp.Name()
	_, err = tmp.Write(content)
	if err == nil {
		err = tmp.Chmod(0660)
	}

	if cerr := tmp.Close(); err == nil {
		err = cerr
	}

	if err == nil {
		err = os.Rename(name, file)
	}

	if err != nil {
		os.Remove(name)
		return err
	}

	chownFromEnv(ctx, file)
	return nil
}
