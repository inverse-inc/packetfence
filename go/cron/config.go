package maint

import (
	"context"
	"errors"
	"reflect"

	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/robfig/cron/v3"
)

var CachedCronConfig = pfconfigdriver.NewCachedValue(reflect.TypeOf(pfconfigdriver.Cron{}))

// shutdownCtx is done once Shutdown is called. Jobs that run until pfcron
// stops (pfflow) return when it is done, so cron.Stop(), which waits for the
// running jobs, does not wait for them forever.
var shutdownCtx, shutdown = context.WithCancel(context.Background())

// Shutdown asks the jobs that run until pfcron stops to return.
func Shutdown() {
	shutdown()
}

type JobSetupConfig interface {
	cron.Job
	Schedule() cron.Schedule
	ScheduleSpec() string
	Name() string
	ForceLocal() bool
}

var builders = map[string]func(map[string]interface{}) JobSetupConfig{
	"fingerbank_data_update":        NewFingerbankDataUpdate,
	"fingerbank_device_profiles":    NewFingerbankDeviceProfiles,
	"certificates_check":            NewCertificatesCheck,
	"pki_certificates_check":        NewPkiCertificatesCheck,
	"pki_process_cloud_revocations": NewPkiProcessCloudRevocations,
	"file_logger":                   NewFileLogger,
	"cleanup_chi_database_cache":    NewChiCleanup,
	"bandwidth_maintenance":         NewBandwidthMaintenance,
	"ip4log_cleanup":                NewIp4logCleanup,
	"ip6log_cleanup":                NewIp6logCleanup,
	"flush_dns_audit_log":           NewFlushDNSAuditLog,
	"pfflow":                        NewPfFlowJob,
	"pfflow_receiver":               NewPfFlowReceiverJob,
	"purge_binary_logs":             MakeSingleWindowSqlJobSetupConfig(`PURGE BINARY LOGS BEFORE (NOW() - INTERVAL ? SECOND)`),
	"admin_api_audit_log_cleanup":   MakeWindowSqlJobSetupConfig(`DELETE FROM admin_api_audit_log WHERE created_at < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
	// ACME state grows quickly under churn: every device enrollment
	// produces one order, one or more authzs, one challenge per authz,
	// plus a transient nonce. We sweep the four expirable tables in
	// dependency order (challenges -> authzs -> orders -> nonces) so no
	// delete ever trips the DB-level foreign keys between them. Consumed
	// nonces are deleted by the ACME server; this only drops the ones
	// that expired unused.
	"pki_acme_state_cleanup": MakeMultiWindowSqlJobSetupConfig(
		// Single-table DELETEs only: MySQL/MariaDB reject LIMIT on a
		// multi-table DELETE. Children go first, and each parent delete is
		// guarded by NOT EXISTS so a batch that only got through part of
		// the children never orphans rows behind the FK.
		`DELETE FROM pki_acme_challenges WHERE authz_id IN (SELECT id FROM pki_acme_authzs WHERE expires_at < DATE_SUB(?, INTERVAL ? SECOND)) LIMIT ?`,
		`DELETE FROM pki_acme_authzs WHERE expires_at < DATE_SUB(?, INTERVAL ? SECOND) AND NOT EXISTS (SELECT 1 FROM pki_acme_challenges c WHERE c.authz_id = pki_acme_authzs.id) LIMIT ?`,
		`DELETE FROM pki_acme_orders WHERE expires_at < DATE_SUB(?, INTERVAL ? SECOND) AND NOT EXISTS (SELECT 1 FROM pki_acme_authzs a WHERE a.order_id = pki_acme_orders.id) LIMIT ?`,
		`DELETE FROM pki_acme_nonces WHERE expires_at < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`,
	),
	"auth_log_cleanup": MakeWindowSqlJobSetupConfig(`DELETE FROM auth_log WHERE attempted_at < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
	// node_meta carries monthly billing aggregates with names of the form
	// 'mard-YYYYMM' and 'guest-YYYYMM'. SUBSTRING_INDEX(name, '-', -1) peels
	// the trailing YYYYMM; lexical comparison against DATE_FORMAT(cutoff,
	// '%Y%m') is correct because YYYYMM strings sort chronologically. The
	// prefix LIKE filter leaves every other node_meta row (notably the
	// existing 'gc_agent' marker) untouched.
	"node_meta_billing_retention": MakeWindowSqlJobSetupConfig(
		`DELETE FROM node_meta WHERE (name LIKE 'mard-%' OR name LIKE 'guest-%') AND SUBSTRING_INDEX(name, '-', -1) < DATE_FORMAT(DATE_SUB(?, INTERVAL ? SECOND), '%Y%m') LIMIT ?`,
	),
	"dns_audit_log_cleanup":        MakeWindowSqlJobSetupConfig(`DELETE FROM dns_audit_log WHERE created_at < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
	"radius_audit_log_cleanup":     MakeWindowSqlJobSetupConfig(`DELETE FROM radius_audit_log WHERE created_at < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
	"node_current_session_cleanup": MakeWindowSqlJobSetupConfig(`DELETE FROM node_current_session WHERE updated < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
	"security_event_purge":         MakeWindowSqlJobSetupConfig(`DELETE FROM security_event WHERE start_date < DATE_SUB(?, INTERVAL ? SECOND) AND status = 'closed' LIMIT ?`),
	"pki_revoked_certs_cleanup":    MakeWindowSqlJobSetupConfig(`DELETE FROM pki_revoked_certs WHERE revoked < DATE_SUB(?, INTERVAL ? SECOND) AND valid_until < NOW() LIMIT ?`),
	"locationlog_cleanup": MakeMultiWindowSqlJobSetupConfig(
		`DELETE FROM locationlog_history WHERE end_time < DATE_SUB(?, INTERVAL ? SECOND) AND end_time != '0000-00-00 00:00:00' LIMIT ?`,
		`DELETE FROM locationlog WHERE end_time < DATE_SUB(?, INTERVAL ? SECOND) AND end_time != '0000-00-00 00:00:00' LIMIT ?`,
	),
	"acct_cleanup": MakeMultiWindowSqlJobSetupConfig(
		`UPDATE radacct SET acctstoptime = NOW() WHERE acctstarttime < DATE_SUB(?, INTERVAL ? SECOND) AND acctstoptime IS NULL LIMIT ?`,
		`DELETE FROM radacct WHERE acctstarttime < DATE_SUB(?, INTERVAL ? SECOND) AND acctstoptime IS NOT NULL LIMIT ?`,
		`DELETE FROM radacct_log WHERE timestamp < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`,
	),
	"flush_radius_audit_log": NewFlushRadiusAuditLogJob,
	"switch_observability_acls_cleanup": MakeBatchSqlJobSetupConfig(
		`DELETE FROM switch_observability_acls WHERE mac != '' AND NOT EXISTS (SELECT 1 FROM node WHERE node.mac = switch_observability_acls.mac) LIMIT ?`,
	),
	// written by pfflow (store_events, network_communication_store.go)
	"network_communication_cleanup": MakeWindowSqlJobSetupConfig(`DELETE FROM network_communication WHERE last_seen < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
	"flow_exporter_cleanup":         MakeWindowSqlJobSetupConfig(`DELETE FROM flow_exporter WHERE last_seen < DATE_SUB(?, INTERVAL ? SECOND) LIMIT ?`),
}

// ErrNoMaintenanceTasks is returned when pfconfig answers config::Cron without
// any task.
var ErrNoMaintenanceTasks = errors.New("pfconfig returned no task for config::Cron")

// LoadMaintenanceConfig returns the tasks of config::Cron, or an error when
// they cannot be read.
//
// pfconfig always has the tasks of pfcron.conf.defaults, so an answer without
// any task is a failed fetch and not a configuration without tasks. When
// pfconfig cannot serve a namespace it closes the connection without a reply,
// and an empty reply decodes to an empty Cron without an error.
func LoadMaintenanceConfig(ctx context.Context) (map[string]interface{}, error) {
	o, err := CachedCronConfig.Value(ctx)
	if o == nil && err != nil {
		return nil, err
	}

	return maintenanceTasks(o)
}

func maintenanceTasks(o pfconfigdriver.PfconfigObject) (map[string]interface{}, error) {
	tasks, ok := o.(*pfconfigdriver.Cron)
	if !ok || tasks == nil || len(tasks.Element) == 0 {
		return nil, ErrNoMaintenanceTasks
	}

	return tasks.Element, nil
}

// GetMaintenanceConfig returns the tasks of config::Cron, nil when they cannot
// be read. Use LoadMaintenanceConfig to know why.
func GetMaintenanceConfig(ctx context.Context) map[string]interface{} {
	tasks, _ := LoadMaintenanceConfig(ctx)
	return tasks
}

func MergeArgs(a, b map[string]interface{}) map[string]interface{} {
	newArgs := make(map[string]interface{})
	for k, v := range a {
		newArgs[k] = v
	}

	for k, v := range b {
		newArgs[k] = v
	}

	return newArgs
}

func GetConfiguredJobs(maintConfig map[string]interface{}) []JobSetupConfig {
	jobs := []JobSetupConfig{}
	for name, config := range maintConfig {
		data := config.(map[string]interface{})
		if sharedutils.IsEnabled(data["status"].(string)) {
			if job := BuildJob(name, data); job != nil {
				jobs = append(jobs, job)
			}
		}
	}

	return jobs
}

func GetJob(name string, jobsConfig map[string]interface{}) JobSetupConfig {
	if config, found := jobsConfig[name]; found {
		return BuildJob(name, config.(map[string]interface{}))
	}

	return nil
}

func BuildJob(name string, config map[string]interface{}) JobSetupConfig {
	var constructor func(map[string]interface{}) JobSetupConfig
	var found bool
	if constructor, found = builders[name]; !found {
		constructor = NewPfcronJob
	}
	return constructor(config)
}

type Task struct {
	Type            string `json:"type"`
	Status          string `json:"status"`
	Description     string `json:"description"`
	ScheduleSpecStr string `json:"schedule"`
	Local           string `json:"local"`
}

func SetupTask(config map[string]interface{}) Task {
	return Task{
		Type:            config["type"].(string),
		Status:          config["status"].(string),
		Description:     config["description"].(string),
		ScheduleSpecStr: config["schedule"].(string),
		Local:           config["local"].(string),
	}
}

func (t *Task) Schedule() cron.Schedule {
	s, _ := cron.ParseStandard(t.ScheduleSpecStr)
	return s
}

func (t *Task) ScheduleSpec() string {
	return t.ScheduleSpecStr
}

func (t *Task) Name() string {
	return t.Type
}

func (t *Task) ForceLocal() bool {
	return sharedutils.IsEnabled(t.Local)
}
