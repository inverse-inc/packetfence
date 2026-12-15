SET sql_mode = "NO_ENGINE_SUBSTITUTION";

--
-- PacketFence SQL schema upgrade from 15.0 to 15.1
--


--
-- Setting the major/minor version of the DB
--

SET @MAJOR_VERSION = 16;
SET @MINOR_VERSION = 0;


SET @PREV_MAJOR_VERSION = 15;
SET @PREV_MINOR_VERSION = 2;

--
-- The VERSION_INT to ensure proper ordering of the version in queries
--

SET @VERSION_INT = @MAJOR_VERSION << 16 | @MINOR_VERSION << 8;

SET @PREV_VERSION_INT = @PREV_MAJOR_VERSION << 16 | @PREV_MINOR_VERSION << 8;

--
-- Stored procedures
--
-- All procedures used by this upgrade are defined together here, then dropped
-- in the cleanup section at the end.
--
-- The Add*/Drop* helpers exist for cross-engine portability: MariaDB supports
-- `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`, `ADD [UNIQUE] {KEY|INDEX} IF NOT
-- EXISTS` and `DROP INDEX IF EXISTS`, but stock MySQL (5.6/5.7/8.0) does NOT.
-- To keep a single upgrade script that runs cleanly and re-runnably
-- (idempotent) on MariaDB, MySQL 5 and MySQL 8, do NOT use the `IF [NOT]
-- EXISTS` clause on ALTER TABLE -- call these helpers instead. They check
-- INFORMATION_SCHEMA and emit the DDL via a prepared statement only when
-- needed. Every construct used (stored procedures with IN params,
-- INFORMATION_SCHEMA, PREPARE/EXECUTE/DEALLOCATE on ALTER TABLE) is supported
-- on MySQL >= 5.0.13 and every MariaDB release.
--

--
-- ValidateVersion: aborts the upgrade unless the DB is at the expected
-- previous version (@PREV_VERSION_INT).
--
DROP PROCEDURE IF EXISTS ValidateVersion;
DELIMITER //
CREATE PROCEDURE ValidateVersion()
BEGIN
    DECLARE PREVIOUS_VERSION int(11);
    DECLARE PREVIOUS_VERSION_STRING varchar(11);
    DECLARE _message varchar(255);
    SELECT id, version INTO PREVIOUS_VERSION, PREVIOUS_VERSION_STRING FROM pf_version ORDER BY id DESC LIMIT 1;

      IF PREVIOUS_VERSION != @PREV_VERSION_INT THEN
        SELECT CONCAT('PREVIOUS VERSION ', PREVIOUS_VERSION_STRING, ' DOES NOT MATCH ', CONCAT_WS('.', @PREV_MAJOR_VERSION, @PREV_MINOR_VERSION)) INTO _message;
        SIGNAL SQLSTATE VALUE '99999'
              SET MESSAGE_TEXT = _message;
      END IF;
END
//
DELIMITER ;

--
-- AddColumnUnlessExists: add a column only if it is missing.
--   Example:
--   CALL AddColumnUnlessExists('locationlog', 'switch_id',
--       'VARCHAR(255) DEFAULT NULL AFTER `switch_mac`');
--
DROP PROCEDURE IF EXISTS AddColumnUnlessExists;
DELIMITER //
CREATE PROCEDURE AddColumnUnlessExists(
    IN p_table      VARCHAR(64),
    IN p_column     VARCHAR(64),
    IN p_definition TEXT
)
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM INFORMATION_SCHEMA.COLUMNS
        WHERE TABLE_SCHEMA = DATABASE()
          AND TABLE_NAME   = p_table
          AND COLUMN_NAME  = p_column
    ) THEN
        SET @ddl = CONCAT('ALTER TABLE `', p_table, '` ADD COLUMN `', p_column, '` ', p_definition);
        PREPARE stmt FROM @ddl;
        EXECUTE stmt;
        DEALLOCATE PREPARE stmt;
    END IF;
END
//
DELIMITER ;

--
-- DropColumnIfExists: drop a column only if it exists.
--   Example:
--   CALL DropColumnIfExists('locationlog', 'old_column');
--
DROP PROCEDURE IF EXISTS DropColumnIfExists;
DELIMITER //
CREATE PROCEDURE DropColumnIfExists(
    IN p_table  VARCHAR(64),
    IN p_column VARCHAR(64)
)
BEGIN
    IF EXISTS (
        SELECT 1 FROM INFORMATION_SCHEMA.COLUMNS
        WHERE TABLE_SCHEMA = DATABASE()
          AND TABLE_NAME   = p_table
          AND COLUMN_NAME  = p_column
    ) THEN
        SET @ddl = CONCAT('ALTER TABLE `', p_table, '` DROP COLUMN `', p_column, '`');
        PREPARE stmt FROM @ddl;
        EXECUTE stmt;
        DEALLOCATE PREPARE stmt;
    END IF;
END
//
DELIMITER ;

--
-- AddIndexUnlessExists: add an index/key only if it is missing. p_definition
-- is the full index clause as it would follow `ADD `.
--   Examples:
--   CALL AddIndexUnlessExists('node', 'node_bypass_role_id',
--       'INDEX `node_bypass_role_id` (`bypass_role_id`)');
--   CALL AddIndexUnlessExists('pki_certs', 'cn_serial',
--       'UNIQUE KEY `cn_serial` (`cn`,`serial_number`) USING HASH');
--
DROP PROCEDURE IF EXISTS AddIndexUnlessExists;
DELIMITER //
CREATE PROCEDURE AddIndexUnlessExists(
    IN p_table      VARCHAR(64),
    IN p_index      VARCHAR(64),
    IN p_definition TEXT
)
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM INFORMATION_SCHEMA.STATISTICS
        WHERE TABLE_SCHEMA = DATABASE()
          AND TABLE_NAME   = p_table
          AND INDEX_NAME   = p_index
    ) THEN
        SET @ddl = CONCAT('ALTER TABLE `', p_table, '` ADD ', p_definition);
        PREPARE stmt FROM @ddl;
        EXECUTE stmt;
        DEALLOCATE PREPARE stmt;
    END IF;
END
//
DELIMITER ;

--
-- DropIndexIfExists: drop an index only if it exists.
--   Example:
--   CALL DropIndexIfExists('bandwidth_accounting', 'bandwidth_accounting_tenant_id_mac');
--
DROP PROCEDURE IF EXISTS DropIndexIfExists;
DELIMITER //
CREATE PROCEDURE DropIndexIfExists(
    IN p_table VARCHAR(64),
    IN p_index VARCHAR(64)
)
BEGIN
    IF EXISTS (
        SELECT 1 FROM INFORMATION_SCHEMA.STATISTICS
        WHERE TABLE_SCHEMA = DATABASE()
          AND TABLE_NAME   = p_table
          AND INDEX_NAME   = p_index
    ) THEN
        SET @ddl = CONCAT('ALTER TABLE `', p_table, '` DROP INDEX `', p_index, '`');
        PREPARE stmt FROM @ddl;
        EXECUTE stmt;
        DEALLOCATE PREPARE stmt;
    END IF;
END
//
DELIMITER ;

--
-- Updating to current version
--
\! echo "Checking PacketFence schema version...";
call ValidateVersion;

--
-- UPGRADE STATEMENTS GO HERE
--

--
-- Index switch_observability_acls by mac for the switch_observability_acls_cleanup task
-- and for per-device ACL lookups
--
\! echo "Adding index switch_observability_acls_mac_enforcement to switch_observability_acls...";
CALL AddIndexUnlessExists('switch_observability_acls', 'switch_observability_acls_mac_enforcement',
    'KEY `switch_observability_acls_mac_enforcement` (`mac`,`enforcement_timestamp`)');

--
-- switch_observability_acls: allow several devices (MAC addresses) on the same
-- switch port. The unique (switch_id, port) key made the upsert of a second
-- MAB device on a port overwrite the row of the first one.
--
\! echo "Making index switch_observability_acls_switch_port non unique...";
CALL DropIndexIfExists('switch_observability_acls', 'switch_observability_acls_switch_port');
CALL AddIndexUnlessExists('switch_observability_acls', 'switch_observability_acls_switch_port',
    'KEY `switch_observability_acls_switch_port` (`switch_id`,`port`)');

--
-- Remove phantom switch_observability rows written by 15.1 / 15.2: the flow
-- aggregator upserted the agent address even when the collector had not set
-- it ("invalid IP") or when it was 0.0.0.0, and pfacct accepted an empty id.
--
\! echo "Removing phantom switch_observability rows...";
DELETE FROM switch_observability WHERE switch_id IN ('', 'invalid IP', '0.0.0.0');

--
-- FREERADIUS_DECODE: decode byte-wise so the function works on MySQL 8
-- (it raised ERROR 3854 for every input there) and returns valid UTF-8
--
\! echo "Updating FREERADIUS_DECODE...";
DROP FUNCTION IF EXISTS `FREERADIUS_DECODE`;
DELIMITER ;;
CREATE FUNCTION `FREERADIUS_DECODE`(str text) RETURNS MEDIUMTEXT CHARSET utf8mb4
    DETERMINISTIC
BEGIN
    -- Decode byte-wise: MySQL 8 refuses to mix CHAR(128..255) into a utf8mb4 string.
    DECLARE result MEDIUMBLOB;
    DECLARE ind INT DEFAULT 0;

    SET result = CONVERT(str USING binary);
    WHILE ind <= 255 DO
       SET result = REPLACE(result, CONVERT(CONCAT('=', LPAD(LOWER(HEX(ind)), 2, 0)) USING binary), CHAR(ind));
       SET result = REPLACE(result, CONVERT(CONCAT('=', LPAD(HEX(ind), 2, 0)) USING binary), CHAR(ind));
       SET ind = ind + 1;
    END WHILE;

    -- Bytes that do not form valid utf8mb4 cannot be returned; keep the input as-is.
    IF NOT (CONVERT(CONVERT(result USING utf8mb4) USING binary) <=> result) THEN
        RETURN str;
    END IF;
    RETURN CONVERT(result USING utf8mb4);
END ;;
DELIMITER ;

--
-- Record the authentication source type alongside the source id in auth_log
--
\! echo "Adding column source_type to auth_log...";
CALL AddColumnUnlessExists('auth_log', 'source_type',
    'VARCHAR(255) NOT NULL DEFAULT "" AFTER `source`');

--
-- Record the authentication source on the node itself.
--
-- pf::radius already resolves the matched source id and already treats it as a
-- node attribute (%NODE_ATTRIBUTES_TO_RADIUS_ATTRIBUTES maps source =>
-- PacketFence-Source), but it was only ever forwarded to radius_audit_log and
-- never persisted. person.source cannot serve this purpose: person is 1:N with
-- node (many devices share a pid, commonly 'default'), so it is last-write-wins
-- across a person's devices.
--
-- Not backfillable: existing rows keep NULL / "". Consumers must treat an empty
-- source_type as UNCLASSIFIED, never as a guest or a non-guest.
--
\! echo "Adding columns source and source_type to node...";
CALL AddColumnUnlessExists('node', 'source',
    'VARCHAR(255) DEFAULT NULL AFTER `bypass_acls`');
CALL AddColumnUnlessExists('node', 'source_type',
    'VARCHAR(255) NOT NULL DEFAULT "" AFTER `source`');

--
-- Record the source FAMILY alongside the concrete type.
--
-- source_type is the leaf: a Facebook login records 'Facebook', a Github login
-- 'Github', and so on. Anything that wants to ask "was this a social login?" has
-- to enumerate every provider that exists, and quietly gets the wrong answer the
-- next time one is added.
--
-- source_base_type is the family, taken from the class hierarchy
-- (pf::Authentication::Source::base_type): all six OAuth providers record
-- 'OAuth', AD/EDIR/GoogleWorkspaceLDAP record 'LDAP', Paypal/Stripe record
-- 'Billing'. A new provider inherits its family the moment it is written.
--
-- Not backfillable: existing rows keep "". Consumers must treat an empty value
-- as UNCLASSIFIED, never as a match or a non-match.
--
\! echo "Adding column source_base_type to node and auth_log...";
CALL AddColumnUnlessExists('node', 'source_base_type',
    'VARCHAR(255) NOT NULL DEFAULT "" AFTER `source_type`');
CALL AddColumnUnlessExists('auth_log', 'source_base_type',
    'VARCHAR(255) NOT NULL DEFAULT "" AFTER `source_type`');

--
-- Indexes for the usage-counting queries, and for the captive portal write path.
--
-- Each index is added by its own guarded ALTER (AddIndexUnlessExists) so a partial
-- prior run re-runs cleanly -- combining them into one ALTER would fail the retry
-- once any single index already existed. So this is three separate builds and three
-- metadata-lock windows, not one combined ALTER. The standard upgrade stops the
-- PacketFence services first, so nothing else holds those locks. Where several
-- databases share one server and are upgraded live, bound the wait for that run
-- (mysql --init-command="SET SESSION lock_wait_timeout=5") and upgrade them one
-- after the other.
--
-- auth_log_completion covers the UPDATE issued by pf::auth_log::invalidate_previous
-- and record_completed_guest/_oauth (WHERE process_name/source/mac ORDER BY
-- attempted_at DESC LIMIT 1), which has no usable index today: measured as a
-- full scan of every row on the synchronous path of every portal login. With 8
-- concurrent completions on a 5M-row auth_log a single UPDATE ran 322s and the
-- others timed out (ER_LOCK_WAIT_TIMEOUT); with the index the same workload
-- completes in 5.5s.
--
-- attempted_at must remain the last part and must be reached through full-length
-- equalities: prefix key parts are excluded from const_key_parts, which would
-- reintroduce the filesort this index exists to remove.
--
\! echo "Adding index auth_log_completion to auth_log...";
CALL AddIndexUnlessExists('auth_log', 'auth_log_completion',
    'KEY `auth_log_completion` (`mac`,`source`,`process_name`,`attempted_at`)');

--
-- The third column is source_base_type, not source_type. Filtering on a column
-- the index does not contain does not merely lose covering -- measured on 5M
-- rows, the optimizer dropped completed_at from the range entirely, degrading to
-- a ref on status alone (70% of the table) and taking the query from 1.1s to
-- over two minutes. Both columns will not fit: 1022 + 6 + 1022 + 1022 + 69 =
-- 3141 bytes exceeds InnoDB's 3072 key limit.
--
-- Nothing else loses an index path by this: the report.conf reports that display
-- source_type use date_field=attempted_at and are served by KEY attempted_at.
--
\! echo "Adding index auth_log_billing to auth_log...";
CALL AddIndexUnlessExists('auth_log', 'auth_log_billing',
    'KEY `auth_log_billing` (`status`,`completed_at`,`source_base_type`,`mac`)');

\! echo "Adding index node_status_last_seen to node...";
CALL AddIndexUnlessExists('node', 'node_status_last_seen',
    'KEY `node_status_last_seen` (`status`,`last_seen`,`pid`)');

--
-- locationlog_synchronize reads the newest open entry of a switchport on every
-- wired authorization (ORDER BY start_time DESC LIMIT 1 on switch, port, voip,
-- end_time). The old locationlog_view_switchport (switch, port, vlan) does not
-- contain end_time, so a port that accumulated open entries (no RADIUS
-- accounting, many endpoints swapped on it) was read through locationlog_end_time
-- and filesorted on every request: 100 ms for 15k open entries, 1 ms with this
-- index. Nothing filters locationlog by switch, port and vlan together, and
-- lookups by switch and port are served by the prefix of the new index.
-- The new index is added before the old one is dropped, so the switchport
-- lookups always have one.
--
\! echo "Replacing index locationlog_view_switchport by locationlog_open_switchport on locationlog...";
CALL AddIndexUnlessExists('locationlog', 'locationlog_open_switchport',
    'KEY `locationlog_open_switchport` (`switch`,`port`,`voip`,`end_time`,`start_time`)');
CALL DropIndexIfExists('locationlog', 'locationlog_view_switchport');

-- Default User and Machine roles: missing from the schema of fresh installs
-- until the roles were saved once
--
INSERT IGNORE INTO `node_category` (name,notes) VALUES ("User","User role");
INSERT IGNORE INTO `node_category` (name,notes) VALUES ("Machine","Machine role");

\! echo "Updating locationlog";
CALL AddColumnUnlessExists('locationlog', 'teap_username', "varchar(255) DEFAULT '' NOT NULL");
CALL AddColumnUnlessExists('locationlog', 'teap_machinename', "varchar(255) DEFAULT '' NOT NULL");

\! echo "Updating locationlog_history";
CALL AddColumnUnlessExists('locationlog_history', 'teap_username', "varchar(255) DEFAULT '' NOT NULL");
CALL AddColumnUnlessExists('locationlog_history', 'teap_machinename', "varchar(255) DEFAULT '' NOT NULL");

\! echo "Updating locationlog_insert_in_history_after_insert";
DELIMITER /
DROP TRIGGER IF EXISTS locationlog_insert_in_history_after_insert;
CREATE TRIGGER locationlog_insert_in_history_after_insert AFTER UPDATE on locationlog
FOR EACH ROW
BEGIN
    IF OLD.session_id <=> NEW.session_id THEN
        INSERT INTO locationlog_history
        SET
            mac = OLD.mac,
            switch = OLD.switch,
            port = OLD.port,
            vlan = OLD.vlan,
            role = OLD.role,
            connection_type = OLD.connection_type,
            connection_sub_type = OLD.connection_sub_type,
            dot1x_username = OLD.dot1x_username,
            ssid = OLD.ssid,
            start_time = OLD.start_time,
            end_time = CASE
            WHEN OLD.end_time = '0000-00-00 00:00:00' THEN NOW()
            WHEN OLD.end_time > NOW() THEN NOW()
            ELSE OLD.end_time
            END,
            switch_ip = OLD.switch_ip,
            switch_mac = OLD.switch_mac,
            switch_id = OLD.switch_id,
            teap_username = OLD.teap_username,
            teap_machinename = OLD.teap_machinename,
            stripped_user_name = OLD.stripped_user_name,
            realm = OLD.realm,
            session_id = OLD.session_id,
            ifDesc = OLD.ifDesc,
            voip = OLD.voip
        ;
  END IF;
END /
DELIMITER ;

--
-- The storage of the admin UI plugins: a plugin reads and writes its own rows
-- through the storage library. The rows are scoped by `plugin`.
--
\! echo "Creating table plugin_data...";
CREATE TABLE IF NOT EXISTS `plugin_data` (
  `plugin` varchar(63) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `type` varchar(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `id` varchar(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `owner` varchar(255) DEFAULT NULL,
  `parent` varchar(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL,
  `key1` varchar(191) DEFAULT NULL,
  `key2` varchar(191) DEFAULT NULL,
  `data` JSON NOT NULL,
  `created_at` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`plugin`,`type`,`id`),
  KEY `plugin_data_owner` (`plugin`,`type`,`owner`,`updated_at`),
  KEY `plugin_data_parent` (`plugin`,`type`,`parent`,`id`),
  KEY `plugin_data_key1` (`plugin`,`type`,`key1`),
  KEY `plugin_data_key2` (`plugin`,`type`,`key2`),
  KEY `plugin_data_updated` (`plugin`,`type`,`updated_at`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

\! echo "Creating table plugin_search...";
CREATE TABLE IF NOT EXISTS `plugin_search` (
  `plugin` varchar(63) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `type` varchar(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `id` varchar(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `text` mediumtext NOT NULL,
  PRIMARY KEY (`plugin`,`type`,`id`),
  FULLTEXT KEY `plugin_search_text` (`text`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

\! echo "Creating table plugin_file...";
CREATE TABLE IF NOT EXISTS `plugin_file` (
  `plugin` varchar(63) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `type` varchar(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `id` varchar(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  `parent` varchar(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL,
  `name` varchar(255) NOT NULL,
  `mime` varchar(128) NOT NULL DEFAULT 'application/octet-stream',
  `size` bigint NOT NULL,
  `sha256` char(64) NOT NULL,
  `content` mediumblob NOT NULL,
  `created_at` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`plugin`,`type`,`id`),
  KEY `plugin_file_parent` (`plugin`,`type`,`parent`),
  KEY `plugin_file_sha` (`plugin`,`sha256`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

--
-- Tables of the plugins of the development versions of this release, replaced
-- by the plugin storage
--
\! echo "Dropping table ui_plugin...";
DROP TABLE IF EXISTS `ui_plugin`;

\! echo "Dropping table plugin_version...";
DROP TABLE IF EXISTS `plugin_version`;

\! echo "Dropping table chatbot_file...";
DROP TABLE IF EXISTS `chatbot_file`;

\! echo "Dropping table chatbot_message...";
DROP TABLE IF EXISTS `chatbot_message`;

\! echo "Dropping table chatbot_usage...";
DROP TABLE IF EXISTS `chatbot_usage`;

\! echo "Dropping table chatbot_setting...";
DROP TABLE IF EXISTS `chatbot_setting`;

\! echo "Dropping table chatbot_thread...";
DROP TABLE IF EXISTS `chatbot_thread`;

--
-- pfpki: configurable renewal-mail schedule (Profile.RenewalMailDays /
-- Cert.AlertedDays)
--
\! echo "Adding column renewal_mail_days to pki_profiles...";
CALL AddColumnUnlessExists('pki_profiles', 'renewal_mail_days',
    'longtext DEFAULT NULL AFTER `maximum_duplicated_cn`');

\! echo "Adding column alerted_days to pki_certs...";
CALL AddColumnUnlessExists('pki_certs', 'alerted_days',
    'longtext DEFAULT NULL AFTER `alert`');

--
-- pfpki: ACME account back-link on issued certs (ownership check for
-- ACME cert download / revoke-cert)
--
\! echo "Adding column acme_account_id to pki_certs...";
CALL AddColumnUnlessExists('pki_certs', 'acme_account_id',
    'bigint(20) unsigned DEFAULT NULL AFTER `alerted_days`');
CALL AddIndexUnlessExists('pki_certs', 'idx_pki_certs_acme_account_id',
    'KEY `idx_pki_certs_acme_account_id` (`acme_account_id`)');

--
-- pfpki: ACME (RFC 8555) per-profile settings
--
\! echo "Adding ACME columns to pki_profiles...";
CALL AddColumnUnlessExists('pki_profiles', 'acme_enabled',
    'bigint(20) DEFAULT 0 AFTER `renewal_mail_days`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_allowed_identifiers',
    'longtext DEFAULT NULL AFTER `acme_enabled`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_eab_required',
    'bigint(20) DEFAULT 1 AFTER `acme_allowed_identifiers`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_attestation_formats',
    'longtext DEFAULT NULL AFTER `acme_eab_required`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_attestation_roots',
    'longtext DEFAULT NULL AFTER `acme_attestation_formats`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_account_expiry',
    'bigint(20) DEFAULT 365 AFTER `acme_attestation_roots`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_order_expiry',
    'bigint(20) DEFAULT 7 AFTER `acme_account_expiry`');
CALL AddColumnUnlessExists('pki_profiles', 'acme_authz_expiry',
    'bigint(20) DEFAULT 24 AFTER `acme_order_expiry`');

--
-- pfpki: EST (RFC 7030) per-profile settings
--
\! echo "Adding EST columns to pki_profiles...";
CALL AddColumnUnlessExists('pki_profiles', 'est_enabled',
    'bigint(20) DEFAULT 0 AFTER `acme_authz_expiry`');
CALL AddColumnUnlessExists('pki_profiles', 'est_username',
    'longtext DEFAULT NULL AFTER `est_enabled`');
CALL AddColumnUnlessExists('pki_profiles', 'est_password',
    'longtext DEFAULT NULL AFTER `est_username`');

--
-- pfpki: CA keys held in an HSM (PKCS#11)
--
\! echo "Creating table pki_hsms...";
CREATE TABLE IF NOT EXISTS `pki_hsms` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `name` varchar(191) DEFAULT NULL,
  `module` longtext DEFAULT NULL,
  `token_label` longtext DEFAULT NULL,
  `pin` longtext DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `name` (`name`),
  KEY `idx_pki_hsms_deleted_at` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

\! echo "Adding HSM columns to pki_cas...";
CALL AddColumnUnlessExists('pki_cas', 'hsm_id',
    'bigint(20) unsigned DEFAULT NULL AFTER `serial_number`');
CALL AddColumnUnlessExists('pki_cas', 'hsm_key_id',
    'varchar(64) DEFAULT NULL AFTER `hsm_id`');
CALL AddIndexUnlessExists('pki_cas', 'hsm_id',
    'KEY `hsm_id` (`hsm_id`)');

--
-- pfpki: ACME state tables
--
\! echo "Creating ACME tables...";
CREATE TABLE IF NOT EXISTS `pki_acme_accounts` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `profile_id` bigint(20) unsigned NOT NULL,
  `key_id` varchar(256) DEFAULT NULL,
  `key_thumbprint` varchar(64) DEFAULT NULL,
  `jwk` longtext DEFAULT NULL,
  `status` varchar(16) DEFAULT 'valid',
  `contact` text DEFAULT NULL,
  `external_account_key_id` varchar(64) DEFAULT NULL,
  `expires_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `acme_account_keyid` (`key_id`),
  UNIQUE KEY `acme_account_profile_thumbprint` (`profile_id`,`key_thumbprint`),
  KEY `acme_account_thumbprint` (`key_thumbprint`),
  KEY `idx_pki_acme_accounts_profile_id` (`profile_id`),
  KEY `idx_pki_acme_accounts_external_account_key_id` (`external_account_key_id`),
  KEY `idx_pki_acme_accounts_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_pki_acme_accounts_profile` FOREIGN KEY (`profile_id`) REFERENCES `pki_profiles` (`id`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

CREATE TABLE IF NOT EXISTS `pki_acme_nonces` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `token` varchar(64) DEFAULT NULL,
  `expires_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `acme_nonce_token` (`token`),
  KEY `idx_pki_acme_nonces_expires_at` (`expires_at`),
  KEY `idx_pki_acme_nonces_deleted_at` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

CREATE TABLE IF NOT EXISTS `pki_acme_orders` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `account_id` bigint(20) unsigned NOT NULL,
  `status` varchar(16) DEFAULT 'pending',
  `expires_at` datetime(3) DEFAULT NULL,
  `not_before` datetime(3) DEFAULT NULL,
  `not_after` datetime(3) DEFAULT NULL,
  `identifiers` text DEFAULT NULL,
  `authz_ids` text DEFAULT NULL,
  `cert_serial_number` varchar(80) DEFAULT NULL,
  `error` text DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_pki_acme_orders_account_id` (`account_id`),
  KEY `idx_pki_acme_orders_expires_at` (`expires_at`),
  KEY `idx_pki_acme_orders_cert_serial_number` (`cert_serial_number`),
  KEY `idx_pki_acme_orders_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_pki_acme_orders_account` FOREIGN KEY (`account_id`) REFERENCES `pki_acme_accounts` (`id`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

CREATE TABLE IF NOT EXISTS `pki_acme_authzs` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `account_id` bigint(20) unsigned NOT NULL,
  `order_id` bigint(20) unsigned NOT NULL,
  `identifier_type` varchar(32) DEFAULT NULL,
  `value` varchar(255) DEFAULT NULL,
  `status` varchar(16) DEFAULT 'pending',
  `expires_at` datetime(3) DEFAULT NULL,
  `wildcard` tinyint(1) DEFAULT 0,
  `attested_spki` text DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_pki_acme_authzs_account_id` (`account_id`),
  KEY `idx_pki_acme_authzs_order_id` (`order_id`),
  KEY `idx_pki_acme_authzs_expires_at` (`expires_at`),
  KEY `idx_pki_acme_authzs_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_pki_acme_authzs_account` FOREIGN KEY (`account_id`) REFERENCES `pki_acme_accounts` (`id`),
  CONSTRAINT `fk_pki_acme_authzs_order` FOREIGN KEY (`order_id`) REFERENCES `pki_acme_orders` (`id`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

CREATE TABLE IF NOT EXISTS `pki_acme_challenges` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `authz_id` bigint(20) unsigned NOT NULL,
  `type` varchar(32) DEFAULT NULL,
  `token` varchar(64) DEFAULT NULL,
  `status` varchar(16) DEFAULT 'pending',
  `validated` datetime(3) DEFAULT NULL,
  `error` text DEFAULT NULL,
  `retry_after` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_pki_acme_challenges_authz_id` (`authz_id`),
  KEY `idx_pki_acme_challenges_token` (`token`),
  KEY `idx_pki_acme_challenges_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_pki_acme_challenges_authz` FOREIGN KEY (`authz_id`) REFERENCES `pki_acme_authzs` (`id`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

CREATE TABLE IF NOT EXISTS `pki_acme_eab_keys` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `profile_id` bigint(20) unsigned NOT NULL,
  `key_id` varchar(64) DEFAULT NULL,
  `hmac_key` varchar(128) DEFAULT NULL,
  `reference` varchar(128) DEFAULT NULL,
  `bound_account_id` bigint(20) unsigned DEFAULT NULL,
  `bound_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `acme_eab_keyid` (`key_id`),
  KEY `idx_pki_acme_eab_keys_profile_id` (`profile_id`),
  KEY `idx_pki_acme_eab_keys_bound_account_id` (`bound_account_id`),
  KEY `idx_pki_acme_eab_keys_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_pki_acme_eab_keys_profile` FOREIGN KEY (`profile_id`) REFERENCES `pki_profiles` (`id`)
) ENGINE=InnoDB DEFAULT CHARACTER SET = 'utf8mb4' COLLATE = 'utf8mb4_general_ci';

-- One account per key per profile; covers pki_acme_accounts created by a
-- pre-release build before the unique key was part of the table.
CALL AddIndexUnlessExists('pki_acme_accounts', 'acme_account_profile_thumbprint',
    'UNIQUE KEY `acme_account_profile_thumbprint` (`profile_id`,`key_thumbprint`)');

--
-- Clean up the helper / validation procedures
--
DROP PROCEDURE IF EXISTS ValidateVersion;
DROP PROCEDURE IF EXISTS AddColumnUnlessExists;
DROP PROCEDURE IF EXISTS DropColumnIfExists;
DROP PROCEDURE IF EXISTS AddIndexUnlessExists;
DROP PROCEDURE IF EXISTS DropIndexIfExists;

\! echo "Incrementing PacketFence schema version...";
INSERT IGNORE INTO pf_version (id, version, created_at) VALUES (@VERSION_INT, CONCAT_WS('.', @MAJOR_VERSION, @MINOR_VERSION), NOW());


\! echo "Upgrade completed successfully.";
