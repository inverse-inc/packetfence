#!/bin/bash

set -o nounset -o pipefail -o errexit

source /usr/local/pf/addons/functions/helpers.functions
source /usr/local/pf/addons/functions/database.functions
source /usr/local/pf/addons/functions/configuration.functions

function cleanup() {
  echo "Cleaning temporary directory"
  rm -fr $extract_dir
  if [ "$mariabackup_installed" = "true" ]; then
      uninstall_mariabackup
  fi
}

prepare_import() {
    dump_path="$1"

    if ! [ -f "$dump_path" ]; then
        echo "Please specify a valid archive to extract"
        echo "Usage: import.sh /path/to/export.tgz"
        exit 1
    fi

    extract_dir=`mktemp -d`

    trap cleanup EXIT

    cp -a -- "$dump_path" "$extract_dir/export.tgz"

    pushd $extract_dir/

    main_splitter

    echo "Extracting archive..."
    tar -xf export.tgz

    echo "Found the following content in the archive:"
    ls -l | grep -v export.tgz

    main_splitter
    files_dump=`ls packetfence-conf-* || ls packetfence-files-*`
    echo "Found files dump '$files_dump'"

    echo "Extracting files dump"
    mkdir -p $extract_dir/usr/local/pf
    tar -xf $files_dump -C $extract_dir/usr/local/pf

    # fix path issue from old pf version
    if [ -f "$extract_dir/usr/local/pf/usr/local/pf/conf/pf-release" ]; then
        echo "Your version is comming from Packetfence < 13.1"
        mv $extract_dir/usr/local/pf/usr/local/pf/* $extract_dir/usr/local/pf
        rm -rf "$extract_dir/usr/local/pf/usr/"
    fi

    main_splitter
    echo "Get PF version in PacketFence export"
    pf_version_in_export=$(get_pf_version_in_export $extract_dir)
    echo "$pf_version_in_export"
    if dpkg --compare-versions "$pf_version_in_export" lt 11.0; then
        echo "PacketFence $pf_version_in_export exports cannot be imported directly. Use a PacketFence 11 or later installation to create a new export first." >&2
        exit 1
    fi

    local installed_version
    if ! installed_version=$(grep -Eo '[0-9]+\.[0-9]+\.[0-9]+$' /usr/local/pf/conf/pf-release); then
        echo "Unable to determine the installed PacketFence version." >&2
        exit 1
    fi
    if dpkg --compare-versions "$pf_version_in_export" gt "$installed_version"; then
        echo "Cannot import PacketFence $pf_version_in_export into older PacketFence $installed_version." >&2
        exit 1
    fi
    if [ "$do_restore_as_is" -eq 1 ] && dpkg --compare-versions "$pf_version_in_export" ne "$installed_version"; then
        echo "--restore-as-is requires a PacketFence $installed_version export. Omit it to migrate this PacketFence $pf_version_in_export export." >&2
        exit 1
    fi

    if [ "$do_full_import" -eq 1 ] || [ "$do_db_import" -eq 1 ]; then
        main_splitter
        local dumps=(packetfence-db-dump-*)
        if [ "${#dumps[@]}" -ne 1 ] || [ ! -f "${dumps[0]}" ]; then
            echo "The export must contain exactly one compressed database dump." >&2
            exit 1
        fi
        case "${dumps[0]}" in
            *.sql.gz)
                if [ ! -f grants.sql ]; then
                    echo "The SQL export is missing grants.sql." >&2
                    exit 1
                fi
                ;;
            *.xbstream.gz) ;;
            *) echo "Unsupported database dump format: ${dumps[0]}" >&2; exit 1 ;;
        esac
        echo "Found compressed database dump '${dumps[0]}'"
        gunzip -- "${dumps[0]}"
        db_dump=${dumps[0]%.gz}
        echo "Uncompressed database dump '$db_dump'"
    fi

    main_splitter
    echo "Stopping PacketFence services"
    systemctl cat monit >/dev/null 2>&1 && (systemctl stop monit ; systemctl disable monit)
    systemctl isolate packetfence-base
    systemctl stop packetfence-galera-autofix
}

import_db() {
    main_splitter
    if echo "$db_dump" | grep '\.sql$' >/dev/null; then
        echo "The database dump uses mysqldump"
        #TODO /tmp/grants.sql should be included in the export
        import_mysqldump grants.sql $db_dump usr/local/pf/conf/pf.conf
    elif echo "$db_dump" | grep '\.xbstream$' >/dev/null; then
        echo "The database uses mariabackup"
        # permit to remove mariabackup if everything goes well
        # or to uninstall it if a failure occurs during installation
        if install_mariabackup; then
            mariabackup_installed=true
        else
            uninstall_mariabackup
            exit 1
        fi
        import_mariabackup $db_dump
    else
        echo "Unable to detect format of the database dump"
        exit 1
    fi

    if [ "$do_restore_as_is" -eq 1 ]; then
        main_splitter
        echo "--restore-as-is: same version, skipping database upgrade"
    else
        handle_devel_upgrade `egrep -o '[0-9]+\.[0-9]+\.[0-9]+$' /usr/local/pf/conf/pf-release | egrep -o '^[0-9]+\.[0-9]+'`

        #TODO: check if galera is enabled and stop if its the case

        main_splitter
        db_name=`get_db_name usr/local/pf/conf/pf.conf`
        upgrade_database $db_name
    fi
}

import_config() {
    main_splitter
    restore_config_files `pwd`

    main_splitter
    handle_network_change

    main_splitter
    handle_cluster_conf_restore `pwd`

    main_splitter
    restore_profile_templates

    main_splitter
    if [ "$do_restore_as_is" -eq 1 ]; then
        echo "--restore-as-is: same version, skipping configuration upgrade"
    else
        upgrade_imported_configuration
    fi

    main_splitter
    if [ "$do_adjust_db_conf" -eq 1 ]; then
        echo "Performing adjustments on the configuration"
        adjust_configuration
    else
	echo "Skipping adjustments on the configuration"
    fi

    main_splitter
    echo "Restoring certificates"
    restore_certificates
}


finalize_import() {
    main_splitter
    echo "Finalizing import"

    sub_splitter
    echo "Applying fixpermissions"
    /usr/local/pf/bin/pfcmd fixpermissions

    sub_splitter
    echo "Restarting packetfence-redis-cache"
    systemctl restart packetfence-redis-cache

    sub_splitter
    echo "Restarting packetfence-config"
    systemctl restart packetfence-config

    sub_splitter
    echo "Reloading configuration"
    configreload

    main_splitter
    if [ "$do_full_import" -eq 1 ]; then
        echo "Completed import of the database and the configuration! Complete any necessary adjustments and restart PacketFence"
    elif [ "$do_db_import" -eq 1 ]; then
        echo "Completed import of the database! Complete any necessary adjustments and restart PacketFence"
    elif [ "$do_config_import" -eq 1 ]; then
        echo "Completed import of the configuration! Complete any necessary adjustments and restart PacketFence"
    else
        echo "Completed import! Complete any necessary adjustments and restart PacketFence"
    fi

    # Done with everything, time to cleanup!
    systemctl cat monit > /dev/null 2>&1 && systemctl enable monit

    popd > /dev/null
}

help(){
    cat <<-EOF
$0 imports a PacketFence export

Usage: $0 -f /path/to/export.tgz [OPTION]...

Options:
 -f,--file                  Import a PacketFence export (mandatory)
 -h,--help                  Display this help
 --db                       Import only database from PacketFence export
 --conf                     Import only configuration from PacketFence export
 --skip-adjust-db-conf      Config import only: keep the backup's DB host/port instead of forcing localhost
 --restore-as-is            Reapply the backup exactly: same version (no upgrade), keep its DB host/port, no prompts
 --update-cluster-conf      Restore the export's cluster.conf and adjust it for this server (default: keep cluster.conf empty)

EOF
}

#############################################################################
### Handle args
#############################################################################
do_full_import=1
do_db_import=0
do_config_import=0
do_adjust_db_conf=1
do_restore_as_is=0
do_update_cluster_conf=0
mariabackup_installed=false
EXPORT_FILE=${EXPORT_FILE:-}

# Parse option
# TEMP=$(getopt -o f:h --long file:,help,db,conf \
    #      -n "$0" -- "$@") || (echo "getopt failed." && exit 1)
TEMP=$(getopt -o f:h --long file:,help,db,conf,skip-adjust-db-conf,restore-as-is,update-cluster-conf \
     -n "$0" -- "$@") || (echo "getopt failed." && exit 1)

# Note the quotes around `$TEMP': they are essential!
eval set -- "$TEMP"

while true ; do
    case "$1" in
        -f|--file)
            # first shift is mandatory to get file path
            shift
            EXPORT_FILE="$1" ; shift
            ;;
        -h|--help)
            help ; exit 0 ; shift
            ;;
        --db)
            do_db_import=1 ; do_full_import=0 ; shift
            ;;
        --conf)
            do_config_import=1 ; do_full_import=0 ; shift
            ;;
        --skip-adjust-db-conf)
            do_adjust_db_conf=0 ; shift
            ;;
        --restore-as-is)
            do_restore_as_is=1 ; shift
            ;;
        --update-cluster-conf)
            do_update_cluster_conf=1 ; shift
            ;;
        --)
            shift ; break
            ;;
        *)
            echo "Wrong usage !" ; help ; exit 1
            ;;
    esac
done

if [ -z "$EXPORT_FILE" ]; then
    echo "A path to a PacketFence export is mandatory"
    help
    exit 1
fi

if [ ! -f "$EXPORT_FILE" ]; then
    echo "$EXPORT_FILE is not a regular file"
    exit 1
fi

# --restore-as-is reapplies the backup verbatim, so it also keeps the backup's
# DB host/port (skips adjust_configuration) like --skip-adjust-db-conf does.
if [ "$do_restore_as_is" -eq 1 ]; then
    do_adjust_db_conf=0
fi

#############################################################################
### Import process
#############################################################################
prepare_import "$EXPORT_FILE"

case "$do_full_import" in
    1)    import_db ; import_config ;;
    0)    [ "$do_db_import" -eq 1 ] && import_db
          [ "$do_config_import" -eq 1 ] && import_config
	  ;;
    *)    echo "Unexpected result" ; exit 1
	  ;;
esac

finalize_import
