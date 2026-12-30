package configapi

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The security events are also in the class table (the actions in the action
// table): pf::ConfigStore::SecurityEvents::commit reloads them after every
// commit (pf::security_event_config::_loadSecurityEventsIntoDb).

// classColumns are the columns of class, in the order of class_merge, with the
// security event parameter of each and whether the column takes NULL
var classColumns = []struct {
	column, param string
	nullable      bool
}{
	{"description", "desc", false},
	{"auto_enable", "auto_enable", false},
	{"max_enables", "max_enable", false},
	{"grace_period", "grace", false},
	{"window", "window", false},
	{"vclose", "vclose", true},
	{"priority", "priority", false},
	{"template", "template", true},
	{"max_enable_url", "max_enable_url", true},
	{"redirect_url", "redirect_url", true},
	{"button_text", "button_text", true},
	{"enabled", "enabled", false},
	{"vlan", "vlan", true},
	{"target_category", "target_category", true},
	{"delay_by", "delay_by", false},
	{"external_command", "external_command", true},
}

var (
	trailingSpacesRe  = regexp.MustCompile(`\s+$`)
	actionSeparatorRe = regexp.MustCompile(`\s*,\s*`)
)

// securityEventsConfig is the build of config::SecurityEvents: the sections
// with the values of the default section, the trailing whitespaces removed
// (cleanup_whitespaces)
func securityEventsConfig(ss *configstore.Session) map[string]map[string]string {
	config := map[string]map[string]string{}
	for _, id := range ss.Sections() {
		data := map[string]string{}
		for k, v := range ss.ReadRaw(id, "") {
			var s string
			switch v := v.(type) {
			case string:
				s = v
			case []string:
				s = strings.Join(v, "\n")
			default:
				continue
			}

			data[k] = trailingSpacesRe.ReplaceAllString(s, "")
		}

		config[id] = data
	}

	return config
}

// syncSecurityEvents is _loadSecurityEventsIntoDb: each security event is
// merged in class (class_merge), its actions replace the ones of action, the
// classes of the other ids are removed. The errors are logged.
func syncSecurityEvents(ctx context.Context, db *gorm.DB, ss *configstore.Session) {
	logger := log.LoggerWContext(ctx)
	db = db.WithContext(ctx)
	if err := db.Exec("SELECT 1").Error; err != nil {
		logger.Error("Can't connect to db")
		return
	}

	if dbReadOnly(db) {
		logger.Error("Cannot reload security events when the database is in read only mode")
		return
	}

	// An empty config would delete every class and, through the foreign
	// key, every security event of the nodes
	config := securityEventsConfig(ss)
	if len(config) == 0 {
		logger.Error("No security events configuration found, not reloading the security events")
		return
	}

	ids := make([]string, 0, len(config))
	for id, data := range config {
		if id == "defaults" {
			id = "0"
		}

		mergeClass(ctx, db, id, data)
		ids = append(ids, id)
	}

	if err := db.Exec("DELETE FROM class WHERE security_event_id NOT IN ?", ids).Error; err != nil {
		logger.Error("Unable to remove the deleted security events: " + err.Error())
	}
}

// mergeClass is class_merge: the times in seconds (normalize_time), the
// actions of the class deleted, the class saved (an upsert of pf::dal: an
// undef value is skipped in a column that is not nullable), then its actions
// added
func mergeClass(ctx context.Context, db *gorm.DB, id string, data map[string]string) {
	logger := log.LoggerWContext(ctx)
	if err := db.Exec("DELETE FROM action WHERE security_event_id = ?", id).Error; err != nil {
		logger.Error(fmt.Sprintf("error deleting actions for class %s", id))
		return
	}

	times := map[string]bool{"grace": true, "delay_by": true}
	if w, ok := data["window"]; ok && w != "dynamic" {
		times["window"] = true
	}

	values := map[string]any{"security_event_id": id}
	columns := []string{}
	for _, c := range classColumns {
		v, defined := data[c.param]
		switch {
		case c.param == "desc":
			// $data->{desc} || ''
			if v == "0" {
				v = ""
			}
			defined = true
		case defined && times[c.param]:
			values[c.column] = normalizeTime(v)
			columns = append(columns, c.column)
			continue
		case !defined && !c.nullable:
			continue
		}

		if defined {
			values[c.column] = v
		} else {
			values[c.column] = nil
		}

		columns = append(columns, c.column)
	}

	err := db.Table("class").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "security_event_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(values).Error
	if err != nil {
		logger.Error(fmt.Sprintf("error saving class %s: %s", id, err))
	}

	actions := data["actions"]
	if actions == "" || actions == "0" {
		return
	}

	for _, action := range actionSeparatorRe.Split(actions, -1) {
		err := db.Table("action").Clauses(clause.OnConflict{DoNothing: true}).
			Create(map[string]any{"security_event_id": id, "action": action}).Error
		if err != nil {
			logger.Error(fmt.Sprintf("error adding the action %s of class %s: %s", action, id, err))
		}
	}
}

// dbReadOnly is db_readonly_mode: the read_only flag of MySQL, or a Galera
// node not ready
func dbReadOnly(db *gorm.DB) bool {
	if db.Dialector.Name() != "mysql" {
		return false
	}

	var readOnly sql.NullInt64
	if err := db.Raw("SELECT @@global.read_only").Scan(&readOnly).Error; err != nil {
		return false
	}

	if readOnly.Int64 != 0 {
		return true
	}

	return !dbWsrepHealthy(db)
}

// dbWsrepHealthy is db_wsrep_healthy: wsrep_ready is ON when there is a wsrep
// provider
func dbWsrepHealthy(db *gorm.DB) bool {
	status := func(name string) (string, bool, error) {
		var rows []struct {
			VariableName string `gorm:"column:Variable_name"`
			Value        string `gorm:"column:Value"`
		}
		if err := db.Raw("SHOW STATUS LIKE ?", name).Scan(&rows).Error; err != nil {
			return "", false, err
		}

		if len(rows) == 0 {
			return "", false, nil
		}

		return rows[0].Value, true, nil
	}

	provider, found, err := status("wsrep_provider_name")
	if err != nil {
		return false
	}

	if !found || provider == "" {
		return true
	}

	ready, found, err := status("wsrep_ready")
	return err == nil && found && ready == "ON"
}

// nextSecurityEventID is class_next_security_event_id: the highest id of
// class plus one, nil when there is no class or on an error
func nextSecurityEventID(ctx context.Context, db *gorm.DB) any {
	var id sql.NullInt64
	if err := db.WithContext(ctx).Raw("SELECT MAX(security_event_id+1) FROM class").Scan(&id).Error; err != nil {
		log.LoggerWContext(ctx).Error("Unable to get the next security event id: " + err.Error())
		return nil
	}

	if !id.Valid {
		return nil
	}

	return id.Int64
}
