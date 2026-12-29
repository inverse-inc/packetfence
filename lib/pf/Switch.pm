package pf::Switch;

=head1 NAME

pf::Switch - Object oriented module to access SNMP enabled network switches

=head1 DESCRIPTION

The pf::Switch module implements an object oriented interface to access
SNMP enabled network switches. This module only contains some basic
functionnality and is meant to be subclassed.

=cut

use strict;
use warnings;

use Carp;
use Data::Dumper;
use Net::IP;
use Net::SNMP;
use pf::log;
use Try::Tiny;
use Switch;
use Template;
use pf::error qw(is_success);

our $VERSION = 2.10;

use pf::CHI;
use pf::constants;
use pf::constants::role qw($VOICE_ROLE $REGISTRATION_ROLE $REJECT_ROLE);
use pf::config qw(
    $ROLES_API_LEVEL
    $management_network
    %Config
    $WIRED_SNMP_TRAPS
    $VOIP
    $WIRED_802_1X
    $WIRED_MAC_AUTH
    $NO_VOIP
    %ConfigRoles
);
use Errno qw(EINTR);
use pf::file_paths qw(
    $control_dir
    $conf_dir
    $var_dir
);
use pf::dal;
use pf::locationlog;
use pf::node;
use pf::cluster;
# RADIUS constants (RADIUS:: namespace)
use pf::radius::constants;
use pf::roles::custom $ROLES_API_LEVEL;
# SNMP constants (several standard-based and vendor-based namespaces)
use pf::error::switch;
use pf::util;
use pf::util::radius qw(perform_disconnect perform_coa perform_rsso);
use List::MoreUtils qw(any all uniq);
use List::Util qw(first);
use Scalar::Util qw(looks_like_number);
use pf::StatsD;
use pf::util::statsd qw(called);
use Time::HiRes;
use pf::access_filter::radius;
use File::Spec::Functions;
use File::FcntlLock;
use JSON::MaybeXS;
use pf::constants::switch qw($DEFAULT_ACL_TEMPLATE $HOST_MODE_SINGLE_HOST $HOST_MODE_MULTI_AUTH);
use pf::factory::connector;
use pf::config::cluster qw($cluster_enabled);
use Cisco::AccessList::Parser;
use pf::SwitchSupports qw(
    -AccessListBasedEnforcement
    -Cdp
    -DownloadableListBasedEnforcement
    -ExternalPortal
    -FloatingDevice
    -Lldp
    -MABFloatingDevices
    -RadiusVoip
    -RoamingAccounting
    -RoleBasedEnforcement
    -SaveConfig
    -VPN
    -VPNRoleBasedEnforcement
    -WebFormRegistration
    -WiredDot1x
    -WiredMacAuth
    -WirelessDot1x
    -WirelessMacAuth
    -OutAcl
    -PushACLs
     RadiusDynamicVlanAssignment
);
use pf::api::queue_cluster;
use pf::util::wpa;
use File::Find;
use File::Copy::Recursive qw(dircopy);
use Digest::SHA qw(sha512_hex);
use CHI;
use pf::dal::switch_observability;
use pf::dal::switch_observability_acls;

our $cache_switch_observability =  CHI->new(driver => 'RawMemory', datastore => {});

our $OID_lldpLocPortId   = '1.0.8802.1.1.2.1.3.7.1.3'; # from LLDP-MIB
our $OID_lldpLocPortDesc = '1.0.8802.1.1.2.1.3.7.1.4'; # from LLDP-MIB

#
# %TRAP_NORMALIZERS
# A hash of cisco trap normalizers
# Use the following convention when adding a normalizer
# <nameOfTrapNotificationType>TrapNormalizer
#
our %TRAP_NORMALIZERS = (
    '.1.3.6.1.6.3.1.1.5.3' => 'linkDownTrapNormalizer',
    '.1.3.6.1.6.3.1.1.5.4' => 'linkUpTrapNormalizer',
    '.1.2.840.10036.1.6.0.2' => 'dot11DeauthenticateTrapNormalizer',
);

=head1 SUBROUTINES

=over

=cut

# inline capabilities
sub inlineCapabilities { return; }

sub vpnAttributes { return $FALSE; }

sub switchDriverId { 'none' }

sub new {
    my ($class, $argv) = @_;
    my $self = bless {
        '_error'                        => undef,
        '_id'                           => undef,
        '_switch_id'                    => undef,
        '_macSearchesMaxNb'             => undef,
        '_macSearchesSleepInterval'     => undef,
        '_mode'                         => undef,
        '_sessionRead'                  => undef,
        '_sessionWrite'                 => undef,
        '_sessionControllerWrite'       => undef,
        '_SNMPAuthPasswordRead'         => undef,
        '_SNMPAuthPasswordTrap'         => undef,
        '_SNMPAuthPasswordWrite'        => undef,
        '_SNMPAuthProtocolRead'         => undef,
        '_SNMPAuthProtocolTrap'         => undef,
        '_SNMPAuthProtocolWrite'        => undef,
        '_SNMPCommunityRead'            => undef,
        '_SNMPCommunityTrap'            => undef,
        '_SNMPCommunityWrite'           => undef,
        '_SNMPEngineID'                 => undef,
        '_SNMPPrivPasswordRead'         => undef,
        '_SNMPPrivPasswordTrap'         => undef,
        '_SNMPPrivPasswordWrite'        => undef,
        '_SNMPPrivProtocolRead'         => undef,
        '_SNMPPrivProtocolTrap'         => undef,
        '_SNMPPrivProtocolWrite'        => undef,
        '_SNMPUserNameRead'             => undef,
        '_SNMPUserNameTrap'             => undef,
        '_SNMPUserNameWrite'            => undef,
        '_SNMPVersion'                  => 1,
        '_SNMPVersionTrap'              => 1,
        '_SNMPUseConnector'             => 'disabled',
        '_cliEnablePwd'                 => undef,
        '_cliPwd'                       => undef,
        '_cliUser'                      => undef,
        '_cliTransport'                 => undef,
        '_wsPwd'                        => undef,
        '_wsUser'                       => undef,
        '_wsPath'                       => undef,
        '_wsTransport'                  => undef,
        '_wsVerifyCertificate'          => 'disabled',
        '_radiusSecret'                 => undef,
        '_controllerIp'                 => undef,
        '_controllerPort'               => undef,
        '_disconnectPort'               => undef,
        '_coaPort'                      => undef,
        '_uplink'                       => undef,
        '_vlans'                        => undef,
        '_ExternalPortalEnforcement'    => 'disabled',
        '_VoIPEnabled'                  => undef,
        '_VoIPFullAuthorization'        => 'disabled',
        '_host_mode'                    => $HOST_MODE_SINGLE_HOST,
        '_roles'                        => undef,
        '_inlineTrigger'                => undef,
        '_deauthMethod'                 => undef,
        '_useCoA'                       => 'enabled',
        '_radiusDeauthUseConnector'     => 'disabled',
        '_switchIp'                     => undef,
        '_ip'                           => undef,
        '_switchMac'                    => undef,
        '_VlanMap'                      => 'enabled',
        '_RoleMap'                      => 'enabled',
        '_UrlMap'                       => 'enabled',
        '_VpnMap'                       => 'enabled',
        '_NetworkMap'                   => 'enabled',
        '_NetworkFromMap'               => 'disabled',
        '_InterfaceMap'                 => 'enabled',
        '_UsePushACLs'                  => 'disabled',
        '_UseDownloadableACLs'          => 'disabled',
        '_DownloadableACLsLimit'        => 0,
        '_ACLsLimit'                    => 0,
        '_ACLsType'                     => undef,
        '_networks'                     => undef,
        '_networks_from'                => undef,
        '_interfaces'                   => undef,
        '_useSNMP'                      => 'enabled',
        map { "_".$_ => $argv->{$_} } keys %$argv,
    }, $class;
    return $self;
}

=item isUpLink - determine is a given ifIndex is connected to another switch

=cut

sub isUpLink {
    my ( $self, $ifIndex ) = @_;
    return (   ( defined( $self->{_uplink} ) )
            && ( grep( { $_ == $ifIndex } @{ $self->{_uplink} } ) == 1 ) );
}

=item connectRead - establish read connection to switch

=cut

sub connectRead {
    my $self   = shift;
    my $logger = $self->logger;
    if (isdisabled($self->{_useSNMP})) {
        return 0;
    }

    if ( defined( $self->{_sessionRead} ) ) {
        return 1;
    }

    my $host = $self->{_ip};
    my $port = 161;

    my $connect_ip = $host;
    my $connect_port = $port;

    if(isenabled($self->{_SNMPUseConnector})) {
        my $connector_conn = pf::factory::connector->for_ip($host)->dynreverse("$host:$port/udp");
        $connect_ip = $connector_conn->{host};
        $connect_port = $connector_conn->{port};
    }

    $logger->debug( "opening SNMP v"
            . $self->{_SNMPVersion}
            . " read connection to $self->{_id}" );
    if ( $self->{_SNMPVersion} eq '3' ) {
        ( $self->{_sessionRead}, $self->{_error} ) = Net::SNMP->session(
            -hostname     => $connect_ip,
            -port         => $connect_port,
            -version      => $self->{_SNMPVersion},
            -username     => $self->{_SNMPUserNameRead},
            -timeout      => 2,
            -retries      => 1,
            -authprotocol => $self->{_SNMPAuthProtocolRead},
            -authpassword => $self->{_SNMPAuthPasswordRead},
            -privprotocol => $self->{_SNMPPrivProtocolRead},
            -privpassword => $self->{_SNMPPrivPasswordRead},
            -maxmsgsize => 4096
        );
    } else {
        ( $self->{_sessionRead}, $self->{_error} ) = Net::SNMP->session(
            -hostname  => $connect_ip,
            -port      => $connect_port,
            -version   => $self->{_SNMPVersion},
            -timeout   => 2,
            -retries   => 1,
            -community => $self->{_SNMPCommunityRead},
            -maxmsgsize => 4096,
        );
    }
    if ( !defined( $self->{_sessionRead} ) ) {
        $logger->error( "error creating SNMP v"
                . $self->{_SNMPVersion}
                . " read connection to "
                . $self->{_id} . ": "
                . $self->{_error} );
        return 0;
    } else {
        my $oid_sysLocation = '1.3.6.1.2.1.1.6.0';
        $logger->trace("SNMP get_request for sysLocation: $oid_sysLocation");
        my $result = $self->cachedSNMPRequest([-varbindlist => [$oid_sysLocation]], {expires_in => '10m'});
        if ( !defined($result) ) {
            $logger->error( "error creating SNMP v"
                    . $self->{_SNMPVersion}
                    . " read connection to "
                    . $self->{_id} . ": "
                    . $self->{_sessionRead}->error() );
            $self->{_sessionRead} = undef;
            return 0;
        }
    }
    return 1;
}

=item cachedSNMPTable

Get a cached SNMP request using the default cache expiration

    $self->cachedSNMPTable([-base_oid => ['1.3.6.1.2.1.1.6.0']]);

Get a cached SNMP request using a provided expiration

    $self->cachedSNMPTable([-base_oid => ['1.3.6.1.2.1.1.6.0']], {expires_in => '10m'});

=cut

sub cachedSNMPTable {
    my ($self, $args, $options) = @_;
    my $session = $self->{_sessionRead};
    if(!defined $session) {
        $self->logger->error("Trying read to from a undefined session");
        return undef;
    }
    $options //= {};
    return $self->cache_distributed->compute($self->cachedSNMPTableKey($args), $options, sub {$self->{_sessionRead}->get_table(@$args)});
}

=item cachedSNMPTableKey

The key under which cachedSNMPTable stores a table in the distributed cache.

=cut

sub cachedSNMPTableKey {
    my ($self, $args) = @_;
    return $self->{'_id'} . "-" . encode_json($args);
}

=item refreshCachedSNMPTable

Walk an SNMP table and store it in the cache under the key cachedSNMPTable
uses, whatever the age of the cached entry. Returns true when the walk
succeeded.

    $self->refreshCachedSNMPTable([-baseoid => '1.3.6.1.2.1.2.2.1.2']);

=cut

sub refreshCachedSNMPTable {
    my ($self, $args, $options) = @_;
    return $FALSE if !$self->connectRead();
    my $result = $self->{_sessionRead}->get_table(@$args);
    if (!defined $result) {
        $self->logger->warn(
            "Unable to walk the SNMP table " . encode_json($args) . " of " . $self->{'_id'} . ": "
            . ($self->{_sessionRead}->error() || 'unknown error')
        );
        return $FALSE;
    }
    $self->cache_distributed->set($self->cachedSNMPTableKey($args), $result, $options // {});
    return $TRUE;
}

=item ifIndexCacheTables

The SNMP tables, as cachedSNMPTable arguments, that getIfIndexByNasPortId reads
to translate the NAS-Port-Id of a RADIUS request into an ifIndex. Empty by
default: the switch_cache_ifindex pfcron task has nothing to refresh on this
module. A module that walks ifDescr for it returns

    sub ifIndexCacheTables { return ([-baseoid => '1.3.6.1.2.1.2.2.1.2']) }

=cut

sub ifIndexCacheTables {
    return ();
}

=item hasCachedIfIndexTables

True when one of the L</ifIndexCacheTables> is in the cache, that is when the
switch has already translated a NAS-Port-Id.

=cut

sub hasCachedIfIndexTables {
    my ($self) = @_;
    my $cache = $self->cache_distributed;
    return (any { defined $cache->get($self->cachedSNMPTableKey($_)) } $self->ifIndexCacheTables) ? $TRUE : $FALSE;
}

=item refreshIfIndexCache

Refresh the L</ifIndexCacheTables>, so that a RADIUS request never waits for
the SNMP walk. Called by the switch_cache_ifindex pfcron task. Returns undef
when the module has nothing to refresh, true when every table was refreshed,
false otherwise.

=cut

sub refreshIfIndexCache {
    my ($self) = @_;
    my @tables = $self->ifIndexCacheTables;
    return undef if !@tables;
    my $ok = $TRUE;
    foreach my $args (@tables) {
        $ok = $FALSE if !$self->refreshCachedSNMPTable($args);
    }
    return $ok;
}

=item cachedSNMPRequest

Get a cached SNMP request using the default cache expiration

    $self->cachedSNMPRequest([-varbindlist => ['1.3.6.1.2.1.1.6.0']]);

Get a cached SNMP request using a provided expiration

    $self->cachedSNMPRequest([-varbindlist => ['1.3.6.1.2.1.1.6.0']], {expires_in => '10m'});

=cut

sub cachedSNMPRequest {
    my ($self, $args, $options) = @_;
    my $session = $self->{_sessionRead};
    if(!defined $session) {
        $self->logger->error("Trying read to from a undefined session");
        return undef;
    }
    $options //= {};
    return $self->cache_distributed->compute($self->{'_id'} . "-"  . encode_json($args), $options, sub {$self->{_sessionRead}->get_request(@$args)});
}

=item disconnectRead - closing read connection to switch

=cut

sub disconnectRead {
    my $self   = shift;
    my $logger = $self->logger;
    if ( defined( $self->{_sessionRead} ) ) {
        $logger->debug( "closing SNMP v" . $self->{_SNMPVersion} . " read connection to $self->{_id}" );
        $self->{_sessionRead}->close;
        $self->{_sessionRead} = undef;
    }

    return 1;
}

=item connectWriteTo

Establishes an SNMP Write connection to a given IP and installs the session object into this object's sessionKey.
It performs a write test to make sure that the write actually works.

=cut

sub connectWriteTo {
    my ($self, $ip, $sessionKey,$port) = @_;
    my $logger = $self->logger;
    if (isdisabled($self->{_useSNMP})) {
        return 0;
    }

    # if connection already exists, no need to connect again
    return 1 if ( defined( $self->{$sessionKey} ) );
    $port ||= 161;

    my $connect_ip = $ip;
    my $connect_port = $port;

    if(isenabled($self->{_SNMPUseConnector})) {
        my $connector_conn = pf::factory::connector->for_ip($ip)->dynreverse("$ip:$port/udp");
        $connect_ip = $connector_conn->{host};
        $connect_port = $connector_conn->{port};
    }

    $logger->debug( "opening SNMP v" . $self->{_SNMPVersion} . " write connection to $ip" );
    if ( $self->{_SNMPVersion} eq '3' ) {
        ( $self->{$sessionKey}, $self->{_error} ) = Net::SNMP->session(
            -hostname     => $connect_ip,
            -port         => $connect_port,
            -version      => $self->{_SNMPVersion},
            -timeout      => 2,
            -retries      => 1,
            -username     => $self->{_SNMPUserNameWrite},
            -authprotocol => $self->{_SNMPAuthProtocolWrite},
            -authpassword => $self->{_SNMPAuthPasswordWrite},
            -privprotocol => $self->{_SNMPPrivProtocolWrite},
            -privpassword => $self->{_SNMPPrivPasswordWrite},
            -maxmsgsize => 4096,
        );
    } else {
        ( $self->{$sessionKey}, $self->{_error} ) = Net::SNMP->session(
            -hostname     => $connect_ip,
            -port         => $connect_port,
            -version   => $self->{_SNMPVersion},
            -timeout   => 2,
            -retries   => 1,
            -community => $self->{_SNMPCommunityWrite},
            -maxmsgsize => 4096,
        );
    }

    if ( !defined( $self->{$sessionKey} ) ) {

        $logger->error( "error creating SNMP v" . $self->{_SNMPVersion} . " write connection to $ip: $self->{_error}" );
        return 0;

    } else {
        my $oid_sysLocation = '1.3.6.1.2.1.1.6.0';
        $logger->trace("SNMP get_request for sysLocation: $oid_sysLocation");
        my $result = $self->{$sessionKey}->get_request( -varbindlist => [$oid_sysLocation] );
        if ( !defined($result) ) {
            $logger->error(
                "error creating SNMP v" . $self->{_SNMPVersion} . " write connection to $ip: "
                . $self->{$sessionKey}->error()
            );
            $self->{$sessionKey} = undef;
            return 0;
        } else {
            my $sysLocation = $result->{$oid_sysLocation} || '';
            $logger->trace(
                "SNMP set_request for sysLocation: $oid_sysLocation to $sysLocation"
            );
            $result = $self->{$sessionKey}->set_request(
                -varbindlist => [
                    "$oid_sysLocation", Net::SNMP::OCTET_STRING,
                    $sysLocation
                ]
            );
            if ( !defined($result) ) {
                $logger->error(
                    "error creating SNMP v" . $self->{_SNMPVersion} . " write connection to $ip: "
                    . $self->{$sessionKey}->error()
                    . " it looks like you specified a read-only community instead of a read-write one"
                );
                $self->{$sessionKey} = undef;
                return 0;
            }
        }
    }
    return 1;
}

=item connectWrite

Establishes a default SNMP Write connection to the network device.
Uses connectWriteTo with IP from configuration internally.

=cut

sub connectWrite {
    my $self   = shift;
    return $self->connectWriteTo( $self->{_ip}, '_sessionWrite');
}

=item connectWriteToController

Establishes an SNMP write connection to the controller of the network device as defined in controllerIp.

=cut

sub connectWriteToController {
    my $self   = shift;
    return $self->connectWriteTo($self->{_controllerIp}, '_sessionControllerWrite',$self->{_disconnectPort});
}

=item disconnectWriteTo

Closes an SNMP Write connection. Requires sessionKey stored in object (as when calling connectWriteTo).

=cut

sub disconnectWriteTo {
    my ($self, $sessionKey) = @_;
    my $logger = $self->logger;

    return 1 if ( !defined( $self->{$sessionKey} ) );

    $logger->debug(
        "closing SNMP v" . $self->{_SNMPVersion} . " write connection to " . $self->{$sessionKey}->hostname()
    );

    $self->{$sessionKey}->close();
    $self->{$sessionKey} = undef;
    return 1;
}

=item disconnectWrite

Closes the default SNMP connection to the network device's IP.

=cut

sub disconnectWrite {
    my $self = shift;

    return $self->disconnectWriteTo('_sessionWrite');
}

=item disconnectWriteToController

Closes the SNMP connection to the network device's controller.

=cut

sub disconnectWriteToController {
    my $self = shift;

    return $self->disconnectWriteTo('_sessionControllerWrite');
}

=item setVlan

Set a port to a VLAN validating some rules first then calling the switch's _setVlan.

=cut

sub setVlan {
    my ($self, $ifIndex, $newVlan, $switch_locker_ref, $presentPCMac) = @_;
    my $logger = $self->logger;

    if ( !$self->isProductionMode() ) {
        $logger->warn(
            "Should set ifIndex $ifIndex to VLAN $newVlan but the switch is not in production -> Do nothing"
        );
        return 1;
    }

    my $vlan = $self->getVlan($ifIndex);
    my $registrationVlan = $self->getVlanByName($REGISTRATION_ROLE);

    if ( !defined($presentPCMac) ) {
        my @macArray = $self->_getMacAtIfIndex( $ifIndex, $vlan );
        if ( scalar(@macArray) == 1 ) {
            $presentPCMac = $macArray[0];
        }
    }

    #handle some exceptions

    # VLAN -1 handling
    # TODO at some point we should create a new blackhole / blacklist API
    # it would take advantage of per-switch features
    if ( $newVlan eq "-1") {
        $logger->warn("VLAN -1 is not supported in SNMP-Traps mode. Returning the switch's registration VLAN.");
        $newVlan = $registrationVlan;
    }

    # VLAN are not defined on the switch
    if ( !$self->isDefinedVlan($newVlan) ) {
        if ( $newVlan eq $registrationVlan ) {
            $logger->warn(
                "Registration VLAN " . $registrationVlan
                . " is not defined on switch " . $self->{_id}
                . " -> Do nothing"
            );
            return 1;
        }
        $logger->warn(
            "new VLAN $newVlan is not defined on switch " . $self->{_id}
            . " -> replacing VLAN $newVlan with Registration VLAN "
            . $registrationVlan
        );
        $newVlan = $registrationVlan;
        if ( !$self->isDefinedVlan($newVlan) ) {
            $logger->warn(
                "Registration VLAN " . $registrationVlan
                . " is also not defined on switch " . $self->{_id}
                . " -> Do nothing"
            );
            return 1;
        }
    }

    #closes old locationlog entries and create a new one if required
    $self->synchronize_locationlog($ifIndex, $newVlan, $presentPCMac, $NO_VOIP, $WIRED_SNMP_TRAPS);

    if ( $vlan == $newVlan ) {
        $logger->info(
            "Should set " . $self->{_id} . " ifIndex $ifIndex to VLAN $newVlan "
            . "but it is already in this VLAN -> Do nothing"
        );
        return 1;
    }

    #and finally set the VLAN
    $logger->info("setting VLAN at " . $self->{_id} . " ifIndex $ifIndex from $vlan to $newVlan");
    return $self->_setVlan( $ifIndex, $newVlan, $vlan, $switch_locker_ref );
}

=item setVlanWithName - set the ifIndex VLAN to the VLAN name in the switch instead of vlan number

TODO: not implemented, currently only a nameholder

=cut

sub setVlanWithName {
    my ($self) = @_;
    my $logger = $self->logger;
    $logger->warn("not implemented!");
    return;
}

=item _setVlanByOnlyModifyingPvid

=cut

sub _setVlanByOnlyModifyingPvid {
    my ( $self, $ifIndex, $newVlan, $oldVlan, $switch_locker_ref ) = @_;
    my $logger = $self->logger;
    if ( !$self->connectRead() ) {
        return 0;
    }
    my $OID_dot1qPvid = '1.3.6.1.2.1.17.7.1.4.5.1.1';    # Q-BRIDGE-MIB
    my $result;

    if ( !$self->connectWrite() ) {
        return 0;
    }

    my $dot1dBasePort = $self->getDot1dBasePortForThisIfIndex($ifIndex);

    $logger->trace("SNMP set_request for Pvid for new VLAN");
    $result
        = $self->{_sessionWrite}->set_request( -varbindlist =>
            [ "$OID_dot1qPvid.$dot1dBasePort", Net::SNMP::GAUGE32, $newVlan ]
        );
    if ( !defined($result) ) {
        $logger->error(
            "error setting Pvid: " . $self->{_sessionWrite}->error );
    }
    return ( defined($result) );
}

=item getRoleByName

Get the switch-specific role of a given global role in switches.conf

=cut

sub getRoleByName {
    my ($self, $roleName) = @_;
    my $logger = $self->logger;

    # Check if RoleEnabled parameter exists and is disabled for this role
    my $enabled_param = '_' . $roleName . 'RoleEnabled';
    if (exists $self->{$enabled_param} && isdisabled($self->{$enabled_param})) {
        $logger->debug("Role mapping for role $roleName is disabled");
        return;
    }

    if (!defined($self->{'_roles'}) || !defined($self->{'_roles'}{$roleName})) {
        my $parent = _parentRoleForRole($roleName);
        if (defined $parent && length($parent)) {
            return $self->getRoleByName($parent);
        }
        # VLAN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${roleName}Role found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    # return if found
    return $self->{'_roles'}->{$roleName} if (defined($self->{'_roles'}->{$roleName}));

    # otherwise log and return undef
    $logger->trace("(".$self->{_id}.") No parameter ${roleName}Role found in conf/switches.conf");
    return;
}

sub _parentRoleForRole {
    my ($name) = @_;
    if (!exists $ConfigRoles{$name}) {
        return undef;
    }

    my $role = $ConfigRoles{$name};
    if (isdisabled($role->{inherit_role} // 'disabled')) {
        return undef;
    }

    return $role->{parent_id};
}

=item getVlanByName - get the VLAN number of a given name in switches.conf

Input: VLAN name (as in switches.conf)

=cut

sub getVlanByName {
    my ($self, $vlanName) = @_;
    my $logger = $self->logger;

    # Check if VlanEnabled parameter exists and is disabled for this role
    my $enabled_param = $vlanName . 'VlanEnabled';
    if (exists $self->{$enabled_param} && defined $self->{$enabled_param} && $self->{$enabled_param} eq 'disabled') {
        $logger->debug("VLAN mapping for role $vlanName is disabled");
        return;
    }

    if (!defined($self->{'_vlans'}) || !defined($self->{'_vlans'}{$vlanName})) {
        my $parent = _parentRoleForVlan($vlanName);
        if (defined $parent && length($parent)) {
            return $self->getVlanByName($parent);
        }
        # VLAN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${vlanName}Vlan found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    if ($vlanName eq "inline" && length($self->{'_vlans'}{$vlanName}) == 0) {
        # VLAN empty, return 0 for Inline
        $logger->trace("No parameter ${vlanName}Vlan found in conf/switches.conf for the switch " . $self->{_id} .
                      ". Please ignore if your intentions were to use the native VLAN");
        return 0;
    }

    if (length $self->{'_vlans'}{$vlanName} < 1 ) {
        my $parent = _parentRoleForVlan($vlanName);
        if (defined $parent && length($parent)) {
            return $self->getVlanByName($parent);
        }
        # is not resolved to a valid VLAN identifier
        $logger->warn("VLAN $vlanName is not properly configured in switches.conf for the switch " . $self->{_id} .
                      ", not a VLAN identifier");
        $pf::StatsD::statsd->increment(called() . ".error" );
        return;
    }
    return $self->{'_vlans'}->{$vlanName};
}

sub _parentRoleForVlan {
    my ($name) = @_;
    if (!exists $ConfigRoles{$name}) {
        return undef;
    }

    my $role = $ConfigRoles{$name};
    if (isdisabled($role->{inherit_vlan} // 'disabled')) {
        return undef;
    }

    return $role->{parent_id};
}

sub getAccessListByName {
    my ($self, $access_list_name, $mac, $port, $args) = @_;
    my ($type, $acls) = $self->accessListForRequest($access_list_name, $mac, $args);
    return if !defined $type;
    # The switch_observability_acls row is no longer written here: what a module
    # does with the ACLs it gets back (encode them into the reply, drop them, or
    # mangle them for the platform) is invisible at this point, so recording the
    # computed text here reported enforcement that never reached the wire (e.g.
    # Dell::N1500 sends no ACL attribute, Aruba AOS 16.x sends malformed rules).
    # The row is now recorded from the assembled RADIUS reply instead, in
    # L</recordReplyObservabilityAcls> (called once from pf::radius).
    return $acls;
}

=item accessListForRequest

The access list of a RADIUS request, from L</_getAccessListByName>, computed once
per request: the reply decides whether the access list replaces the pushed role
(L</replyAccessListReplacesRole>) before the module sends it, and both get the
same answer from the node of the request (its node_info) instead of a second
parse, translation and node lookup. Without the arguments of a request, it is
computed on each call from node_view.

=cut

sub accessListForRequest {
    my ($self, $access_list_name, $mac, $args) = @_;
    return $self->_getAccessListByName($access_list_name, $mac) if ref($args) ne 'HASH';
    my $key = join("\0", map { defined($_) ? $_ : '' } $self->{_id}, $access_list_name, $mac);
    my $cache = $args->{'_access_list_cache'} ||= {};
    $cache->{$key} ||= [ $self->_getAccessListByName($access_list_name, $mac, $args->{'node_info'}) ];
    return @{$cache->{$key}};
}

sub _getAccessListByName {
    my ($self, $access_list_name, $mac, $node) = @_;
    my $logger = $self->logger;
    
    # Check if AccessListEnabled parameter exists and is disabled for this role
    my $enabled_param = '_' . $access_list_name . 'AccessListEnabled';
    if (exists $self->{$enabled_param} && isdisabled($self->{$enabled_param})) {
        $logger->debug("AccessList mapping for role $access_list_name is disabled");
        return;
    }
    
    # The bypass ACLs of the node are written in Cisco syntax like the ACLs of
    # a role: run them through acl_chewer too, so they are translated for the
    # switch like the role ACLs
    $node = node_view($mac) if !defined $node;
    if (defined(my $acls = $self->nodeBypassAcls($node))) {
        # The label only names the ACLs in the logs of the translation
        return "asset", $self->acl_chewer($acls, "$access_list_name (bypass ACLs of $mac)");
    }

    # The access lists of the switch entry are sent as the administrator wrote
    # them, in the syntax of the switch: they do not go through acl_chewer
    if (defined($self->{'_access_lists'}->{$access_list_name})) {
        $logger->debug("Using ACL from the switch entry instead of the one defined in the role");
        return "role", $self->{'_access_lists'}->{$access_list_name};
    }

    # With Push ACLs the ACLs of a role are in the switch configuration (see
    # getRoleAccessListByName): the reply only names the role. The bypass ACLs
    # and the access lists of the switch entry above are not pushed, which is
    # why they are still sent. A reply that cannot name the role (Role Map
    # disabled) carries the ACLs of the role instead: dropping both would leave
    # the device unrestricted
    return undef, undef if $self->replyNamesPushedRole;
    return undef, undef if !exists $ConfigRoles{$access_list_name};
    my $role = $ConfigRoles{$access_list_name};
    # Skip role ACLs if the toggle is disabled
    if (exists $role->{acls_enabled} && !isenabled($role->{acls_enabled})) {
        return undef, undef;
    }
    my $acls = $role->{acls} // [];

    # Change to a check for FB ACL enabled
    my $fb_acl = [];
    if( isenabled($role->{fingerbank_dynamic_access_list})) {
        $fb_acl = $self->fingerbank_dynamic_acl($mac);
    }

    return "role", $self->acl_chewer(join("\n", @$acls, @$fb_acl), $access_list_name) if @$acls || @$fb_acl;

    # No ACLs on this role — walk up to parent_id if defined
    my $parent_id = $role->{parent_id};
    if (defined $parent_id && length $parent_id) {
        return $self->_getAccessListByName($parent_id, $mac, $node);
    }

    # otherwise log and return undef
    $logger->trace("No parameter ${access_list_name}AccessList found in conf/switches.conf for the switch " . $self->{_id});
    return undef, undef;
}

sub getRoleAccessListByName {
    my ($self, $access_list_name) = @_;
    # Only the Push ACLs path (generateAnsibleConfiguration) reads the role ACLs
    # here: tell acl_chewer to format them for the switch configuration.
    local $self->{_aclsForPush} = 1;
    my $acls = $self->_getRoleAccessListByName($access_list_name);
    if (defined $acls) {
        my $status = pf::dal::switch_observability_acls->remove_items(
            -where => {
                switch_id => $self->{_id},
                role_id => $access_list_name,
                mac => "",
            }
        );
        my $dal = pf::dal::switch_observability_acls->new({
            switch_id => $self->{_id},
            mac => "",
            port => undef,
            role_id => $access_list_name,
            acl_type => 'role',
            acls => $self->observabilityAcls($acls),
            enforcement_timestamp => \"NOW()",
        });
        $dal->upsert();
    }

    return $acls;
}

=item observabilityAcls

The ACLs as stored in switch_observability_acls: the text a chewer returns,
or the JSON of the structure a chewer builds for the push (Aruba Mobility
Master), which the table cannot take as is.

=cut

sub observabilityAcls {
    my ($self, $acls) = @_;
    return ref($acls) ? encode_json($acls) : $acls;
}

=item observabilityReplyAclAttributes

The RADIUS reply attributes that carry actual ACL content (rules or a
downloadable-ACL reference), as opposed to a role name. Each switch only
populates the ones of its own platform, so the base list is the union of all
of them and a module rarely needs to override it.

C<Filter-Id> is deliberately absent: almost every module uses it to carry the
role name (returnRoleAttribute), which is role-based enforcement tracked
elsewhere, not an ACL.

=cut

sub observabilityReplyAclAttributes {
    return qw(
        Aruba-NAS-Filter-Rule
        NAS-Filter-Rule
        HP-NAS-Filter-Rule
        Juniper-Switching-Filter
        HW-Data-Filter
    );
}

=item observabilityAclsFromReply

The ACL lines actually present in an assembled Access-Accept, in the order they
appear. It reads the per-platform attributes of L</observabilityReplyAclAttributes>
and, from C<Cisco-AVPair>, keeps only the entries that are ACL rules
(C<ip:inacl#>, C<ip:outacl#>, C<in#>, C<out#>) or a downloadable-ACL reference
(C<ACS:CiscoSecure-Defined-ACL=>, C<subscriber:service-name=>), ignoring the
other AV pairs (C<shell:priv-lvl>, C<device-traffic-class>, ...).

Takes the reply as a hash ref. Returns the list of ACL strings (possibly empty).

=cut

sub observabilityAclsFromReply {
    my ($self, $reply) = @_;
    return () if ref($reply) ne 'HASH';

    my @acls;
    for my $attr ($self->observabilityReplyAclAttributes) {
        next if !exists $reply->{$attr};
        my $v = $reply->{$attr};
        push @acls, grep { defined && $_ ne '' } (ref($v) eq 'ARRAY' ? @$v : $v);
    }

    if (exists $reply->{'Cisco-AVPair'}) {
        my $v = $reply->{'Cisco-AVPair'};
        for my $pair (ref($v) eq 'ARRAY' ? @$v : $v) {
            next if !defined $pair || $pair eq '';
            push @acls, $pair
                if $pair =~ /^(?:ip:in|ip:out|in|out)acl#/
                || $pair =~ /^(?:in|out)#/
                || $pair =~ /^ACS:CiscoSecure-Defined-ACL=/
                || $pair =~ /^subscriber:service-name=/;
        }
    }

    return @acls;
}

=item observabilityAclsRecord

What L</recordReplyObservabilityAcls> records for an Access-Accept: a hash ref
(role_id, acl_type, acls) for the row of the device, or undef when the device
must have no row.

The ACLs are the ones of the reply (L</observabilityAclsFromReply>), not the
role ACLs PacketFence computed. A row with empty acls means the switch was
expected to get an access list and the reply carried none, which is itself the
signal an operator needs (e.g. a platform whose encoder produced nothing).

There is no row when the reply cannot carry an access list (the switch does
not support it or has the Access List Map disabled), when the request has no
role, and with Push ACLs when the reply carries none: the ACLs of the role are
then in the switch configuration and recorded, per role, when it is generated
(L</getRoleAccessListByName>). With Push ACLs, a reply that carries the bypass
ACLs of the node or the access list of the switch entry is recorded like
without Push ACLs.

=cut

sub observabilityAclsRecord {
    my ($self, $args, $reply) = @_;
    return undef if !isenabled($self->{_AccessListMap}) || !$self->supportsAccessListBasedEnforcement;

    my $role_id = $args->{'user_role'};
    return undef if !defined $role_id || $role_id eq '';

    my @acls = $self->observabilityAclsFromReply($reply);
    return undef if !@acls && $self->usePushACLs;

    my $acl_type = (grep { /^ACS:CiscoSecure-Defined-ACL=|^subscriber:service-name=/ } @acls)
        ? 'downloadable' : 'radius';
    return { role_id => $role_id, acl_type => $acl_type, acls => join("\n", @acls) };
}

=item recordReplyObservabilityAcls

Record, in switch_observability_acls, the ACLs that actually reached the switch
for a RADIUS request (see L</observabilityAclsRecord>). Called once per reply
from pf::radius.

Every Access-Accept replaces the rows of the device, on every switch: the row of
a previous role, of a previous switch, or of an access list the switch no longer
gets, never outlives the reply that removed it.

C<$reply_array> is the C<[$status, %reply]> array ref returned by
returnRadiusAccessAccept.

=cut

sub recordReplyObservabilityAcls {
    my ($self, $args, $reply_array) = @_;
    return if ref($reply_array) ne 'ARRAY' || !@$reply_array;

    my ($status, %reply) = @$reply_array;
    return if $status != $RADIUS::RLM_MODULE_OK;

    my $mac = $args->{'mac'};
    return if !defined $mac || $mac eq '';

    # A device holds a single active role and is enforced by one switch at a
    # time: drop its rows on every switch before recording the current one, so
    # a device that moved is no longer reported on the previous switch. The
    # role rows of the Push ACLs have an empty MAC and are never matched here.
    pf::dal::switch_observability_acls->remove_items(
        -where => { mac => $mac },
    );

    my $record = $self->observabilityAclsRecord($args, \%reply) // return;
    my $dal = pf::dal::switch_observability_acls->new({
        switch_id => $self->{_id},
        mac => $mac,
        port => (defined $args->{'ifIndex'} && $args->{'ifIndex'} ne '') ? $args->{'ifIndex'} : undef,
        %$record,
        enforcement_timestamp => \"NOW()",
    });
    $dal->upsert();
    return;
}

=item nodeBypassAcls

The bypass ACLs of a node (its node_view, or the node_info of a RADIUS
request, a pf::dal::node object), or undef when it has none.

=cut

sub nodeBypassAcls {
    my ($self, $node) = @_;
    # node_info is a blessed hash (pf::dal::node), node_view a plain one
    my $acls = (defined $node && (Scalar::Util::reftype($node) // '') eq 'HASH') ? $node->{'bypass_acls'} : undef;
    return undef if !defined $acls || $acls !~ /\S/;
    chomp($acls);
    return $acls;
}

=item aclsInRadiusReply

Whether the reply to this request carries the access list of the role: the
default returnRadiusAccessAccept never adds it, and neither do the modules
that only push the ACLs to the switch configuration. A module whose reply adds
it answers yes under the same condition as the code that adds it, so the
pushed role is never dropped for an access list the reply does not carry.

=cut

sub aclsInRadiusReply {
    my ($self, $args) = @_;
    return 0;
}

=item accessListMapEnabled

Whether the Access List Map is enabled on a switch type that reads it: the
condition under which a module adds the access list of the role to its reply.

=cut

sub accessListMapEnabled {
    my ($self) = @_;
    return (isenabled($self->{_AccessListMap}) && $self->supportsAccessListBasedEnforcement) ? 1 : 0;
}

=item replyNamesPushedRole

With Push ACLs, whether a reply of this switch can name the pushed role, which
applies the ACLs pushed under its name: the Role Map is enabled and the switch
type supports roles. Otherwise the reply carries the ACLs of the role like
without Push ACLs.

=cut

sub replyNamesPushedRole {
    my ($self) = @_;
    return ($self->usePushACLs && isenabled($self->{_RoleMap}) && $self->supportsRoleBasedEnforcement) ? 1 : 0;
}

=item replyAccessListReplacesRole

With Push ACLs, whether the reply to this request carries an access list that
replaces the pushed ACLs of the role: the access list of the switch entry or
the bypass ACLs of the node, when the module adds it to this reply
(L</aclsInRadiusReply>) and it translates to something to send. A role the
switch entry maps is still sent next to them, like without Push ACLs. A reply
that cannot name the pushed role has no role to replace. A reply that cannot
carry the access list keeps naming the pushed role: the bypass ACLs of a node
are per device and cannot be pushed, so they are not supported there.

=cut

sub replyAccessListReplacesRole {
    my ($self, $args) = @_;
    return 0 if !$self->replyNamesPushedRole || !$self->aclsInRadiusReply($args);
    # With Push ACLs, _getAccessListByName only returns the access list of the
    # switch entry or the bypass ACLs of the node
    my ($type, $acls) = $self->accessListForRequest($args->{'user_role'}, $args->{'mac'}, $args);
    return (defined $acls && $acls ne '') ? 1 : 0;
}

=item aclsForPush

True when acl_chewer formats the role ACLs for the switch configuration
(Push ACLs, through getRoleAccessListByName) rather than for a RADIUS reply.

=cut

sub aclsForPush {
    my ($self) = @_;
    return ($self->usePushACLs && $self->{_aclsForPush}) ? 1 : 0;
}

sub _getRoleAccessListByName {
    my ($self, $access_list_name) = @_;
    my $logger = $self->logger;

    # Check if AccessListEnabled parameter exists and is disabled for this role
    my $enabled_param = '_' . $access_list_name . 'AccessListEnabled';
    if (exists $self->{$enabled_param} && isdisabled($self->{$enabled_param})) {
        $logger->debug("AccessList mapping for role $access_list_name is disabled");
        return;
    }

    return if !exists $ConfigRoles{$access_list_name};
    my $role = $ConfigRoles{$access_list_name};
    # Skip role ACLs if the toggle is disabled
    if (exists $role->{acls_enabled} && !isenabled($role->{acls_enabled})) {
        return;
    }
    my $acls = $role->{acls} // [];


    return $self->acl_chewer(join("\n", @$acls ), $access_list_name) if @$acls;

    # No ACLs on this role — walk up to parent_id if defined
    my $parent_id = $role->{parent_id};
    if (defined $parent_id && length $parent_id) {
        return $self->_getRoleAccessListByName($parent_id);
    }

    # otherwise log and return undef
    $logger->trace("No parameter ${access_list_name}AccessList found in conf/switches.conf for the switch " . $self->{_id});
    return;
}

=item getUrlByName

Get the switch-specific url of a given global role in switches.conf

=cut

sub getUrlByName {
    my ($self, $roleName) = @_;
    my $logger = $self->logger;

    # Check if UrlEnabled parameter exists and is disabled for this role
    my $enabled_param = '_' . $roleName . 'UrlEnabled';
    if (exists $self->{$enabled_param} && isdisabled($self->{$enabled_param})) {
        $logger->debug("URL mapping for role $roleName is disabled");
        return;
    }

    if (!defined($self->{'_urls'}) || !defined($self->{'_urls'}{$roleName})) {
        my $parent = _parentRoleForWebAuthUrl($roleName);
        if (defined $parent && length($parent)) {
            return $self->getUrlByName($parent);
        }
        # VLAN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${roleName}Url found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    # return if found
    return $self->{'_urls'}->{$roleName} if (defined($self->{'_urls'}->{$roleName}));

    # otherwise log and return undef
    $logger->trace("(".$self->{_id}.") No parameter ${roleName}Url found in conf/switches.conf");
    return;
}

sub _parentRoleForWebAuthUrl {
    my ($name) = @_;
    if (!exists $ConfigRoles{$name}) {
        return undef;
    }

    my $role = $ConfigRoles{$name};
    if (isdisabled($role->{inherit_web_auth_url} // 'disabled')) {
        return undef;
    }

    return $role->{parent_id};
}

=item getVpnByName

Get the switch-specific role of a given global Vpn role in switches.conf

=cut

sub getVpnByName {
    my ($self, $roleName) = @_;
    my $logger = $self->logger;

    # Check if VpnEnabled parameter exists and is disabled for this role
    my $enabled_param = '_' . $roleName . 'VpnEnabled';
    if (exists $self->{$enabled_param} && isdisabled($self->{$enabled_param})) {
        $logger->debug("VPN mapping for role $roleName is disabled");
        return;
    }

    if (!defined($self->{'_vpn'}) || !defined($self->{'_vpn'}{$roleName})) {
        my $parent = _parentRoleForVpn($roleName);
        if (defined $parent && length($parent)) {
            return $self->getVpnByName($parent);
        }
        # VPN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${roleName}Vpn found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    # return if found
    return $self->{'_vpn'}->{$roleName} if (defined($self->{'_vpn'}->{$roleName}));

    # otherwise log and return undef
    $logger->trace("(".$self->{_id}.") No parameter ${roleName}Vpn found in conf/switches.conf");
    return;
}

sub _parentRoleForVpn {
    my ($name) = @_;
    # not yet supported
    return undef;
}

=item getNetworkByName

Get the switch-specific network names in role in switches.conf

=cut

sub getNetworkByName {
    my ($self, $roleName) = @_;
    my $logger = $self->logger;

    if (!defined($self->{'_networks'}) || !defined($self->{'_networks'}{$roleName})) {
        my $parent = _parentRoleForNetwork($roleName);
        if (defined $parent && length($parent)) {
            return $self->getNetworkByName($parent);
        }
        # VPN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${roleName}Network found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    # return if found
    return $self->{'_networks'}->{$roleName} if (defined($self->{'_networks'}->{$roleName}));

    # otherwise log and return undef
    $logger->trace("(".$self->{_id}.") No parameter ${roleName}Network found in conf/switches.conf");
    return;
}

sub _parentRoleForNetwork {
    my ($name) = @_;
    # not yet supported
    return undef;
}

=item getInterfaceByName

Get the switch-specific interface names in role in switches.conf

=cut

sub getInterfaceByName {
    my ($self, $roleName) = @_;
    my $logger = $self->logger;

    # Check if InterfaceEnabled parameter exists and is disabled for this role
    my $enabled_param = '_' . $roleName . 'InterfaceEnabled';
    if (exists $self->{$enabled_param} && isdisabled($self->{$enabled_param})) {
        $logger->debug("Interface mapping for role $roleName is disabled");
        return;
    }

    if (!defined($self->{'_interfaces'}) || !defined($self->{'_interfaces'}{$roleName})) {
        my $parent = _parentRoleForInterface($roleName);
        if (defined $parent && length($parent)) {
            return $self->getInterfaceByName($parent);
        }
        # VPN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${roleName}Interface found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    # return if found
    return $self->{'_interfaces'}->{$roleName} if (defined($self->{'_interfaces'}->{$roleName}));

    # otherwise log and return undef
    $logger->trace("(".$self->{_id}.") No parameter ${roleName}Interface found in conf/switches.conf");
    return;
}

sub _parentRoleForInterface {
    my ($name) = @_;
    # not yet supported
    return undef;
}

=item getNetworkFromByName

Get the switch-specific network from names in role in switches.conf

=cut

sub getNetworkFromByName {
    my ($self, $roleName) = @_;
    my $logger = $self->logger;


    if (!defined($self->{'_networks_from'}) || !defined($self->{'_networks_from'}{$roleName})) {
        my $parent = _parentRoleForNetworkFrom($roleName);
        if (defined $parent && length($parent)) {
            return $self->getNetworkFromByName($parent);
        }
        # VPN name doesn't exist
        $pf::StatsD::statsd->increment(called() . ".error" );
        $logger->warn("No parameter ${roleName}NetworkFrom found in conf/switches.conf for the switch " . $self->{_id});
        return undef;
    }

    # return if found
    return $self->{'_networks_from'}->{$roleName} if (defined($self->{'_networks_from'}->{$roleName}));

    # otherwise log and return undef
    $logger->trace("(".$self->{_id}.") No parameter ${roleName}NetworkFrom found in conf/switches.conf");
    return;
}

sub _parentRoleForNetworkFrom {
    my ($name) = @_;
    # not yet supported
    return undef;
}

=item setVlanByName - set the ifIndex VLAN to the VLAN identified by given name in switches.conf

Input: ifIndex, VLAN name (as in switches.conf), switch lock

=cut

sub setVlanByName {
    my ($self, $ifIndex, $vlanName, $switch_locker_ref) = @_;
    my $logger = $self->logger;

    if (!exists($self->{"_".$vlanName})) {
        # VLAN name doesn't exist
        $logger->warn("VLAN $vlanName is not a valid VLAN identifier (see switches.conf)");
        return;
    }

    if ($self->{"_".$vlanName} !~ /^\w+$/) {
        # is not resolved to a valid VLAN identifier
        $logger->warn("VLAN $vlanName is not properly configured in switches.conf, not a VLAN identifier");
        return;
    }
    return $self->setVlan($ifIndex, $self->{"_".$vlanName}, $switch_locker_ref);
}

=item getIfOperStatus - obtain the ifOperStatus of the specified switch port (1 indicated up, 2 indicates down)

=cut

sub getIfOperStatus {
    my ( $self, $ifIndex ) = @_;
    my $logger           = $self->logger;
    my $oid_ifOperStatus = '1.3.6.1.2.1.2.2.1.8';
    if ( !$self->connectRead() ) {
        return 0;
    }
    $logger->trace(
        "SNMP get_request for ifOperStatus: $oid_ifOperStatus.$ifIndex");
    my $result = $self->{_sessionRead}
        ->get_request( -varbindlist => ["$oid_ifOperStatus.$ifIndex"] );
    return $result->{"$oid_ifOperStatus.$ifIndex"};
}

=item getAlias - get the port description

=cut

sub getAlias {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;
    if ( !$self->connectRead() ) {
        return '';
    }
    my $OID_ifAlias = '1.3.6.1.2.1.31.1.1.1.18';
    $logger->trace("SNMP get_request for ifAlias: $OID_ifAlias.$ifIndex");
    my $result = $self->{_sessionRead}
        ->get_request( -varbindlist => ["$OID_ifAlias.$ifIndex"] );
    return $result->{"$OID_ifAlias.$ifIndex"};
}

=item getSwitchLocation - get the switch location string

=cut

sub getSwitchLocation {
    my ( $self ) = @_;
    my $logger = $self->logger;
    return if ( !$self->connectRead() );

    my $OID_sysLocation = '1.3.6.1.2.1.1.6.0';
    $logger->trace("SNMP get_request for sysLocation: $OID_sysLocation");
    my $result = $self->{_sessionRead}->get_request( -varbindlist => ["$OID_sysLocation"] );
    if ( !defined($result) ) {
        $logger->error("couldn't fetch sysLocation on $self->{_id}: " . $self->{_sessionWrite}->error());
        return;
    }
    if (!defined($result->{"$OID_sysLocation"})) {
        $logger->error("no result for sysLocation on $self->{_id}");
    }
    return $result->{"$OID_sysLocation"};
}

=item setAlias - set the port description

=cut

sub setAlias {
    my ( $self, $ifIndex, $alias ) = @_;
    my $logger = $self->logger;
    $logger->info( "setting "
            . $self->{_id}
            . " ifIndex $ifIndex ifAlias from "
            . $self->getAlias($ifIndex)
            . " to $alias" );
    if ( !$self->isProductionMode() ) {
        $logger->info(
            "not in production mode ... we won't change this port ifAlias");
        return 1;
    }
    if ( !$self->connectWrite() ) {
        return 0;
    }
    my $OID_ifAlias = '1.3.6.1.2.1.31.1.1.1.18';
    $logger->trace(
        "SNMP set_request for ifAlias: $OID_ifAlias.$ifIndex = $alias");
    my $result = $self->{_sessionWrite}->set_request( -varbindlist =>
            [ "$OID_ifAlias.$ifIndex", Net::SNMP::OCTET_STRING, $alias ] );
    return ( defined($result) );
}

=item getManagedIfIndexes - get the list of ifIndexes which are managed

=cut

sub getManagedIfIndexes {
    my $self   = shift;
    my $logger = $self->logger;
    my @managedIfIndexes;
    my @tmp_managedIfIndexes;
    my $ifTypeHashRef;
    my $ifOperStatusHashRef;
    my $vlanHashRef;
    my $OID_ifType       = '1.3.6.1.2.1.2.2.1.3';
    my $OID_ifOperStatus = '1.3.6.1.2.1.2.2.1.8';

    my @UpLinks = $self->getUpLinks();    # fetch the UpLink list
    if ( !$self->connectRead() ) {
        return @managedIfIndexes;
    }

    # fetch all ifType at once
    $logger->trace("SNMP get_request for ifType: $OID_ifType");
    my $result = $self->{_sessionRead}->get_table( -baseoid => $OID_ifType );
    foreach my $key ( keys %{$result} ) {
        $key =~ /^$OID_ifType\.(\d+)$/;
        $ifTypeHashRef->{$1} = $result->{$key};
    }

    # fetch all ifOperStatus at once
    $logger->trace("SNMP get_request for ifOperStatus: $OID_ifOperStatus");
    $result
        = $self->{_sessionRead}->get_table( -baseoid => $OID_ifOperStatus );
    foreach my $key ( keys %{$result} ) {
        $key =~ /^$OID_ifOperStatus\.(\d+)$/;
        $ifOperStatusHashRef->{$1} = $result->{$key};
    }

    foreach my $ifIndex ( keys %{$ifTypeHashRef} ) {

        # skip non ethernetCsmacd port type
        if ( $ifTypeHashRef->{$ifIndex} == $SNMP::ETHERNET_CSMACD ) {

            # skip UpLinks
            if ( grep( { $_ == $ifIndex } @UpLinks ) == 0 ) {
                my $ifOperStatus = $ifOperStatusHashRef->{$ifIndex};

                # skip ports with ifOperStatus not present
                if (   ( defined $ifOperStatus )
                    && ( $ifOperStatusHashRef->{$ifIndex} != $SNMP::NOT_PRESENT ) )
                {
                    push @tmp_managedIfIndexes, $ifIndex;
                } else {
                    $logger->debug(
                        "ifIndex $ifIndex excluded from managed ifIndexes since its ifOperstatus is 6 (notPresent)"
                    );
                }
            } else {
                $logger->debug(
                    "ifIndex $ifIndex excluded from managed ifIndexes since it's an uplink"
                );
            }
        } else {
            $logger->debug(
                "ifIndex $ifIndex excluded from managed ifIndexes since it's not an ethernetCsmacd port"
            );
        }
    }

    $vlanHashRef = $self->getAllVlans(@tmp_managedIfIndexes);
    foreach my $ifIndex (@tmp_managedIfIndexes) {
        my $portVlan = $vlanHashRef->{$ifIndex};
        if ( defined $portVlan ) {    # skip port with no VLAN

            if ( $self->isManagedVlan($portVlan))
            {                         # skip port in a non-managed VLAN
                push @managedIfIndexes, $ifIndex;
            } else {
                $logger->debug(
                    "ifIndex $ifIndex excluded from managed ifIndexes since it's not in a managed VLAN"
                );
            }
        } else {
            $logger->debug(
                "ifIndex $ifIndex excluded from managed ifIndexes since no VLAN could be determined"
            );
        }
    }
    return @managedIfIndexes;
}

=item isManagedVlan - is the VLAN in the list of VLANs managed by the switch?

=cut

sub isManagedVlan {
    my ($self, $vlan) = @_;
    my $vlans = $self->{_vlans};
    return ( (all {defined $_ } $vlan,$vlans) && looks_like_number($vlan) && any {$_ == $vlan} values %$vlans) ? $TRUE : $FALSE;
}

=item getMode - get the mode

=cut

sub getMode {
    my ($self) = @_;
    return $self->{_mode};
}

=item isTestingMode - return True if $switch-E<gt>{_mode} eq 'testing'

=cut

sub isTestingMode {
    my ($self) = @_;
    return ( $self->getMode() eq 'testing' );
}

=item isIgnoreMode - return True if $switch-E<gt>{_mode} eq 'ignore'

=cut

sub isIgnoreMode {
    my ($self) = @_;
    return ( $self->getMode() eq 'ignore' );
}

=item isRegistrationMode - return True if $switch-E<gt>{_mode} eq 'registration'

=cut

sub isRegistrationMode {
    my ($self) = @_;
    return ( $self->getMode() eq 'registration' );
}

=item isProductionMode - return True if $switch-E<gt>{_mode} eq 'production'

=cut

sub isProductionMode {
    my ($self) = @_;
    return ( $self->getMode() eq 'production' );
}

=item isDiscoveryMode - return True if $switch-E<gt>{_mode} eq 'discovery'

=cut

sub isDiscoveryMode {
    my ($self) = @_;
    return ( $self->getMode() eq 'discovery' );
}

=item isVoIPEnabled

Default implementation returns a false value and will log a warning if user
configured it's switches.conf to do VoIP.

=cut

sub isVoIPEnabled {
    my ($self) = @_;
    my $logger = $self->logger();

    # if user set VoIPEnabled to true and we don't support it log a warning
    $logger->warn("VoIP is not supported on this network module") if ($self->{_VoIPEnabled} == $TRUE);

    return $FALSE;
}

=item getHostMode

Returns the host mode configured on the switch ports. See
L<pf::constants::switch> for the possible values.

=cut

sub getHostMode {
    my ($self) = @_;
    return $self->{_host_mode} || $HOST_MODE_SINGLE_HOST;
}

=item isMultiAuthPort

Returns true when the switch ports are in C<multi-auth> host mode, meaning
several endpoints authenticate independently on the same port and each one owns
its RADIUS session.

Callers use this to keep per-MAC state instead of per-port state: one open
locationlog entry per endpoint, and a per-session CoA/Disconnect instead of a
port bounce.

=cut

sub isMultiAuthPort {
    my ($self) = @_;
    return $self->getHostMode() eq $HOST_MODE_MULTI_AUTH;
}

=item hasRadiusSecret

Returns true when a RADIUS shared secret is configured on the switch, which is
needed to send it a CoA or Disconnect request.

=cut

sub hasRadiusSecret {
    my ($self) = @_;
    return (defined $self->{_radiusSecret} && length $self->{_radiusSecret}) ? 1 : 0;
}

=item wiredReevaluationDeauthTechnique

Returns the name of the deauthentication technique to use when re-evaluating a
wired endpoint's access (see L<pf::api/ReAssignVlan>), honouring the host mode.

On a single-host port the switch's configured C<deauthMethod> is passed to
L</wiredeauthTechniques> as is. On a C<multi-auth> port the SNMP techniques
(dot1xPortReauthenticate, handleReAssignVlanTrapForWiredMacAuth) bounce the
port, which would deauthenticate every other endpoint sharing it, so the RADIUS
technique is requested instead: it issues a CoA/Disconnect scoped to this
endpoint's session through its Calling-Station-Id.

The switch falls back on its configured method, with a warning since every
endpoint on the port will be disconnected, when it cannot send that
CoA/Disconnect: no RADIUS shared secret is configured, or its module has no
RADIUS technique for the connection type.

  my $technique = $switch->wiredReevaluationDeauthTechnique($connection_type);

Returns undef when the module has no technique at all for the connection type.

=cut

sub wiredReevaluationDeauthTechnique {
    my ($self, $connection_type) = @_;
    my $logger = $self->logger;

    my $use_radius = $self->isMultiAuthPort();
    if ( $use_radius && !$self->hasRadiusSecret() ) {
        $logger->warn(
            "switch (".$self->{'_id'}.") is in multi-auth host mode but has no RADIUS shared secret, so it cannot "
            . "send a per-session CoA/Disconnect. Falling back on its configured deauthentication method, which "
            . "will disconnect every endpoint on the port."
        );
        $use_radius = 0;
    }

    my $deauthMethod = $use_radius ? $SNMP::RADIUS : $self->{_deauthMethod};
    my ($method, $technique) = $self->wiredeauthTechniques($deauthMethod, $connection_type);

    # the caller reports it, with the endpoint and the port
    return if !defined $technique;

    if ( $use_radius && $method ne $SNMP::RADIUS ) {
        $logger->warn(
            "switch (".$self->{'_id'}.") is in multi-auth host mode but its module has no RADIUS deauthentication "
            . "technique for this connection type. Falling back on '$technique', which will disconnect every "
            . "endpoint on the port."
        );
    }

    return $technique;
}

=item setVlanAllPort - set the port VLAN for all the non-UpLink ports of a switch

=cut

sub setVlanAllPort {
    my ( $self, $vlan, $switch_locker_ref ) = @_;
    my $oid_ifType = '1.3.6.1.2.1.2.2.1.3';    # MIB: ifTypes
    my @ports;

    my $logger = $self->logger;
    $logger->info("setting all ports of switch $self->{_id} to VLAN $vlan");
    if ( !$self->isProductionMode() ) {
        $logger->info(
            "not in production mode ... we won't change any port VLAN");
        return 1;
    }

    if ( !$self->connectRead() ) {
        return 0;
    }

    my @managedIfIndexes = $self->getManagedIfIndexes();
    foreach my $ifIndex (@managedIfIndexes) {
        $logger->debug(
            "setting " . $self->{_id} . " ifIndex $ifIndex to VLAN $vlan" );
        if ($vlan =~ /^\d+$/) {
            # if vlan is an integer, then assume its a vlan number
            $self->setVlan( $ifIndex, $vlan, $switch_locker_ref );
        } else {
            # otherwise its a vlan name
            $self->setVlanByName($ifIndex, $vlan, $switch_locker_ref);
        }
    }
}

=item getMacAtIfIndex - obtain list of MACs at switch ifIndex

=cut

sub getMacAtIfIndex {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;
    my $i      = 0;
    my $start  = time;
    my @macArray;

    # we try to get the MAC macSearchesMaxNb times or for 2 minutes whichever comes first
    do {
        sleep($self->{_macSearchesSleepInterval}) unless ( $i == 0 );
        $logger->debug( "attempt " . ( $i + 1 ) . " to obtain mac at " . $self->{_id} . " ifIndex $ifIndex" );
        @macArray = $self->_getMacAtIfIndex($ifIndex);
        $i++;
    } while (
        ($i < $self->{_macSearchesMaxNb}) # number of attempts smaller than this parameter
        && ((time-$start) < 120) # total time spent smaller than 120 seconds (TODO extract into parameter)
        && (scalar(@macArray) == 0) # still not found
    );

    if (scalar(@macArray) == 0) {
        if ($i >= $self->{_macSearchesMaxNb}) {
            $logger->warn("Tried to grab MAC address at ifIndex $ifIndex "
                ."on switch ".$self->{_id}." 30 times and failed");
        } else {
            $logger->warn("Tried to grab MAC address at ifIndex $ifIndex "
                ."on switch ".$self->{_id}." for 2 minutes and failed");
        }
    }
    return @macArray;
}

=item getSysName - return the administratively-assigned name of the switch. By convention, this is the switch's
fully-qualified domain name

=cut

sub getSysName {
    my ($self) = @_;
    my $logger = $self->logger;
    my $OID_sysName = '1.3.6.1.2.1.1.5';                     # mib-2
    if ( !$self->connectRead() ) {
        return '';
    }
    $logger->trace("SNMP get_request for sysName: $OID_sysName");
    my $result = $self->{_sessionRead}->get_request( -varbindlist => [$OID_sysName] );
    if ( exists( $result->{$OID_sysName} )
        && ( $result->{$OID_sysName} ne 'noSuchInstance' ) )
    {
        return $result->{$OID_sysName};
    }
    return '';
}

=item getIfDesc - return ifDesc given ifIndex

=cut

sub getIfDesc {
    my ( $self, $ifIndex ) = @_;
    my $logger     = $self->logger;
    my $OID_ifDesc = '1.3.6.1.2.1.2.2.1.2';                     # IF-MIB
    my $oid        = $OID_ifDesc . "." . $ifIndex;
    if ( !$self->connectRead() ) {
        return '';
    }
    $logger->trace("SNMP get_request for ifDesc: $oid");
    my $result = $self->cachedSNMPRequest([-varbindlist => [$oid]]);
    if ( exists( $result->{$oid} )
        && ( $result->{$oid} ne 'noSuchInstance' ) )
    {
        return $result->{$oid};
    }
    return '';
}

=item getIfName - return ifName given ifIndex

=cut

sub getIfName {
    my ( $self, $ifIndex ) = @_;
    my $logger     = $self->logger;
    my $OID_ifName = '1.3.6.1.2.1.31.1.1.1.1';                  # IF-MIB
    my $oid        = $OID_ifName . "." . $ifIndex;
    if ( !$self->connectRead() ) {
        return '';
    }
    $logger->trace("SNMP get_request for ifName: $oid");
    my $result = $self->cachedSNMPRequest([-varbindlist => [$oid]]);
    if ( exists( $result->{$oid} )
        && ( $result->{$oid} ne 'noSuchInstance' ) )
    {
        return $result->{$oid};
    }
    return '';
}

=item getIfNameIfIndexHash - return ifName =E<gt> ifIndex hash

=cut

sub getIfNameIfIndexHash {
    my ($self)     = @_;
    my $logger     = $self->logger;
    my $OID_ifName = '1.3.6.1.2.1.31.1.1.1.1';                  # IF-MIB
    my %ifNameIfIndexHash;
    if ( !$self->connectRead() ) {
        return %ifNameIfIndexHash;
    }
    $logger->trace("SNMP get_request for ifName: $OID_ifName");
    my $result = $self->{_sessionRead}->get_table( -baseoid => $OID_ifName );
    foreach my $key ( keys %{$result} ) {
        $key =~ /^$OID_ifName\.(\d+)$/;
        $ifNameIfIndexHash{ $result->{$key} } = $1;
    }
    return %ifNameIfIndexHash;
}

=item setAdminStatus - shutdown or enable port

=cut

sub setAdminStatus {
    my ( $self, $ifIndex, $status ) = @_;
    my $logger            = $self->logger;
    my $OID_ifAdminStatus = '1.3.6.1.2.1.2.2.1.7';

    if ( !$self->isProductionMode() ) {
        $logger->info("not in production mode ... we won't change this port ifAdminStatus");
        return 1;
    }

    if ( !$self->connectWrite() ) {
        return 0;
    }
    $logger->trace( "SNMP set_request for ifAdminStatus: $OID_ifAdminStatus.$ifIndex = $status" );
    my $result = $self->{_sessionWrite}->set_request(
        -varbindlist => [ "$OID_ifAdminStatus.$ifIndex", Net::SNMP::INTEGER, $status ]
    );
    if ( !defined($result) ) {
        $logger->error( "SNMP set of ifAdminStatus for ifIndex $ifIndex to $status on $self->{_id} failed: " . $self->{_sessionWrite}->error() );
        return 0;
    }
    return 1;
}

=item bouncePort

Performs a shut / no-shut on the port.
Usually used to force the operating system to do a new DHCP Request after a VLAN change.

=cut

sub bouncePort {
    my ($self, $ifIndex) = @_;
    return $self->bouncePortSNMP($ifIndex);
}

=item bouncePortSNMP

Performs a shut / no-shut on the port.
Usually used to force the operating system to do a new DHCP Request after a VLAN change.

=cut

sub bouncePortSNMP {
    my ($self, $ifIndex) = @_;
    my $logger = $self->logger;

    if ( !$self->setAdminStatus( $ifIndex, $SNMP::DOWN ) ) {
        $logger->error("Unable to shut down ifIndex $ifIndex on $self->{_id}: still trying to bring it up");
    }
    sleep($Config{'snmp_traps'}{'bounce_duration'});
    if ( !$self->setAdminStatus( $ifIndex, $SNMP::UP ) ) {
        $logger->error("Unable to bring ifIndex $ifIndex back up on $self->{_id} after shutting it down: the port is left down");
        return $FALSE;
    }

    return $TRUE;
}

sub isLearntTrapsEnabled {
    my ( $self, $ifIndex ) = @_;
    return ( 0 == 1 );
}

sub isRemovedTrapsEnabled {
    my ( $self, $ifIndex ) = @_;
    return ( 0 == 1 );
}

sub isPortSecurityEnabled {
    my ( $self, $ifIndex ) = @_;
    return ( 0 == 1 );
}

=item setPortSecurityEnableByIfIndex

Will disable or enable port-security on a given ifIndex based on the $trueFalse value provided.
$TRUE will enable, $FALSE will disable.

This version here is a fallback stub, provide your implementation in a switch module.

=cut

sub setPortSecurityEnableByIfIndex {
    my ( $self, $ifIndex, $trueFalse ) = @_;
    my $logger = $self->logger;

    $logger->error("Function not implemented for switch type " . ref($self));
    return ( 0 == 1 );
}

sub setPortSecurityMaxSecureMacAddrByIfIndex {
    my ( $self, $ifIndex, $maxSecureMac ) = @_;
    my $logger = $self->logger;

    $logger->error("Function not implemented for switch type " . ref($self));
    return ( 0 == 1 );
}

sub setPortSecurityViolationActionByIfIndex {
    my ( $self, $ifIndex, $action ) = @_;
    my $logger = $self->logger;

    $logger->error("Function not implemented for switch type " . ref($self));
    return ( 0 == 1 );
}

=item enablePortSecurityByIfIndex

Unless you require something more complex, this is usually a wrapper to setPortSecurityEnableByIfIndex($ifIndex, $TRUE)

=cut

sub enablePortSecurityByIfIndex {
    my ( $self, $ifIndex ) = @_;

    return $self->setPortSecurityEnableByIfIndex($ifIndex, $TRUE);
}

=item disablePortSecurityByIfIndex

Unless you require something more complex, this is usually a wrapper to setPortSecurityEnableByIfIndex($ifIndex, $FALSE)

=cut

sub disablePortSecurityByIfIndex {
    my ( $self, $ifIndex ) = @_;

    return $self->setPortSecurityEnableByIfIndex($ifIndex, $FALSE);
}

sub setModeTrunk {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;

    $logger->error("Function not implemented for switch type " . ref($self));
    return ( 0 == 1 );
}

sub setTaggedVlans {
    my ( $self, $ifIndex, $taggedVlans ) = @_;
    my $logger = $self->logger;

    $logger->error("Function not implemented for switch type " . ref($self));
    return ( 0 == 1 );
}

sub removeAllTaggedVlans {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;

    $logger->error("Function not implemented for switch type " . ref($self));
    return ( 0 == 1 );
}

sub isTrunkPort {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;

    $logger->debug("Unimplemented. Are you sure you are using the right switch module? Switch type: " . ref($self));
    return ( 0 == 1 );
}

sub isDynamicPortSecurityEnabled {
    my ( $self, $ifIndex ) = @_;
    return ( 0 == 1 );
}

sub isStaticPortSecurityEnabled {
    my ( $self, $ifIndex ) = @_;
    return ( 0 == 1 );
}

=item enableMABFloatingDevice

Connects to the switch and configures the specified port to be RADIUS floating device ready

=cut

sub enableMABFloatingDevice {
    my ($self, $ifIndex) = @_;
    my $logger = $self->logger;
    $logger->warn("Cannot enable floating device on $self->{ip} on $ifIndex because this function is not implemented");
}

=item disableMABFloatingDevice

Connects to the switch and removes the RADIUS floating device configuration

=cut

sub disableMABFloatingDevice {
    my ($self, $ifIndex) = @_;
    my $logger = $self->logger;
    $logger->warn("Cannot disable floating device on $self->{ip} on $ifIndex because this function is not implemented");
}

=item getPhonesDPAtIfIndex

Obtain phones from discovery protocol at ifIndex.

Polls from all supported sources and will filter out duplicates.

=cut

# TODO one day, with Moose roles, the CDP / LLDP role will require the proper
# implementations of getPhonesCDPAtIfIndex / getPhonesLLDPAtIfIndex
sub getPhonesDPAtIfIndex {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;

    if ( !$self->isVoIPEnabled() ) {
        $logger->debug( "VoIP not enabled on network device $self->{_id}: no phones returned" );
        return;
    }

    my @phones = ();
    # CDP
    if ($self->supportsCdp()) {
        if (!defined($self->{_VoIPCDPDetect}) || isenabled($self->{_VoIPCDPDetect}) ) {
            push @phones, $self->getPhonesCDPAtIfIndex($ifIndex);
        }
    }

    # LLDP
    if ($self->supportsLldp()) {
        if (!defined($self->{_VoIPLLDPDetect}) || isenabled($self->{_VoIPLLDPDetect}) ) {
            push @phones, $self->getPhonesLLDPAtIfIndex($ifIndex);
        }
    }

    # filtering duplicates w/ hashmap (key collisions handles it)
    my %phones = map { $_ => $TRUE } @phones;

    # Log
    if (%phones) {
        $logger->info("We found an IP phone through discovery protocols for ifIndex $ifIndex");
    } else {
        $logger->info("Could not find any IP phones through discovery protocols for ifIndex $ifIndex");
    }
    return keys %phones;
}

=item hasPhoneAtIfIndex

Is there at least one IP Phone on the given ifIndex.

=cut

sub hasPhoneAtIfIndex {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;

    if ( !$self->isVoIPEnabled() ) {
        $logger->debug( "VoIP not enabled on switch " . $self->{_id} );
        return 0;
    }

    my @macArray = $self->_getMacAtIfIndex( $ifIndex, $self->getVoiceVlan($ifIndex) );
    foreach my $mac (@macArray) {

        if ($self->isPhoneAtIfIndex($mac, $ifIndex)) {
            return 1;
        }
    }

    $logger->info(
        "determining through discovery protocols if "
        . $self->{_id} . " ifIndex $ifIndex has VoIP phone connected"
    );
    return ( scalar( $self->getPhonesDPAtIfIndex($ifIndex) ) > 0 );
}

sub isPhoneAtIfIndex {
    my ( $self, $mac, $ifIndex ) = @_;
    my $logger = $self->logger;

    if ( $self->isFakeVoIPMac($mac) ) {
        $logger->debug("MAC $mac is fake VoIP MAC");
        return 1;
    }
    if ( $self->isFakeMac($mac) ) {
        $logger->debug("MAC $mac is fake MAC");
        return 0;
    }
    $logger->trace("determining DHCP fingerprint info for $mac");
    my $node_info = node_attributes_with_fingerprint($mac);

    if (defined($node_info->{'voip'}) && $node_info->{'voip'} eq $VOIP) {
        $logger->debug("This is a VoIP phone according to node.voip");
        return 1;
    }

    if (!defined($self->{_VoIPDHCPDetect}) || isenabled($self->{_VoIPDHCPDetect}) ) {
        my $fingerbank_info = pf::node::fingerbank_info($mac, $node_info);
        if (defined($node_info->{device_class}) && defined($fingerbank_info->{device_fq}) && $node_info->{device_class} =~ /VoIP Device/ && $fingerbank_info->{device_fq} !~ /VoIP Server/) {
            $logger->debug("DHCP fingerprint for $mac indicates VoIP phone");
            return 1;
        }

        #unknown DHCP fingerprint or no DHCP fingerprint
        if (defined($node_info->{dhcp_fingerprint}) && $node_info->{dhcp_fingerprint} ne ' ') {
            $logger->debug(
                "DHCP fingerprint for $mac indicates " .$node_info->{dhcp_fingerprint}. ". This is not a VoIP phone"
            );
        }
    }

    if (defined($ifIndex)) {
        return $self->cache_distributed->compute($self->{_id} . "-SNMP-isPhoneAtIfIndex-$ifIndex-$mac", sub {
            $logger->debug("determining if $mac is VoIP phone through discovery protocols");
            my @phones = $self->getPhonesDPAtIfIndex($ifIndex);
            return ( grep( { lc($_) eq lc($mac) } @phones ) != 0 );
        });
    } else {
        return 0;
    }
}

sub getMinOSVersion {
    my ($self) = @_;
    my $logger = $self->logger;
    $logger->error("function is NOT implemented");
    return -1;
}

sub getMaxMacAddresses {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;
    $logger->error("function is NOT implemented");
    return -1;
}

sub getSecureMacAddresses {
    my ( $self, $ifIndex ) = @_;
    my $secureMacAddrHashRef = {};
    my $logger               = $self->logger;
    return $secureMacAddrHashRef;
}

sub getAllSecureMacAddresses {
    my ($self)               = @_;
    my $logger               = $self->logger;
    my $secureMacAddrHashRef = {};
    return $secureMacAddrHashRef;
}

sub authorizeMAC {
    my ($self) = @_;
    my $logger = $self->logger;
    $logger->error("function is NOT implemented");
    return 1;
}

sub _authorizeMAC {
    my ( $self, $ifIndex, $mac, $authorize, $vlan ) = @_;
    my $logger = $self->logger;
    $logger->error("function is NOT implemented");
    return 1;
}

=item authorizeCurrentMacWithNewVlan

Authorize MAC already in secure table on the new VLAN (and deauth from old VLAN).
This is meant to be called in _setVlan on switches which have a VLAN aware port-security table.
This is because _setVlan changes the underlying VLAN but doesn't authorize the MAC on the new VLAN.

This method was in the Foundry module first then duplicated in SMC.
When the third implementation came that needed this feature I decided to extract it and have it sit here since
it's quite generic.

=cut

sub authorizeCurrentMacWithNewVlan {
    my ($self, $ifIndex, $newVlan, $oldVlan) = @_;

    return $self->_authorizeCurrentMacWithNewVlan($ifIndex, $newVlan, $oldVlan);
}

=item _authorizeCurrentMacWithNewVlan

Actual implementation of authorizeCurrentMacWithNewVlan

=cut

sub _authorizeCurrentMacWithNewVlan {
    my ($self, $ifIndex, $newVlan, $oldVlan) = @_;

    my $secureTableHashRef = $self->getSecureMacAddresses($ifIndex);

    # hash is valid and has one MAC
    my $valid = (ref($secureTableHashRef) eq 'HASH');
    my $mac_count = scalar(keys %{$secureTableHashRef});
    if ($valid && $mac_count == 1) {

        # normal case
        # grab MAC
        my $mac = (keys %{$secureTableHashRef})[0];
        $self->authorizeMAC($ifIndex, $mac, $mac, $oldVlan, $newVlan);
        return 1;
    } elsif ($valid && $mac_count > 1) {

        # VoIP case
        # check every MAC
        foreach my $mac (keys %{$secureTableHashRef}) {

            # for every MAC check every VLAN
            foreach my $vlan (@{$secureTableHashRef->{$mac}}) {
                # is VLAN equals to old VLAN
                if ($vlan == $oldVlan) {
                    # then we need to remove that MAC from that VLAN
                    $self->authorizeMAC($ifIndex, $mac, $mac, $oldVlan, $newVlan);
                }
            }
        }
        return 1;
    }
    return;
}

=item getRegExpFromList - analyze a list and determine a regexp pattern from this list (used for show mac-address-table)

=cut

sub getRegExpFromList {
    my ( $self, @list ) = @_;
    my $logger = $self->logger;

    my %decompHash;
    foreach my $item (@list) {
        $item =~ /^(.+\/)(\d+)$/;
        if ( $2 < 10 ) {
            push @{ $decompHash{$1}{0} }, $2;
        } else {
            push @{ $decompHash{$1}{ substr( $2, 0, length($2) - 1 ) } },
                substr( $2, length($2) - 1 );
        }
    }

    my $regexp         = '(';
    my @portDescStarts = sort keys %decompHash;
    for ( my $i = 0; $i < scalar(@portDescStarts); $i++ ) {
        if ( $i > 0 ) {
            $regexp .= '|';
        }
        $regexp .= "($portDescStarts[$i](";
        my @portNbStarts = sort keys %{ $decompHash{ $portDescStarts[$i] } };
        for ( my $j = 0; $j < scalar(@portNbStarts); $j++ ) {
            if ( $j > 0 ) {
                $regexp .= '|';
            }
            if ( $portNbStarts[$j] == 0 ) {
                $regexp .= "["
                    . join(
                    '',
                    sort( @{$decompHash{ $portDescStarts[$i] }
                                { $portNbStarts[$j] }
                            } )
                    ) . "]";
            } else {
                $regexp
                    .= '('
                    . $portNbStarts[$j] . "["
                    . join(
                    '',
                    sort( @{$decompHash{ $portDescStarts[$i] }
                                { $portNbStarts[$j] }
                            } )
                    ) . "])";
            }
        }
        $regexp .= '))';
    }
    $regexp .= ')[^0-9]*$';
    return $regexp;
}

=item lldpRemPortIdToMac - returns the MAC address carried by an LLDP port ID

lldpRemPortId is an octet string. Most switches return a MAC port ID as the
six raw bytes, which Net::SNMP hands over as 0x001122334455. ArubaOS-CX
returns it as text instead: 00:11:22:33:44:55. Accept both, with colon, dash
or no separators, and an optional trailing :xx port suffix.

Returns the lowercase colon separated MAC, or undef when the port ID is not a
MAC address.

=cut

sub lldpRemPortIdToMac {
    my ($self, $port_id) = @_;
    return undef if !defined $port_id;
    my $h = '([0-9A-F]{2})';
    if ($port_id =~ /^(?:0x)?$h$h$h$h$h$h(?::..)?$/i
        || $port_id =~ /^$h:$h:$h:$h:$h:$h(?::..)?$/i
        || $port_id =~ /^$h-$h-$h-$h-$h-$h$/i) {
        return lc("$1:$2:$3:$4:$5:$6");
    }
    return undef;
}

=item getBitAtPosition - returns the bit at the position specified

The input must be the untranslated raw result of an snmp get_table

=cut

# TODO move out to a util package


sub getBitAtPosition {
   my ($self, $bitStream, $position) = @_;
   #Expect the hex stream
   if ($bitStream =~ /^0x/) {
       $bitStream =~ s/^0x//i;
       my $bin = join('',map { unpack("B4",pack("H",$_)) } (split //, $bitStream));
       return substr($bin, $position, 1);
   } else {
       return substr(unpack('B*', $bitStream), $position, 1);
   }
}

=item modifyBitmask

Replaces the specified bit in a packed bitmask and returns the modified bitmask, re-packed

=cut

# TODO move out to a util package
sub modifyBitmask {
    my ( $self, $bitMask, $offset, $replacement ) = @_;
    my $bitMaskString = unpack( 'B*', $bitMask );
    substr( $bitMaskString, $offset, 1, $replacement );
    return pack( 'B*', $bitMaskString );
}

=item flipBits

Replaces the specified bits in a packed bitmask and returns the modified bitmask, re-packed

It's a multi flip version of modifyBitmask

=cut

# TODO move out to a util package
sub flipBits {
    my ( $self, $bitMask, $replacement, @bitsToFlip ) = @_;
    my $bitMaskString = unpack( 'B*', $bitMask );
    foreach my $bitPos (@bitsToFlip) {
        substr( $bitMaskString, $bitPos, 1, $replacement );
    }
    return pack( 'B*', $bitMaskString );
}

=item createPortListWithOneItem - generate a PortList (Bitmask) with one bit turned on at the specified index value

The output is a packed binary representation useful to snmp::set_request

=cut

# TODO move out to a util package
sub createPortListWithOneItem {
    my ($self, $position) = @_;

    # output zeros up to position -1 and put a 1 in position
    my $numZeros = $position - 1;
    return pack("B*",0 x $numZeros . 1);
}

=item reverseBitmask - reverses all the bits (0 to 1, 1 to 0) from a packed bitmask and returns this new bitmask re-packed

Works on byte blocks since perl's bitewise not operates at the arithmetic level and some hardware have so many ports that I could overflow integers.

=cut

# TODO move out to a util package
sub reverseBitmask {
    my ($self, $bitMask) = @_;

    # reverse byte chunks since we don't know if input will be an int too large
    my $flippedBitMask = "";
    for (my $i = 0; $i < length($bitMask); $i++) {

       # chop string; convert string to byte; bitewise not (arithmetic); convert number to byte (& 255 avoids a warning)
       $flippedBitMask .= pack("C", ~ unpack("C", substr($bitMask,$i,$i+1)) & 255);
    }

    return $flippedBitMask;
}

=item getIfType - return the ifType

=cut

sub getIfType {
    my ( $self, $ifIndex ) = @_;
    my $logger     = $self->logger;
    my $OID_ifType = '1.3.6.1.2.1.2.2.1.3';                     #IF-MIB
    if ( !$self->connectRead() ) {
        return 0;
    }
    $logger->trace("SNMP get_request for ifType: $OID_ifType.$ifIndex");
    my $result = $self->{_sessionRead}
        ->get_request( -varbindlist => ["$OID_ifType.$ifIndex"] );
    return $result->{"$OID_ifType.$ifIndex"};
}

=item _getMacAtIfIndex - returns the list of MACs

=cut

sub _getMacAtIfIndex {
    my ( $self, $ifIndex, $vlan ) = @_;
    my $logger = $self->logger;
    my @macArray;
    if ( !$self->connectRead() ) {
        return @macArray;
    }
    if ( !defined($vlan) ) {
        $vlan = $self->getVlan($ifIndex);
    }
    my %macBridgePortHash = $self->getMacBridgePortHash($vlan);
    foreach my $_mac ( keys %macBridgePortHash ) {
        if ( $macBridgePortHash{$_mac} eq $ifIndex ) {
            push @macArray, $_mac;
        }
    }
    if (!@macArray) {
        $logger->warn("couldn't get MAC at ifIndex $ifIndex. This is a problem.");
    }
    return @macArray;
}

sub getAllDot1dBasePorts {
    my ( $self, @ifIndexes ) = @_;
    my $logger = $self->logger;
    if ( !@ifIndexes ) {
        @ifIndexes = $self->getManagedIfIndexes();
    }
    my $dot1dBasePortHashRef;
    my $OID_dot1dBasePortIfIndex = '1.3.6.1.2.1.17.1.4.1.2';    #BRIDGE-MIB
    if ( !$self->connectRead() ) {
        return $dot1dBasePortHashRef;
    }
    $logger->trace(
        "SNMP get_table for dot1dBasePortIfIndex: $OID_dot1dBasePortIfIndex");
    my $result = $self->{_sessionRead}
        ->get_table( -baseoid => $OID_dot1dBasePortIfIndex );
    my $dot1dBasePort = undef;
    foreach my $key ( keys %{$result} ) {
        my $ifIndex = $result->{$key};
        if ( grep( { $_ == $ifIndex } @ifIndexes ) > 0 ) {
            $key =~ /^$OID_dot1dBasePortIfIndex\.(\d+)$/;
            $dot1dBasePort = $1;
            $logger->debug(
                "dot1dBasePort corresponding to ifIndex $ifIndex is $dot1dBasePort"
            );
            $dot1dBasePortHashRef->{$dot1dBasePort} = $ifIndex;
        }
    }
    return $dot1dBasePortHashRef;
}

=item getDot1dBasePortForThisIfIndex - returns the dot1dBasePort for a given ifIndex

=cut

sub getDot1dBasePortForThisIfIndex {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;
    my $OID_dot1dBasePortIfIndex = '1.3.6.1.2.1.17.1.4.1.2';    #BRIDGE-MIB
    my $dot1dBasePort            = undef;
    if ( !$self->connectRead() ) {
        return $dot1dBasePort;
    }
    $logger->trace(
        "SNMP get_table for dot1dBasePortIfIndex: $OID_dot1dBasePortIfIndex");
    my $result = $self->{_sessionRead}
        ->get_table( -baseoid => $OID_dot1dBasePortIfIndex );
    foreach my $key ( keys %{$result} ) {
        if ( $result->{$key} == $ifIndex ) {
            $key =~ /^$OID_dot1dBasePortIfIndex\.(\d+)$/;
            $dot1dBasePort = $1;
            $logger->debug(
                "dot1dBasePort corresponding to ifIndex $ifIndex is $dot1dBasePort"
            );
        }
    }
    return $dot1dBasePort;
}

sub getAllIfDesc {
    my ($self) = @_;
    my $logger = $self->logger;
    my $ifDescHashRef;
    my $OID_ifDesc = '1.3.6.1.2.1.2.2.1.2';    # IF-MIB

    if ( !$self->connectRead() ) {
        return $ifDescHashRef;
    }

    $logger->trace("SNMP get_table for ifDesc: $OID_ifDesc");
    my $result = $self->{_sessionRead}->get_table( -baseoid => $OID_ifDesc );
    foreach my $key ( keys %{$result} ) {
        my $ifDesc = $result->{$key};
        $key =~ /^$OID_ifDesc\.(\d+)$/;
        my $ifIndex = $1;
        $ifDescHashRef->{$ifIndex} = $ifDesc;
    }
    return $ifDescHashRef;
}

sub getAllIfType {
    my ($self) = @_;
    my $logger = $self->logger;
    my $ifTypeHashRef;
    my $OID_ifType = '1.3.6.1.2.1.2.2.1.3';

    if ( !$self->connectRead() ) {
        return $ifTypeHashRef;
    }

    $logger->trace("SNMP get_table for ifType: $OID_ifType");
    my $result = $self->{_sessionRead}->get_table( -baseoid => $OID_ifType );
    foreach my $key ( keys %{$result} ) {
        my $ifType = $result->{$key};
        $key =~ /^$OID_ifType\.(\d+)$/;
        my $ifIndex = $1;
        $ifTypeHashRef->{$ifIndex} = $ifType;
    }
    return $ifTypeHashRef;
}

sub getAllVlans {
    my ( $self, @ifIndexes ) = @_;
    my $logger = $self->logger;
    my $vlanHashRef;
    if ( !@ifIndexes ) {
        @ifIndexes = $self->getManagedIfIndexes();
    }

    my $OID_dot1qPvid = '1.3.6.1.2.1.17.7.1.4.5.1.1';    # Q-BRIDGE-MIB
    if ( !$self->connectRead() ) {
        return $vlanHashRef;
    }
    my $dot1dBasePortHashRef = $self->getAllDot1dBasePorts(@ifIndexes);

    $logger->trace("SNMP get_request for dot1qPvid: $OID_dot1qPvid");
    my $result
        = $self->{_sessionRead}->get_table( -baseoid => $OID_dot1qPvid );
    foreach my $key ( keys %{$result} ) {
        my $vlan = $result->{$key};
        $key =~ /^$OID_dot1qPvid\.(\d+)$/;
        my $dot1dBasePort = $1;
        if ( defined( $dot1dBasePortHashRef->{$dot1dBasePort} ) ) {
            $vlanHashRef->{ $dot1dBasePortHashRef->{$dot1dBasePort} } = $vlan;
        }
    }
    return $vlanHashRef;
}

=item getVoiceVlan - returns the port voice VLAN ID

=cut

sub getVoiceVlan {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;
    if ( $self->isVoIPEnabled() ) {
        $logger->error("function is NOT implemented");
        return -1;
    }
    return -1;
}

=item getVlan - returns the port PVID

=cut

sub getVlan {
    my ( $self, $ifIndex ) = @_;
    my $logger        = $self->logger;
    my $OID_dot1qPvid = '1.3.6.1.2.1.17.7.1.4.5.1.1';           # Q-BRIDGE-MIB
    if ( !$self->connectRead() ) {
        return 0;
    }
    my $dot1dBasePort = $self->getDot1dBasePortForThisIfIndex($ifIndex);
    if ( !defined($dot1dBasePort) ) {
        return '';
    }

    $logger->trace(
        "SNMP get_request for dot1qPvid: $OID_dot1qPvid.$dot1dBasePort");
    my $result = $self->{_sessionRead}
        ->get_request( -varbindlist => ["$OID_dot1qPvid.$dot1dBasePort"] );
    return $result->{"$OID_dot1qPvid.$dot1dBasePort"};
}

=item getVlans - returns the VLAN ID - name mapping

=cut

sub getVlans {
    my $self   = shift;
    my $logger = $self->logger;
    my $OID_dot1qVlanStaticName = '1.3.6.1.2.1.17.7.1.4.3.1.1';  #Q-BRIDGE-MIB
    my $vlans                   = {};
    if ( !$self->connectRead() ) {
        return $vlans;
    }

    $logger->trace(
        "SNMP get_table for dot1qVlanStaticName: $OID_dot1qVlanStaticName");
    my $result = $self->{_sessionRead}
        ->get_table( -baseoid => $OID_dot1qVlanStaticName );

    if ( defined($result) ) {
        foreach my $key ( keys %{$result} ) {
            $key =~ /^$OID_dot1qVlanStaticName\.(\d+)$/;
            $vlans->{$1} = $result->{$key};
        }
    }

    return $vlans;
}

=item isDefinedVlan - determines if the VLAN is defined on the switch

=cut

sub isDefinedVlan {
    my ( $self, $vlan ) = @_;
    my $logger = $self->logger;
    my $OID_dot1qVlanStaticName = '1.3.6.1.2.1.17.7.1.4.3.1.1';  #Q-BRIDGE-MIB
    if ( !$self->connectRead() ) {
        return 0;
    }

    $logger->trace(
        "SNMP get_request for dot1qVlanStaticName: $OID_dot1qVlanStaticName.$vlan"
    );
    my $result = $self->{_sessionRead}
        ->get_request( -varbindlist => ["$OID_dot1qVlanStaticName.$vlan"] );

    return (
               defined($result)
            && exists( $result->{"$OID_dot1qVlanStaticName.$vlan"} )
            && (
            $result->{"$OID_dot1qVlanStaticName.$vlan"} ne 'noSuchInstance' )
    );
}

sub getMacBridgePortHash {
    my $self   = shift;
    my $vlan   = shift || '';
    my $logger = $self->logger;
    my $OID_dot1qTpFdbPort = '1.3.6.1.2.1.17.7.1.2.2.1.2';    #Q-BRIDGE-MIB
    my %macBridgePortHash  = ();
    if ( !$self->connectRead() ) {
        return %macBridgePortHash;
    }
    $logger->trace("SNMP get_table for dot1qTpFdbPort: $OID_dot1qTpFdbPort");
    my $result;

    my $vlanFdbId = 0;
    if ( $vlan eq '' ) {
        $result = $self->{_sessionRead}
            ->get_table( -baseoid => $OID_dot1qTpFdbPort );
    } else {
        $vlanFdbId = $self->getVlanFdbId($vlan);
        $result    = $self->{_sessionRead}
            ->get_table( -baseoid => "$OID_dot1qTpFdbPort.$vlanFdbId" );
    }

    if ( defined($result) ) {
        foreach my $key ( keys %{$result} ) {
            $key
                =~ /^$OID_dot1qTpFdbPort\.(\d+)\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;
            if ( ( $vlanFdbId == 0 ) || ( $1 eq $vlanFdbId ) ) {
                my $mac = sprintf( "%02X:%02X:%02X:%02X:%02X:%02X",
                    $2, $3, $4, $5, $6, $7 );
                $macBridgePortHash{$mac} = $result->{$key};
            }
        }
    }
    return %macBridgePortHash;
}

sub getHubs {
    my $self              = shift;
    my $logger            = $self->logger;
    my @upLinks           = $self->getUpLinks();
    my $hubPorts          = {};
    my %macBridgePortHash = $self->getMacBridgePortHash();
    foreach my $mac ( keys %macBridgePortHash ) {
        my $ifIndex = $macBridgePortHash{$mac};
        if ( $ifIndex != 0 ) {

            # A value of '0' indicates that the port number has not
            # been learned but that the device does have some
            # forwarding/filtering information about this address
            # (e.g. in the dot1qStaticUnicastTable).
            if ( grep( { $_ == $ifIndex } @upLinks ) == 0 ) {

                # the port is not a upLink
                my $portVlan = $self->getVlan($ifIndex);
                if ( $self->isManagedVlan($portVlan) ) {

                    # the port is in a VLAN we manage
                    push @{ $hubPorts->{$ifIndex} }, $mac;
                }
            }
        }
    }
    foreach my $ifIndex ( keys %$hubPorts ) {
        if ( scalar( @{ $hubPorts->{$ifIndex} } ) == 1 ) {
            delete( $hubPorts->{$ifIndex} );
        }
    }
    return $hubPorts;
}

sub getIfIndexForThisMac {
    my ( $self, $mac ) = @_;
    my $logger = $self->logger;
    my $oid_mac = mac2oid($mac);

    if (!defined($oid_mac)) {
        $logger->warn("invalid MAC, not running request");
        return -1;
    }
    if ( !$self->connectRead() ) {
        return -1;
    }

    my $oid_dot1qTpFdbPort = '1.3.6.1.2.1.17.7.1.2.2.1.2'; #Q-BRIDGE-MIB
    foreach my $vlan ( values %{ $self->{_vlans} } ) {
        my $oid = "$oid_dot1qTpFdbPort.$vlan.$oid_mac";
        $logger->trace("SNMP get_request for $oid");
        my $result
            = $self->{_sessionRead}->get_request( -varbindlist => [$oid] );
        if ( ( defined($result) ) && ( !$self->isUpLink( $result->{$oid} ) ) )
        {
            return $result->{$oid};
        }
    }
    return -1;
}

# TODO: unclear method contract
sub getVmVlanType {
    my ( $self, $ifIndex ) = @_;
    return 1;
}

# TODO: unclear method contract
sub setVmVlanType {
    my ( $self, $ifIndex, $type ) = @_;
    return 1;
}

sub getMacAddrVlan {
    my $self    = shift;
    my @upLinks = $self->getUpLinks();
    my %ifIndexMac;
    my %macVlan;
    my $logger = $self->logger;

    my $OID_dot1qTpFdbPort = '1.3.6.1.2.1.17.7.1.2.2.1.2';    #Q-BRIDGE-MIB
    if ( !$self->connectRead() ) {
        return %macVlan;
    }
    my $result
        = $self->{_sessionRead}->get_table( -baseoid => $OID_dot1qTpFdbPort );

    if ( defined($result) ) {
        foreach my $key ( keys %{$result} ) {
            if ( grep( { $_ == $result->{$key} } @upLinks ) == 0 ) {
                my $portVlan = $self->getVlan( $result->{$key} );
                if ( $self->isManagedVlan($portVlan) )
                {    # the port is in a VLAN we manage
                    push @{ $ifIndexMac{ $result->{$key} } }, $key;
                }
            }
        }
    }
    $logger->debug("List of MACS for every non-upLink ports (Dumper):");
    $logger->debug( Dumper(%ifIndexMac) );

    foreach my $ifIndex ( keys %ifIndexMac ) {
        my $macCount = scalar( @{ $ifIndexMac{$ifIndex} } );
        $logger->debug("port: $ifIndex; number of MACs: $macCount");
        if ( $macCount == 1 ) {
            $ifIndexMac{$ifIndex}[0]
                =~ /^$OID_dot1qTpFdbPort\.(\d+)\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;
            my $mac = sprintf( "%02X:%02X:%02X:%02X:%02X:%02X",
                $2, $3, $4, $5, $6, $7 );
            $macVlan{$mac}{'vlan'}    = $1;
            $macVlan{$mac}{'ifIndex'} = $ifIndex;
        } elsif ( $macCount > 1 ) {
            $logger->warn(
                "ALERT: There is a hub on switch $self->{'_id'} port $ifIndex. We found $macCount MACs on this port !"
            );
        }
    }
    $logger->debug("Show VLAN and port for every MACs (dumper):");
    $logger->debug( Dumper(%macVlan) );

    return %macVlan;
}

sub getAllMacs {
    my ( $self, @ifIndexes ) = @_;
    my $logger = $self->logger;
    if ( !@ifIndexes ) {
        @ifIndexes = $self->getManagedIfIndexes();
    }
    my $ifIndexVlanMacHashRef;

    my $OID_dot1qTpFdbPort = '1.3.6.1.2.1.17.7.1.2.2.1.2';    #Q-BRIDGE-MIB
    if ( !$self->connectRead() ) {
        return $ifIndexVlanMacHashRef;
    }
    my $result
        = $self->{_sessionRead}->get_table( -baseoid => $OID_dot1qTpFdbPort );

    my @vlansToConsider = values %{ $self->{_vlans} };
    if ( $self->isVoIPEnabled() ) {
        my $voiceVlan = $self->getVlanByName($VOICE_ROLE);
        if ( defined( $voiceVlan ) ) {
            if ( grep( { $_ == $voiceVlan } @vlansToConsider ) == 0 ) {
                push @vlansToConsider, $voiceVlan;
            }
        }
    }
    if ( defined($result) ) {
        foreach my $key ( keys %{$result} ) {
            my $ifIndex = $result->{$key};
            if ( grep( { $_ == $ifIndex } @ifIndexes ) > 0 ) {
                $key
                    =~ /^$OID_dot1qTpFdbPort\.(\d+)\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;
                my $vlan = $1;
                if ( grep( { $_ == $vlan } @vlansToConsider ) > 0 ) {
                    my $mac = sprintf( "%02X:%02X:%02X:%02X:%02X:%02X",
                        $2, $3, $4, $5, $6, $7 );
                    push @{ $ifIndexVlanMacHashRef->{$ifIndex}->{$vlan} },
                        $mac;
                }
            }
        }
    }

    return $ifIndexVlanMacHashRef;
}

sub getAllIfOctets {
    my ( $self, @ifIndexes ) = @_;
    my $logger          = $self->logger;
    my $oid_ifInOctets  = '1.3.6.1.2.1.2.2.1.10';
    my $oid_ifOutOctets = '1.3.6.1.2.1.2.2.1.16';
    my $ifOctetsHashRef;
    if ( !$self->connectRead() ) {
        return $ifOctetsHashRef;
    }
    if ( !@ifIndexes ) {
        @ifIndexes = $self->getManagedIfIndexes();
    }

    $logger->trace("SNMP get_table for ifInOctets $oid_ifInOctets");
    my $result
        = $self->{_sessionRead}->get_table( -baseoid => $oid_ifInOctets );
    foreach my $key ( sort keys %$result ) {
        if ( $key =~ /^$oid_ifInOctets\.(\d+)$/ ) {
            my $ifIndex = $1;
            if ( grep( { $_ == $ifIndex } @ifIndexes ) > 0 ) {
                $ifOctetsHashRef->{$ifIndex}->{'in'} = $result->{$key};
            }
        } else {
            $logger->warn("error key $key");
        }
    }
    $logger->trace("SNMP get_table for ifOutOctets $oid_ifOutOctets");
    $result
        = $self->{_sessionRead}->get_table( -baseoid => $oid_ifOutOctets );
    foreach my $key ( sort keys %$result ) {
        if ( $key =~ /^$oid_ifOutOctets\.(\d+)$/ ) {
            my $ifIndex = $1;
            if ( grep( { $_ == $ifIndex } @ifIndexes ) > 0 ) {
                $ifOctetsHashRef->{$ifIndex}->{'out'} = $result->{$key};
            }
        } else {
            $logger->warn("error key $key");
        }
    }
    return $ifOctetsHashRef;
}

sub isNewerVersionThan {
    my ( $self, $versionToCompareToString ) = @_;
    my $currentVersion          = $self->getVersion();
    my @detectedOSVersionArray  = split( /\./, $currentVersion );
    my @versionToCompareToArray = split( /\./, $versionToCompareToString );
    my $i                       = 0;
    while ( $i < scalar(@detectedOSVersionArray) ) {
        if ( $detectedOSVersionArray[$i] > $versionToCompareToArray[$i] ) {
            return 1;
        }
        $i++;
    }
    return 0;
}

# TODO move out to a util package
sub generateFakeMac {
    my ($self, $is_voice_vlan, $ifIndex) = @_;
    my $logger = $self->logger;

    # generating a fixed 6 digit string with ifIndex (zero filled)
    my $zero_filled_ifIndex = sprintf('%06d', $ifIndex);
    my $mac_suffix;
    if ($zero_filled_ifIndex !~ /^\d{6}$/) {
         $logger->warn("Unexpected ifIndex to generate a fake MAC for. "
             . "This could cause port-security problems. ifIndex: $zero_filled_ifIndex");
         $mac_suffix = "99:99:99";
    } else {
         $zero_filled_ifIndex =~ /(\d{2})(\d{2})(\d{2})/;
         $mac_suffix = "$1:$2:$3";
    }

    # VoIP will be different than non-VoIP
    return "02:00:" . ( ($is_voice_vlan) ? "01" : "00" ) . ":" . $mac_suffix;
}

# TODO move out to a util package
sub isFakeMac {
    my ( $self, $mac ) = @_;
    return ( $mac =~ /^02:00:00/ );
}

# TODO move out to a util package
sub isFakeVoIPMac {
    my ( $self, $mac ) = @_;
    return ( $mac =~ /^02:00:01/ );
}

=item  getUpLinks - get the list of port marked as uplink in configuration

Returns an array of port ifIndex or -1 on failure

=cut

sub getUpLinks {
    my ($self) = @_;
    my @upLinks;
    my $logger = $self->logger;

    if ( lc(@{ $self->{_uplink} }[0]) eq 'dynamic' ) {
        $logger->warn( "Warning: for switch "
                . $self->{_id}
                . ", 'uplink = Dynamic' in config file but this is not supported !"
        );
        return -1;
    } else {
        @upLinks = @{ $self->{_uplink} };
    }
    return @upLinks;
}

# TODO: what the hell is this supposed to do?
sub getVlanFdbId {
    my ( $self, $vlan ) = @_;
    my $OID_dot1qVlanFdbId = '1.3.6.1.2.1.17.7.1.4.2.1.3.0';    #Q-BRIDGE-MIB
    my $logger = $self->logger;

    return $vlan;
}

sub isIfLinkUpDownTrapEnable {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;
    if ( !$self->connectRead() ) {
        return 0;
    }
    my $OID_ifLinkUpDownTrapEnable = '1.3.6.1.2.1.31.1.1.1.14'; # from IF-MIB
    $logger->trace("SNMP get_request for ifLinkUpDownTrapEnable: $OID_ifLinkUpDownTrapEnable");
    my $result = $self->{_sessionRead}->get_request( -varbindlist => [ "$OID_ifLinkUpDownTrapEnable.$ifIndex" ] );
    return ( exists( $result->{"$OID_ifLinkUpDownTrapEnable.$ifIndex"} )
                && ( $result->{"$OID_ifLinkUpDownTrapEnable.$ifIndex"} ne 'noSuchInstance' )
                && ( $result->{"$OID_ifLinkUpDownTrapEnable.$ifIndex"} == 1 ) );
}

sub setIfLinkUpDownTrapEnable {
    my ( $self, $ifIndex, $enable ) = @_;
    my $logger = $self->logger;

    if ( !$self->isProductionMode() ) {
        $logger->info("not in production mode ... we won't change this port ifLinkUpDownTrapEnable");
        return 1;
    }

    if ( !$self->connectWrite() ) {
        return 0;
    }

    my $OID_ifLinkUpDownTrapEnable = '1.3.6.1.2.1.31.1.1.1.14'; # from IF-MIB
    my $truthValue = $enable ? $SNMP::TRUE : $SNMP::FALSE;

    $logger->trace("SNMP set_request for ifLinkUpDownTrapEnable: $OID_ifLinkUpDownTrapEnable");
    my $result = $self->{_sessionWrite}->set_request( -varbindlist => [
        "$OID_ifLinkUpDownTrapEnable.$ifIndex", Net::SNMP::INTEGER, $truthValue
    ]);

    return ( defined($result) );
}

=item disableIfLinkUpDownTraps

Disables LinkUp / LinkDown SNMP traps on a given ifIndex

=cut

sub disableIfLinkUpDownTraps {
    my ($self, $ifIndex) = @_;

    return $self->setIfLinkUpDownTrapEnable($ifIndex, $FALSE);
}

=item enableIfLinkUpDownTraps

Enables LinkUp / LinkDown SNMP traps on a given ifIndex

=cut

sub enableIfLinkUpDownTraps {
    my ($self, $ifIndex) = @_;

    return $self->setIfLinkUpDownTrapEnable($ifIndex, $TRUE);
}

=item deauthenticateMac - performs wireless deauthentication

mac - mac address to deauthenticate

is_dot1x - set to 1 if special dot1x de-authentication is required

=cut

sub deauthenticateMac {
    my ($self, $mac, $is_dot1x) = @_;
    my $logger = $self->logger;
    my ($switchdeauthMethod, $deauthTechniques) = $self->deauthTechniques($self->{_deauthMethod});
    $self->$deauthTechniques($mac);
}

=item dot1xPortReauthenticate

Forces 802.1x re-authentication of a given ifIndex

ifIndex - ifIndex to force re-authentication on

=cut

sub dot1xPortReauthenticate {
    my ($self, $ifIndex, $mac) = @_;

    return $self->_dot1xPortReauthenticate($ifIndex);
}

=item _dot1xPortReauthenticate

Actual implementation.
Allows callers to refer to this implementation even though someone along the way override the above call.

=cut

sub _dot1xPortReauthenticate {
    my ($self, $ifIndex) = @_;
    my $logger = $self->logger;

    $logger->info("Trying generic MIB to force 802.1x port re-authentication. Your mileage may vary. "
        . "If it doesn't work open a bug report with your hardware type.");

    my $oid_dot1xPaePortReauthenticate = "1.0.8802.1.1.1.1.1.2.1.5"; # from IEEE8021-PAE-MIB

    if (!$self->connectWrite()) {
        return 0;
    }

    $logger->trace("SNMP set_request force dot1xPaePortReauthenticate on ifIndex: $ifIndex");
    my $result = $self->{_sessionWrite}->set_request(-varbindlist => [
        "$oid_dot1xPaePortReauthenticate.$ifIndex", Net::SNMP::INTEGER, 1
    ]);

    if (!defined($result)) {
        $logger->error("got an SNMP error trying to force 802.1x re-authentication: ".$self->{_sessionWrite}->error);
    }

    return (defined($result));
}

=item NasPortToIfIndex

Translate RADIUS NAS-Port into the physical port ifIndex

Default fallback implementation: we just return the NAS-Port as ifIndex.

=cut

sub NasPortToIfIndex {
    my ($self, $nas_port) = @_;
    my $logger = $self->logger;

    $logger->trace("Fallback implementation. Returning NAS-Port as ifIndex: $nas_port");
    return $nas_port;
}

=item handleReAssignVlanTrapForWiredMacAuth

Called when a ReAssignVlan trap is received for a switch-port in Wired MAC Authentication.

Default behavior is to bounce the port

=cut

sub handleReAssignVlanTrapForWiredMacAuth {
    my ($self, $ifIndex, $mac) = @_;
    my $logger = $self->logger;

    # TODO extract that behavior in a method call in pf::role so it can be overridden easily

    $logger->warn("Until CoA is implemented we will bounce the port on VLAN re-assignment traps for MAC-Auth");

    # TODO perform CoA instead (when implemented)
    # actually once CoA will be implemented, we should consider offering the same option to users
    # as we currently do with port-security and VoIP which is bounce or not bounce and suffer consequences
    # this should be a choice exposed in configuration and not hidden in code
    $self->bouncePort($ifIndex);
}

=item extractSsid

Find RADIUS SSID parameter out of RADIUS REQUEST parameters

SSID are not provided by a standardized parameter name so we encapsulate that complexity here.
If your AP is not supported look in /usr/share/freeradius/dictionary* for vendor specific attributes (VSA).

Most standard way we encountered is in Called-Station-Id in the format: "xx-xx-xx-xx-xx-xx:SSID".

We support also:

  "xx:xx:xx:xx:xx:xx:SSID"
  "xxxxxxxxxxxx:SSID"

=cut

sub extractSsid {
    my ($self, $radius_request) = @_;
    my $ssid = $self->extractSSIDFromCalledStationId($radius_request);
    if (defined $ssid) {
        return $ssid;
    }

    $ssid = $self->extractSSIDAltAttribute($radius_request);
    if (defined $ssid) {
        return $ssid;
    }

    my $logger = $self->logger;
    $logger->warn(
        "Unable to extract SSID for module " . ref($self) . ". SSID-based VLAN assignments won't work. "
        . "Please let us know so we can add support for it."
    );
    return;
}

sub extractSSIDFromCalledStationId {
    my ($self, $radius_request) = @_;
    # it's put in Called-Station-Id
    # ie: Called-Station-Id = "aa-bb-cc-dd-ee-ff:Secure SSID" or "aa:bb:cc:dd:ee:ff:Secure SSID"
    if (defined($radius_request->{'Called-Station-Id'})) {
        if ($radius_request->{'Called-Station-Id'} =~ /^
            # below is MAC Address with supported separators: :, - or nothing
            [a-f0-9]{2}[-:]?[a-f0-9]{2}[-:]?[a-f0-9]{2}[-:]?[a-f0-9]{2}[-:]?[a-f0-9]{2}[-:]?[a-f0-9]{2}
            :                                                                                           # : delimiter
            (.*)                                                                                        # SSID
        $/ix) {
            return $1;
        } else {
            my $logger = $self->logger;
            $logger->info("Unable to extract SSID of Called-Station-Id: ".$radius_request->{'Called-Station-Id'});
        }
    }

    return undef;
}

sub extractSSIDAltAttribute {
    my ($self, $radius_request) = @_;
    my $attr = $self->ssidAltAttribute;
    if (!exists $radius_request->{$attr}) {
        return undef;
    }

    my $ssid = $radius_request->{$attr};
    return $ssid;
}

sub ssidAltAttribute {
    'Called-Station-SSID'
}

=item getVoipVSA

Get Voice over IP RADIUS Vendor Specific Attribute (VSA).

=cut

sub getVoipVsa {
    my ($self) = @_;
    my $logger = $self->logger;

    $logger->warn(
        "No RADIUS Vendor Specific Attributes (VSA) for module " . ref($self) . ". "
        . "Phone will not be allowed on the correct untagged VLAN."
    );
    return;
}



=item enablePortConfigAsTrunk - sets port as multi-Vlan port

=cut

sub enablePortConfigAsTrunk {
    my ($self, $mac, $switch_port, $switch_locker_ref, $taggedVlans)  = @_;
    my $logger = $self->logger;

    # switchport mode trunk
    $logger->info("Setting port $switch_port as trunk.");
    if (! $self->setModeTrunk($switch_port, $TRUE)) {
        $logger->error("An error occured while enabling port $switch_port as multi-vlan (trunk)");
    }

    # switchport trunk allowed vlan x,y,z
    $logger->info("Allowing tagged Vlans on port $switch_port");
    if (! $self->setTaggedVlans($switch_port, $switch_locker_ref, split(",", $taggedVlans)) ) {
        $logger->error("An error occured while allowing tagged Vlans on trunk port $switch_port");
    }

    return 1;
}

=item disablePortConfigAsTrunk - sets port as non multi-Vlan port

=cut

sub disablePortConfigAsTrunk {
    my ($self, $switch_port, $switch_locker_ref) = @_;
    my $logger = $self->logger;

    # switchport mode access
    $logger->info("Setting port $switch_port as non trunk.");
    if (! $self->setModeTrunk($switch_port, $FALSE)) {
        $logger->error("An error occured while disabling port $switch_port as multi-vlan (trunk)");
    }

    # no switchport trunk allowed vlan
    # this setting is not necessary but we thought it would ease the reading of the port configuration if we remove
    # all the tagged vlan when they are not in use (port no longer trunk)
    $logger->info("Disabling tagged Vlans on port $switch_port");
    if (! $self->removeAllTaggedVlans($switch_port, $switch_locker_ref)) {
        $logger->warn("An minor issue occured while disabling tagged Vlans on trunk port $switch_port " .
                      "but the port should work.");
    }

    return 1;
}

=item getDeauthSnmpConnectionKey

Handles if deauthentication should be performed against controller or actual network device.
Performs the actual SNMP Write connection and returns sessionWrite hash key to use.

See L<pf::Switch::Dlink::DWS_3026> for a usage example.

=cut

sub getDeauthSnmpConnectionKey {
    my $self = shift;
    my $logger = $self->logger;

    if (defined($self->{_controllerIp}) && $self->{_controllerIp} ne '') {

        $logger->info("controllerIp is set, we will use controller $self->{_controllerIp} to perform deauth");
        return if ( !$self->connectWriteToController() );
        return '_sessionControllerWrite';
    } else {
        return if ( !$self->connectWrite() );
        return '_sessionWrite';
    }
}

#sub ip { my $self = shift; return $self->{_controllerIp} || $self->{_ip}; }

=item radiusDisconnect

Sends a RADIUS Disconnect-Request to the NAS with the MAC as the Calling-Station-Id to disconnect.

Optionally you can provide other attributes as an hashref.

Uses L<pf::util::radius> for the low-level RADIUS stuff.

=cut

# TODO consider whether we should handle retries or not?
sub radiusDisconnect {
    my ($self, $mac, $add_attributes_ref) = @_;
    my $logger = $self->logger();

    # initialize
    $add_attributes_ref = {} if (!defined($add_attributes_ref));

    if (!$self->hasRadiusSecret()) {
        $logger->warn(
            "Unable to perform RADIUS Disconnect-Request on $self->{'_id'}: RADIUS Shared Secret not configured"
        );
        return;
    }

    $logger->info("deauthenticating");

    # Where should we send the RADIUS Disconnect-Request?
    # to network device by default
    my $send_disconnect_to = $self->{'_ip'};
    my $nas_ip_address = $self->{_switchIp};
    # but if controllerIp is set, we send there
    if (defined($self->{'_controllerIp'}) && $self->{'_controllerIp'} ne '') {
        $logger->info("controllerIp is set, we will use controller $self->{_controllerIp} to perform deauth");
        $send_disconnect_to = $self->{'_controllerIp'};
    }
    # allowing client code to override where we connect with NAS-IP-Address
    if ( defined($add_attributes_ref->{'NAS-IP-Address'}) && $add_attributes_ref->{'NAS-IP-Address'} ne '' ) {
        $logger->info("'NAS-IP-Address' additionnal attribute is set. Using it '" . $add_attributes_ref->{'NAS-IP-Address'} . "' to perform deauth");
        $send_disconnect_to = $add_attributes_ref->{'NAS-IP-Address'};
    }

    my $response;
    try {
        # handleRadiusDisconnect sends it to the disconnectPort of the switch
        my $connection_info = $self->radius_deauth_connection_info($send_disconnect_to);

        # transforming MAC to the expected format 00-11-22-33-CA-FE
        $mac = uc($mac);
        $mac =~ s/:/-/g;

        # Standard Attributes
        my $attributes_ref = {
            'Calling-Station-Id' => $mac,
            'NAS-IP-Address' => $send_disconnect_to,
        };

        # merging additional attributes provided by caller to the standard attributes
        $attributes_ref = { %$attributes_ref, %$add_attributes_ref };

        $response = $self->handleRadiusDisconnect($connection_info, $attributes_ref);
    } catch {
        chomp;
        $logger->warn("Unable to perform RADIUS Disconnect-Request: $_");
        $logger->error("Wrong RADIUS secret or unreachable network device...") if ($_ =~ /^Timeout/);
    };
    return if (!defined($response));

    return $TRUE if ( ($response->{'Code'} eq 'Disconnect-ACK') || ($response->{'Code'} eq 'CoA-ACK') );

    $logger->warn(
        "Unable to perform RADIUS Disconnect-Request."
        . ( defined($response->{'Code'}) ? " $response->{'Code'}" : 'no RADIUS code' ) . ' received'
        . ( defined($response->{'Error-Cause'}) ? " with Error-Cause: $response->{'Error-Cause'}." : '' )
    );
    return;
}

=item returnRadiusAccessAccept

Prepares the RADIUS Access-Accept response for the network device.

Default implementation.

=cut

sub returnRadiusAccessAccept {
    my ($self, $args) = @_;
    my $logger = $self->logger();

    my $radius_reply_ref = {};

    # should this node be kicked out?
    my $kick = $self->handleRadiusDeny($args);
    return $kick if (defined($kick));

    my $role = "";
    if ( (!$args->{'wasInline'} || ($args->{'wasInline'} && $args->{'vlan'} != 0) ) && isenabled($self->{_VlanMap})) {
        if(defined($args->{'vlan'}) && $args->{'vlan'} ne "" && $args->{'vlan'} ne 0){
            $logger->info("(".$self->{'_id'}.") Added VLAN $args->{'vlan'} to the returned RADIUS Access-Accept");
            $radius_reply_ref = {
                'Tunnel-Medium-Type' => $RADIUS::ETHERNET,
                'Tunnel-Type' => $RADIUS::VLAN,
                'Tunnel-Private-Group-ID' => $args->{'vlan'} . "",
            };
        }
        else {
            $logger->debug("(".$self->{'_id'}.") Received undefined VLAN. No VLAN added to RADIUS Access-Accept");
        }
    }

    if ( isenabled($self->{_RoleMap}) && $self->supportsRoleBasedEnforcement()) {
        $logger->debug("Network device (".$self->{'_id'}.") supports roles. Evaluating role to be returned");
        if ( defined($args->{'user_role'}) && $args->{'user_role'} ne "" ) {
            $role = $self->getRoleByName($args->{'user_role'});
        }
        # With Push ACLs the ACLs of the role are in the switch configuration
        # under the name of the role, which the reply names, unless the reply
        # carries an access list that replaces them (the one of the switch
        # entry, the bypass ACLs of the node)
        my $pushed;
        if ($self->usePushACLs && exists $ConfigRoles{$args->{'user_role'}} && !$self->replyAccessListReplacesRole($args)) {
            $role = $args->{'user_role'};
            $pushed = 1;
        }
        my %role_attributes = (defined($role) && $role ne "")
            ? ($pushed ? $self->returnPushAclsRoleAttributes($role) : $self->returnRoleAttributes($role))
            : ();
        if (%role_attributes) {
            $radius_reply_ref = {
                %$radius_reply_ref,
                %role_attributes,
            };
            $logger->info(
                "(".$self->{'_id'}.") Added role $role (" . join(', ', map { "$_=$role_attributes{$_}" } sort keys %role_attributes) . ") to the returned RADIUS Access-Accept"
            );
        }
        else {
            $logger->debug("(".$self->{'_id'}.") Received undefined role. No Role added to RADIUS Access-Accept");
        }
    }

    my $status = $RADIUS::RLM_MODULE_OK;
    if (!isenabled($args->{'unfiltered'})) {
        my $filter = pf::access_filter::radius->new;
        my $rule = $filter->test('returnRadiusAccessAccept', $args);
        ($radius_reply_ref, $status) = $filter->handleAnswerInRule($rule,$args,$radius_reply_ref);
    }

    return [$status, %$radius_reply_ref];
}

=item returnRoleAttributes

Return the specific role attribute of the switch.

=cut

sub returnRoleAttributes {
    my ($self, $role) = @_;
    return ($self->returnRoleAttribute() => $role);
}


=item returnPushAclsRoleAttributes

The role attributes that name a role whose ACLs Push ACLs put in the switch
configuration, or an empty list to name no role. By default the push names it
after the role, and the attributes are those of L</returnRoleAttributes>.

=cut

sub returnPushAclsRoleAttributes {
    my ($self, $role) = @_;
    return $self->returnRoleAttributes($role);
}

=item returnVpnRoleAttributes

Return the specific Vpn role attribute of the switch.

=cut

sub returnVpnRoleAttributes {
    my ($self, $role) = @_;
    return ($self->returnVpnRoleAttribute() => $role);
}

=item handleRadiusDeny

Return RLM_MODULE_USERLOCK if the vlan id is -1

=cut

sub handleRadiusDeny {
    my ($self, $args) =@_;
    my $logger = $self->logger();

    if (( defined($args->{'vlan'}) && $args->{'vlan'} eq "-1" ) || ( defined($args->{'user_role'}) && $args->{'user_role'} eq $REJECT_ROLE )) {
        $logger->info("According to rules in fetchRoleForNode this node must be kicked out. Returning USERLOCK");
        $self->disconnectRead();
        $self->disconnectWrite();
        return [ $RADIUS::RLM_MODULE_USERLOCK, ('Reply-Message' => "This node is not allowed to use this service") ];
    }
    return undef;
}

=item deauthTechniques

Return the reference to the deauth technique or the default deauth technique.

=cut

sub deauthTechniques {
    my ($self, $method) = @_;
    my $logger = $self->logger;
    my $default = $SNMP::SNMP;
    my %tech = (
        $SNMP::SNMP => 'deauthenticateMacDefault',
    );

    if (!defined($method) || !defined($tech{$method})) {
        $method = $default;
    }
    return $method,$tech{$method};
}

=item supporteddeauthTechniques

return Default Deauthentication Method

=cut

sub supporteddeauthTechniques {
    my ( $self ) = @_;

    my %tech = (
        'Default' => 'deauthenticateMacDefault',
    );
    return %tech;
}

=item deauthenticateMacDefault

return Default Deauthentication Default technique

=cut

sub deauthenticateMacDefault {
    my ( $self ) = @_;
    my $logger = $self->logger;

    $logger->warn("Unimplemented! First, make sure your configuration is ok. "
        . "If it is then we don't support your hardware. Open a bug report with your hardware type.");
    return $FALSE;
}

=item GetIfIndexByNasPortId

return IfIndexByNasPortId

=cut

sub getIfIndexByNasPortId {
    my ($self ) = @_;
    return $FALSE;
}

=item wiredeauthTechniques

Return the reference to the deauth technique or the default deauth technique.

=cut

sub wiredeauthTechniques {
    my ($self, $method, $connection_type) = @_;
    my $logger = $self->logger;
    if ($connection_type == $WIRED_802_1X) {
        my $default = $SNMP::SNMP;
        my %tech = (
            $SNMP::SNMP => 'dot1xPortReauthenticate',
        );

        if (!defined($method) || !defined($tech{$method})) {
            $method = $default;
        }
        return $method,$tech{$method};
    }
    if ($connection_type == $WIRED_MAC_AUTH) {
        my $default = $SNMP::SNMP;
        my %tech = (
            $SNMP::SNMP => 'handleReAssignVlanTrapForWiredMacAuth',
        );

        if (!defined($method) || !defined($tech{$method})) {
            $method = $default;
        }
        return $method,$tech{$method};
    }
}

sub synchronize_locationlog {
    my ( $self, $ifIndex, $vlan, $mac, $voip_status, $connection_type, $connection_sub_type, $user_name, $ssid, $stripped_user_name, $realm, $role, $ifDesc, $teap_username, $teap_machinename) = @_;
    locationlog_synchronize($self->{_id},$self->{_ip},$self->{_switchMac}, $ifIndex, $vlan, $mac, $voip_status, $connection_type, $connection_sub_type, $user_name, $ssid, $stripped_user_name, $realm, $role, $ifDesc, $self->{_switch_id}, $self->isMultiAuthPort(), $teap_username, $teap_machinename);
}


=item extractVLAN

Extract VLAN from the radius attributes.

=cut

sub extractVLAN {
    my ($self, $radius_request) = @_;
    my $logger = $self->logger();
    $logger->warn("Not implemented");
    return;
}

=item parseRequest

Takes FreeRADIUS' RAD_REQUEST hash and process it to return
NAS Port type (Ethernet, Wireless, etc.)
Network Device IP
EAP
MAC
NAS-Port (port)
User-Name

=cut

sub parseRequest {
    my ( $self, $radius_request ) = @_;

    my $client_mac      = ref($radius_request->{'Calling-Station-Id'}) eq 'ARRAY'
                           ? clean_mac($radius_request->{'Calling-Station-Id'}[0])
                           : clean_mac($radius_request->{'Calling-Station-Id'});
    my $user_name       = $self->parseRequestUsername($radius_request);
    my $nas_port_type   = ( defined($radius_request->{'NAS-Port-Type'}) ? $radius_request->{'NAS-Port-Type'} : ( defined($radius_request->{'Called-Station-SSID'}) ? "Wireless-802.11" : undef ) );
    my $port            = $radius_request->{'NAS-Port'};
    my $eap_type        = ( exists($radius_request->{'EAP-Type'}) ? $radius_request->{'EAP-Type'} : 0 );
    my $nas_port_id     = ( defined($radius_request->{'NAS-Port-Id'}) ? $radius_request->{'NAS-Port-Id'} : undef );
    if (ref($port) eq 'ARRAY') {
        $port = $port->[0];
    }

    return ($nas_port_type, $eap_type, $client_mac, $port, $user_name, $nas_port_id, undef, $nas_port_id);
}

=item parseRequestUsername

Parse the username from the RADIUS request

=cut

sub parseRequestUsername {
    my ($self, $radius_request) = @_;
    if (isenabled($Config{radius_configuration}{normalize_radius_machine_auth_username})) {
        if ($radius_request->{'User-Name'} =~ /^host\//) {
            if (exists($radius_request->{'TLS-Client-Cert-Common-Name'})) {
                return $radius_request->{'User-Name'};
            }
        }
    }
    foreach my $attribute (@{$Config{radius_configuration}{username_attributes}}) {
        if(exists($radius_request->{$attribute})) {
            my $user_name = $radius_request->{$attribute};
            get_logger->debug("Extracting username '$user_name' from RADIUS attribute $attribute");
            return $user_name;
        }
    }
}


=item parseVPNRequest

Takes FreeRADIUS' RAD_REQUEST hash and process it to return
NAS Port type
Network Device IP
EAP
NAS-Port (port)
User-Name

=cut

sub parseVPNRequest {
    my ( $self, $radius_request ) = @_;
    my $logger = $self->logger;

    my $client_ip       = ref($radius_request->{'Calling-Station-Id'}) eq 'ARRAY'
                           ? clean_ip($radius_request->{'Calling-Station-Id'}[0])
                           : clean_ip($radius_request->{'Calling-Station-Id'});

    my $user_name       = $self->parseRequestUsername($radius_request);
    my $nas_port_type   = $radius_request->{'NAS-Port-Type'};
    my $port            = $radius_request->{'NAS-Port'};
    my $eap_type        = ( exists($radius_request->{'EAP-Type'}) ? $radius_request->{'EAP-Type'} : 0 );
    my $nas_port_id     = ( defined($radius_request->{'NAS-Port-Id'}) ? $radius_request->{'NAS-Port-Id'} : undef );

    return ($nas_port_type, $eap_type, undef, $port, $user_name, $nas_port_id, undef, $nas_port_id);
}

=item getAcceptForm

Get the accept form that will trigger the device registration on the switch

=cut

sub getAcceptForm {
    my ( $self, $mac, $destination_url, $portalSession ) = @_;
    my $logger = $self->logger();
    $logger->error("This function is not implemented.");
    return;
}

=item parseExternalPortalRequest

Parse external portal request using URI and it's parameters then return an hash reference with the appropriate parameters

See L<pf::web::externalportal::handle>

=cut

sub parseExternalPortalRequest {
    my ( $self, $r, $req ) = @_;
    my $logger = $self->logger;
    $logger->error("This function is not implemented.");
    return;
}

=item parseTrap

Unimplemented base method meant to be overriden in switches that support SNMP trap based methods.

=cut

sub parseTrap {
    my $self   = shift;
    my $logger = $self->logger();
    $logger->warn("SNMP trap handling not implemented for this type of switch.");
    my $trapHashRef;
    $trapHashRef->{'trapType'} = 'unknown';
    return $trapHashRef;
}

=item identifyConnectionType

Used to override L<pf::Connection::identifyType> behavior if needed on a per switch module basis.

=cut

sub identifyConnectionType {
    my ( $self, $radius_request ) = @_;
    my $logger = get_logger();

    return;
}

=item disableMABByIfIndex

Disables mac authentication bypass on the specified port

=cut

sub disableMABByIfIndex {
    my ($self, $ifIndex) = @_;
    my $logger = $self->logger();
    $logger->error("This function is unimplemented.");
    return 0;
}

=item enableMABByIfIndex

Enables mac authentication bypass on the specified port

=cut

sub enableMABByIfIndex {
    my ($self, $ifIndex) = @_;
    my $logger = $self->logger();
    $logger->error("This function is unimplemented.");
    return 0;
}

=item deauth_source_ip

Computes which IP should be used as source IP address for the deauthentication

Takes into account the active/active clustering and centralized deauth

=cut

sub deauth_source_ip {
    my ($self,$dst_ip,$using_connector) = @_;
    my $logger = $self->logger();
    $dst_ip = $self->resolve_deauth_host($dst_ip, $using_connector);
    unless (defined($dst_ip) && (Net::IP::ip_is_ipv4($dst_ip) || Net::IP::ip_is_ipv6($dst_ip))) {
        # (no defined-or operator here: the Switch source filter used below doesn't parse it)
        $logger->warn("No route can be looked up for the deauthentication destination " . (defined($dst_ip) ? $dst_ip : 'undef') . ", using 0.0.0.0");
        return "0.0.0.0";
    }
    my $chi = pf::CHI->new(namespace => 'route_int');
    my $int = $chi->compute($dst_ip, sub {
                                         my @interface_src = split(" ", safe_pf_run(qw(sudo ip route get), $dst_ip));
                                         if ($interface_src[1] eq 'via') {
                                             return $interface_src[4];
                                         } else {
                                             return $interface_src[2];
                                         }
                                      }
                           );
    if (defined($Config{ 'interface ' . $int })) {
        if($cluster_enabled && !$using_connector){
            return (isenabled($Config{active_active}{centralized_deauth}) && isenabled($Config{active_active}{use_vip_for_deauth})) ?
                pf::cluster::cluster_ip($int) :
                pf::cluster::current_server->{"interface $int"}->{ip};
        }
        else {
            return $Config{ 'interface ' . $int }{'vip'} || $Config{ 'interface ' . $int }{'ip'}
        }
    } else {
        $logger->warn("Interface $int has not been found in the configuration, using 0.0.0.0");
        return "0.0.0.0";
    }
}

=item logger

Return the current logger for the switch

=cut

sub logger {
    my ($proto) = @_;
    return get_logger( ref($proto) || $proto );
}

=item cache

Return the cache for the namespace switch

=cut

sub cache {
   my ($self) = @_;
   return pf::CHI->new( namespace => 'switch' );
}

=item cache_distributed

Returns the distributed cache for the switch namespace

=cut

sub cache_distributed {
    my ( $self ) = @_;
    return pf::CHI->new( namespace => 'switch_distributed' );
}

=item radius_cache_distributed

Returns the radius distributed cache for the switch namespace

=cut

sub radius_cache_distributed {
    my ( $self ) = @_;
    return pf::CHI->new( namespace => 'radius' );
}

=item setRadiusSession

Create a radius session id.

=cut

sub setRadiusSession {
    my($self, $args) = @_;
    my $session_id;
    if (exists($args->{'id_session'})) {
        $session_id = $args->{'id_session'};
    } else {
        my $acl_part = $args->{acl} ? join(".", map { ref eq 'ARRAY' ? @$_ : $_ } @{$args->{acl}}) : "";
        my $stringToHash = join('.', grep { $_ ne "" } ($args->{'switch'}->{'_id'}, $acl_part));
        $session_id = substr(sha512_hex($stringToHash), 0, 6);
    }
    my $chi = $self->radius_cache_distributed;
    $chi->set($session_id,{
        client_mac => (defined $args->{'mac'} ? $args->{'mac'}
                       : defined $args->{'client_mac'} ? $args->{'client_mac'}
                       : ''),
        wlan => $args->{'ssid'},
        switch_id => (
            defined($args->{'switch'}->{'_id'}) ? $args->{'switch'}->{'_id'}
            : defined($args->{'switch_id'}) ? $args->{'switch_id'}
            : ''),
        acl => exists($args->{'acl'}) ? $args->{acl} : (),
        acl_num => exists($args->{'acl_num'}) ? $args->{'acl_num'} : (),
        id_session => $session_id,
    }, { expires_in => 30 });
    return $session_id;
}

=item returnAuthorizeWrite

Return radius attributes to allow write access

=cut

sub returnAuthorizeWrite {
    my ($self, $args) = @_;
    my $radius_reply_ref = {};
    my $status = $RADIUS::RLM_MODULE_FAIL;
    my $msg = "PacketFence does not support this switch for read/write access login";
    $self->logger->info($msg);
    $radius_reply_ref->{'Reply-Message'} = $msg;
    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test('returnAuthorizeWrite', $args);
    if (defined($rule)) {
        ($radius_reply_ref, $status) = $filter->handleAnswerInRule($rule,$args,$radius_reply_ref);
    }
    return [$status, %$radius_reply_ref];

}

=item returnAuthorizeRead

Return radius attributes to allow read access

=cut

sub returnAuthorizeRead {
    my ($self, $args) = @_;
    my $radius_reply_ref ={};
    my $status = $RADIUS::RLM_MODULE_FAIL;
    my $msg = "PacketFence does not support this switch for read access login";
    $self->logger->info($msg);
    $radius_reply_ref->{'Reply-Message'} = $msg;
    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test('returnAuthorizeRead', $args);
    if (defined($rule)) {
        ($radius_reply_ref, $status) = $filter->handleAnswerInRule($rule,$args,$radius_reply_ref);
    }
    return [$status, %$radius_reply_ref];
}


=head2 returnAuthorizeProbe

Return radius attributes to allow probe access (Test if RADIUS is up)

=cut

sub returnAuthorizeProbe {
    my ($self, $args) = @_;
    my $logger = $self->logger;
    my $radius_reply_ref;
    my $status;
    $radius_reply_ref->{'Reply-Message'} = "Switch probe granted by PacketFence";
    $logger->info("User $args->{'user_name'} logged in $args->{'switch'}{'_id'} for probe test");
    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test('returnAuthorizeProbe', $args);
    ($radius_reply_ref, $status) = $filter->handleAnswerInRule($rule,$args,$radius_reply_ref);
    return [$status, %$radius_reply_ref];
}

=item setSession

Create a session id and save in in the locationlog.

=cut

sub setSession {
    my($self, $args) = @_;
    my $mac = $args->{'mac'};
    my $session_id = generate_session_id(6);
    my $chi = pf::CHI->new(namespace => 'httpd.portal');
    $chi->set($session_id,{
        client_mac => $mac,
        wlan => $args->{'ssid'},
        switch_id => $args->{'switch'}->{'_id'},
    });
    pf::locationlog::locationlog_set_session($mac, $session_id);
    return $session_id;
}

=item shouldUseCoA

Check if switch should use CoA

=cut

sub shouldUseCoA {
    my ($self, $args) = @_;
    # Roles are configured and the user should have one
    return (defined($args->{role}) && (isenabled($self->{_RoleMap}) || isenabled($self->{_UrlMap}) || isenabled($self->{_VpnMap})) && isenabled($self->{_useCoA}));
}

=item shouldUseConnectorForRadiusDeauth

Check if switch should use CoA

=cut

sub shouldUseConnectorForRadiusDeauth {
    my ($self) = @_;
    return isenabled($self->{_radiusDeauthUseConnector});
}

=item getRelayAgentInfoOptRemoteIdSub

Return the RelayAgentInfoOptRemoteIdSub to match with switch mac in dhcp option 82.
In this case this is not supported on this switch and we return undef

=cut

sub getRelayAgentInfoOptRemoteIdSub {
    my($self) = @_;
    return undef;
}

=item externalPortalEnforcement

Evaluate wheter or not external portal enforcement is available on requested network equipment

=cut

sub externalPortalEnforcement {
    my ( $self ) = @_;
    my $logger = pf::log::get_logger;

    return $TRUE if ( $self->supportsExternalPortal && isenabled($self->{_ExternalPortalEnforcement}) );

    $logger->info("External portal enforcement either not supported '" . $self->supportsExternalPortal . "' or not configured '" . $self->{_ExternalPortalEnforcement} . "' on network equipment '" . $self->{_id} . "'");
    return $FALSE;
}

=item handleTrap

Trap handling logic

=back

=head1 Methods for trap handling

=over

=item normalizeTrap

Normalize a trap to the packetfence internal format.

Example

  {
    trapType => 'up',
    trapIfIndex => 1,
  }

The minimum information needed for the normalized trap data is the trapType
If a trap cannot be normalized then trapType will be set to 'unknown'

=cut

sub normalizeTrap {
    my ($self, $trapInfo) = @_;
    my $normalizer = $self->findTrapNormalizer($trapInfo);
    if ($normalizer) {
        return $self->$normalizer($trapInfo);
    }
    return {trapType => 'unknown'};
}

=item findTrapNormalizer

find the method to be used for normalizing a trap

=cut

sub findTrapNormalizer {
    my ($self, $trapInfo) = @_;
    my ($pdu, $variables) = @$trapInfo;
    my $snmpTrapOID =  $self->findTrapOID($variables);
    return undef unless $snmpTrapOID;
    if (exists $TRAP_NORMALIZERS{$snmpTrapOID}) {
        return $TRAP_NORMALIZERS{$snmpTrapOID};
    }
    return $self->_findTrapNormalizer($snmpTrapOID, $pdu, $variables);
}

=item _findTrapNormalizer

The method for a pf::Switch subclass to override in order to find the trap normalizer method

=cut

sub _findTrapNormalizer {
    return undef;
}

=item linkDownTrapNormalizer

The trap normalizer for the linkDown trap

=cut

sub linkDownTrapNormalizer {
    my ($self, $trapInfo) = @_;
    return {
        trapType => 'down',
        trapIfIndex => $self->getIfIndexFromTrap($trapInfo->[1]),
    };
}

=item linkUpTrapNormalizer

The trap normalizer for the linkUp trap

=cut

sub linkUpTrapNormalizer {
    my ($self, $trapInfo) = @_;
    return {
        trapType => 'up',
        trapIfIndex => $self->getIfIndexFromTrap($trapInfo->[1]),
    };
}

=item dot11DeauthenticateTrapNormalizer

The trap normalizer for the dot11Deauthenticate trap

=cut

sub dot11DeauthenticateTrapNormalizer {
    my ($self, $trapInfo) = @_;
    return {
        trapType => 'dot11Deauthentication',
        trapMac => $self->getMacFromTrapVariablesForOIDBase($trapInfo->[1], '.1.2.840.10036.1.1.1.18.')
    };
}

=item findTrapVarWithBase

find the trap variables that start with an OID

=cut

sub findTrapVarWithBase {
    my ($self, $variables, $base) = @_;
    return grep { $_->[0] =~ /^\Q$base\E/ } @$variables;
}

=item getIfIndexFromTrap

get the IfIndex from a trap

=cut

sub getIfIndexFromTrap {
    my ($self, $variables) = @_;
    my @indexes = $self->findTrapVarWithBase($variables,".1.3.6.1.2.1.2.2.1.1");
    return undef unless @indexes;
    return undef unless $indexes[0][1] =~ /(INTEGER|Gauge32): (\d+)/;
    return $2;
}

=item findTrapOID

find the traps notification type OID

=cut

sub findTrapOID {
    my ($self, $variables) = @_;
    my $variable = first { $_->[0] eq '.1.3.6.1.6.3.1.1.4.1.0'} @$variables;
    return undef unless $variable;
    $variable->[1] =~ /OID: (.*)/;
    return $1;
}

=item getMacFromTrapVariablesForOIDBase

Get a mac from a trap variable based of it's OID

=cut

sub getMacFromTrapVariablesForOIDBase {
    my ($self, $variables, $base) = @_;
    my ($variable) = $self->findTrapVarWithBase($variables, $base);
    return undef unless $variable;
    return $self->extractMacFromVariable($variable);
}

=item extractMacFromVariable

extract the mac address from a trap variable

=cut

sub extractMacFromVariable {
    my ($self, $variable) = @_;
    return undef unless $variable->[1] =~ /$SNMP::MAC_ADDRESS_FORMAT/;
    return parse_mac_from_trap($1);
}

=item TO_JSON

TO_JSON

=cut

sub TO_JSON {
    my ($self) = @_;
    my %data = %$self;
    delete @data{qw(_sessionRead _sessionWrite _sessionControllerWrite)};
    return \%data;
}

=item handleTrap

A hook for switch specific trap handling
If a true value is returned then the trap will be handled using the default logic.

=cut

sub handleTrap { 1 }


=item getExclusiveLock

Get an exclusive lock for the switch

=cut

sub getExclusiveLock {
    my ($self, $nonblock) = @_;
    return $self->getExclusiveLockForScope('', $nonblock);
}

=item getExclusiveLockForScope

Get an exclusive lock for the switch for a particular scope

=cut

sub getExclusiveLockForScope {
    my ($self, $scope, $nonblock) = @_;
    my $fh;
    my $filename = "$control_dir/switch:$self->{_id}:$scope";
    unless (open($fh, ">", $filename)) {
        $self->logger("Cannot open $filename: $!");
        return undef;
    }
    my $fs = File::FcntlLock->new(
        l_type   => F_WRLCK,
        l_whence => SEEK_SET,
        l_start => 0,
        l_len => 0,
    );
    my $type = $nonblock ? F_SETLK : F_SETLKW;
    my $result;
    1 while(!defined($result = $fs->lock($fh, $type)) && $! == EINTR);
    unless (defined $result) {
        $self->logger("Error getting lock on $filename: $!");
        return undef;
    }
    return $fh;
}

=item getLldpLocPortDesc

Query the switch for lldpLocPortDesc table and cache the result

=cut

sub getLldpLocPortDesc {
    my ( $self ) = @_;
    # here's what we are getting here. Looking for the last element of the OID: lldpRemLocalPortNum
    # iso.0.8802.1.1.2.1.3.7.1.4.10 = STRING: "FastEthernet1/0/8"
    # iso.0.8802.1.1.2.1.3.7.1.4.11 = STRING: "FastEthernet1/0/9"
    # iso.0.8802.1.1.2.1.3.7.1.4.12 = STRING: "FastEthernet1/0/10"
    # iso.0.8802.1.1.2.1.3.7.1.4.13 = STRING: "FastEthernet1/0/11"
    return $self->_getLldpLocPortTable($OID_lldpLocPortDesc, 'lldpLocPortDesc');
}

=item getLldpLocPortId

Query the switch for lldpLocPortId table and cache the result

Some switches fill lldpLocPortDesc with the interface description set by the
administrator (Arista EOS), so the port name is only found in lldpLocPortId.

=cut

sub getLldpLocPortId {
    my ( $self ) = @_;
    # iso.0.8802.1.1.2.1.3.7.1.3.1 = STRING: "Ethernet1"
    return $self->_getLldpLocPortTable($OID_lldpLocPortId, 'lldpLocPortId');
}

=item _getLldpLocPortTable

Walk one column of lldpLocPortTable, through the distributed cache

=cut

sub _getLldpLocPortTable {
    my ( $self, $oid, $name ) = @_;
    my $logger = $self->logger;

    # if can't SNMP read abort
    return if ( !$self->connectRead() );

    $logger->trace("SNMP get_table for $name: $oid");
    # A max-repetitions of 1 makes Net::SNMP walk with get-next requests
    # instead of get-bulk ones, which tend to return empty results when the
    # response is too big. SNMPv1 has no get-bulk and Net::SNMP refuses the
    # argument there, so only pass it for v2c and v3.
    my @args = ( -baseoid => $oid );
    push @args, -maxrepetitions => 1 if ( ($self->{_SNMPVersion} // '') ne '1' );
    my $cache = $self->cache_distributed;
    return $cache->compute($self->{'_id'} . "-" . $oid, sub { $self->{_sessionRead}->get_table(@args) } );
}

=item ifIndexToLldpLocalPort

Translate an ifIndex into an LLDP Local Port number.

We look up the interface ifDescr, then its ifName, first in the
lldpLocPortId table and then in the lldpLocPortDesc table.

=cut

sub ifIndexToLldpLocalPort {
    my ( $self, $ifIndex ) = @_;
    my $logger = $self->logger;

    # if can't SNMP read abort
    return if ( !$self->connectRead() );

    my %seen;
    my @names = grep { defined($_) && $_ ne '' && !$seen{$_}++ } ($self->getIfDesc($ifIndex), $self->getIfName($ifIndex));
    return if (!@names);

    # The port ID is the interface name on the switches that send one; the
    # description can be set by the administrator (Arista EOS) and repeat the
    # name of another port, e.g. an uplink described after its peer port.
    foreach my $table ([$OID_lldpLocPortId, 'getLldpLocPortId'], [$OID_lldpLocPortDesc, 'getLldpLocPortDesc']) {
        my ($oid, $getter) = @$table;
        my $result = $self->$getter() || {};
        foreach my $name (@names) {
            my @ports;
            foreach my $entry ( keys %{$result} ) {
                next if ( !defined($result->{$entry}) || $result->{$entry} ne $name );
                push @ports, $1 if ( $entry =~ /^\Q$oid\E\.([0-9]+)$/ );
            }
            # An administrator description can repeat another port name, so
            # only trust a match that points at a single port.
            return $ports[0] if (@ports == 1);
        }
    }

    $logger->debug("No LLDP local port found for ifIndex $ifIndex (" . join(', ', @names) . ")");
    # nothing found
    return;
}

=item invalidate_distributed_cache

Invalidate the distributed cache for a given switch object

=cut

sub invalidate_distributed_cache {
    my ( $self ) = @_;
    my $logger = $self->logger;

    $logger->info("Invalidating distributed switch cache for switch '" . $self->{_id} . "'");

    if ( $self->{_id} =~ /\// ) {
        $logger->info("Processing switch range '" . $self->{_id} . "'");
        my $ip = new Net::IP($self->{_id});
        do {
            $logger->info("Invalidating distributed switch cache for switch '" . $ip->ip() . "' part of switch range '" . $self->{_id} . "'");
            $self->remove_switch_from_cache($ip->ip());
        } while (++$ip);
    } else {
        $self->remove_switch_from_cache($self->{_id});
    }
}

=item remove_switch_from_cache

Remove all switch distributed cache keys for a given switch

=cut

sub remove_switch_from_cache {
    my ( $self, $key ) = @_;
    my $logger = $self->logger;

    my $cache = $self->cache_distributed;
    my @cache_content = $cache->get_keys();

    foreach ( @cache_content ) {
        $cache->remove($_) if $_ =~ /^$key-/;
    }
}

=item isMacInAddressTableAtIfIndex

isMacInAddressTableAtIfIndex

=cut

sub isMacInAddressTableAtIfIndex {
    my ($self) = @_;
    my $logger = $self->logger;
    $logger->warn("isMacInAddressTableAtIfIndex is not supported or implemented for this switch");

    return 0;
}

=head2 getCiscoAvPairAttribute

getCiscoAvPairAttribute

=cut

sub getCiscoAvPairAttribute {
    my ($self, $radius_request, $attr) = @_;
    my $logger = $self->logger;
    my $avpair = listify($radius_request->{'Cisco-AVPair'} // []);
    foreach my $ciscoAVPair (@{$avpair}) {
        $logger->trace("Cisco-AVPair: $ciscoAVPair $attr");
        if ($ciscoAVPair =~ /^\Q$attr\E=([\s\S]*)/ig) {
            return $1;
        } else {
            $logger->info("Unable to extract $attr of Cisco-AVPair: $ciscoAVPair");
        }
    }

    $logger->warn(
        "Unable to extract $attr for module " . ref($self) . ". SSID-based VLAN assignments won't work. "
        . "Make sure you enable Vendor Specific Attributes (VSA) on the AP if you want them to work."
    );

    return ;
}

=head2 generateACLFromTemplate

Generate an ACL from a template

=cut

sub generateACLFromTemplate {
    my ($self, $t, $args) = @_;

    for my $k (qw(src_host src_port dst_host dst_port)) {
        $args->{$k} //= "";
    }

    my $acl = pf::mini_template->new($t)->process($args);

    # remove double spaces to cleanup ACL
    $acl =~ s/  / /g;
    return $acl;
}

sub aclTemplate { $DEFAULT_ACL_TEMPLATE }

=head2 generateACL

Generate an ACL using the default template

=cut

sub generateACL {
    my ($self, $args) = @_;
    return $self->generateACLFromTemplate($self->aclTemplate, $args);
}

sub canDoCliAccess {
    my ($self) = @_;
    return isenabled($self->{_cliAccess});
}

sub fingerbank_dynamic_acl {
    my ($self, $mac) = @_;
    my $logger = $self->logger;

    my @acls;

    # Always allow access to DHCP and DNS
    push @acls, $self->generateACL({allow => 1, proto => "udp", dst_port => 67});
    push @acls, $self->generateACL({allow => 1, proto => "udp", dst_port => 68});
    push @acls, $self->generateACL({allow => 1, proto => "udp", dst_port => 53});
    push @acls, $self->generateACL({allow => 1, proto => "tcp", dst_port => 53});

    my $hosts_ports = pf::fingerbank::get_hosts_ports($mac);
    for my $host_port (@$hosts_ports) {
        my $host;
        my $port;
        if($host_port =~ /(.+):([0-9]+|\*)$/) {
            $host = $1;
            $port = $2;
            my $args = {allow => 1};
            my @protos;

            if($port ne "*") {
                $args->{dst_port} = $port;
                @protos = ("tcp", "udp");
            }
            else {
                @protos = ("ip");
            }

            for my $proto (@protos) {
                $args->{proto} = $proto;
                if($host ne "*") {
                    my $addresses = resolve($host);
                    next unless defined($addresses);
                    for my $addr (@$addresses) {
                        $args->{dst_host} = $addr;
                        push @acls, $self->generateACL($args);
                    }
                }
                else {
                    push @acls, $self->generateACL($args);
                }
            }
        }
        else {
            $logger->warn("Ignoring invalid Fingerbank host/port entry '$host_port'");
        }
    }

    return \@acls;
}

=head2 find_user_by_psk

Attempts to find a local user by matching the PSK to the attributes in the RADIUS request

=cut

sub find_user_by_psk {
    my ($self, $radius_request) = @_;
    $self->logger->debug("Unbound DPSK not implemented for this switch module");
    return undef;
}

=head2 resolve_deauth_host

Returns the IPv4 address to use to reach the given deauthentication host.
IP addresses are returned unchanged.
A hostname (e.g. a controllerIp configured as a FQDN) is resolved to its first IPv4 address
by the local resolver. When the local resolver can't resolve it and the deauthentication can
go through a pfconnector, it is resolved through pfdns-connector (a controller behind a remote
connector may only be known at the remote site).
If the hostname cannot be resolved, it is returned unchanged.

=cut

sub resolve_deauth_host {
    my ($self, $host, $use_connector) = @_;
    return $host if !defined($host) || $host eq '' || Net::IP::ip_is_ipv4($host) || Net::IP::ip_is_ipv6($host);
    my (undef, undef, undef, undef, @addresses) = gethostbyname($host);
    if (@addresses) {
        my $ip = Socket::inet_ntoa($addresses[0]);
        $self->logger->debug("Resolved $host to $ip for the deauthentication");
        return $ip;
    }
    if ($use_connector) {
        require pf::factory::connector;
        my $ip = pf::factory::connector->resolve($host);
        if (defined($ip)) {
            $self->logger->debug("Resolved $host to $ip through pfdns-connector for the deauthentication");
            return $ip;
        }
    }
    $self->logger->error("Unable to resolve $host to an IP address for the deauthentication");
    return $host;
}

=head2 locationlog_for_disconnect

The open locationlog entry of a MAC, or when there's none its last entry
(history included) if it was on this switch. The locationlog can already be
closed when the deauthentication runs: the node removal closes it right after
queueing the deauthentication.

=cut

sub locationlog_for_disconnect {
    my ($self, $mac) = @_;
    my $locationlog = locationlog_view_open_mac($mac);
    return $locationlog if $locationlog;
    my $last = locationlog_last_entry_mac(clean_mac($mac));
    return undef unless $last;
    my %ids = map { $_ => 1 } grep { defined($_) && $_ ne '' } ($self->{_id}, $self->{_ip});
    foreach my $field (qw(switch switch_ip switch_mac)) {
        return $last if defined($last->{$field}) && $ids{$last->{$field}};
    }
    return undef;
}

sub radius_deauth_connection_info {
    my ($self, $send_disconnect_to) = @_;

    $send_disconnect_to = $self->resolve_deauth_host($send_disconnect_to, $self->shouldUseConnectorForRadiusDeauth());

    my $using_connector = $FALSE;
    if($self->shouldUseConnectorForRadiusDeauth() && !(Net::IP::ip_is_ipv4($send_disconnect_to) || Net::IP::ip_is_ipv6($send_disconnect_to))) {
        # An unresolved hostname can't be matched against the connector networks
        get_logger->warn("Not using a connector to perform the deauth: $send_disconnect_to is not an IP address");
    }
    elsif($self->shouldUseConnectorForRadiusDeauth()) {
        my $connector = pf::factory::connector->for_ip($send_disconnect_to);
        # Skip using the local connector to do deauth if we're in a cluster since pfconnector will not use the VIP
        if($cluster_enabled && $connector->id eq pf::factory::connector->local_connector->id) {
            get_logger->debug("Not using local connector to perform deauth because this is a cluster");
        }
        else {
            get_logger->info("Will be using connnector ".$connector->id." to perform the deauth");
            $using_connector = $TRUE;
        }
    }


    my $connection_info = {
        useConnector => $using_connector,
        nas_ip => $send_disconnect_to,
        secret => $self->{'_radiusSecret'},
    };

    # When tunneling via pfconnector, the actual UDP peer is a local connector
    # endpoint (loopback/docker bridge) on a different interface than the route
    # to the real NAS IP. Binding LocalAddr to the route-to-NAS interface causes
    # the connected-UDP kernel filter to drop the connector's reply. Let the
    # kernel pick the source IP for the connector route instead.
    unless ($using_connector) {
        # A host that couldn't be resolved was already reported above: don't resolve it again
        $connection_info->{LocalAddr} = (Net::IP::ip_is_ipv4($send_disconnect_to) || Net::IP::ip_is_ipv6($send_disconnect_to))
            ? $self->deauth_source_ip($send_disconnect_to, $using_connector)
            : "0.0.0.0";
    }

    return $connection_info;
}

sub usePushACLs {
    my ($self) = @_;
    return $self->supportsPushACLs() &&
        isenabled($self->{_UsePushACLs});;
}

sub useDownloadableACLs {
    my ($self) = @_;
    return $self->supportsDownloadableListBasedEnforcement() &&
        isenabled($self->{_UseDownloadableACLs});
}

sub defaultACLsLimit {
    20
}

sub defaultDownloadableACLsLimit {
    20
}

sub DownloadableACLsLimit {
    my ($self) = @_;
    return $self->{_DownloadableACLsLimit} || $self->defaultDownloadableACLsLimit();
}

sub ACLsLimit {
    my ($self) = @_;
    return $self->{_ACLsLimit} || $self->defaultACLsLimit();
}

sub checkRoleACLs {
    my ($self, $name, $acls) = @_;
    if (($self->{_type} // '') eq 'PacketFence') {
        return undef;
    }

    my $count = @{$acls // []};

    if ($count == 0) {
        return undef;
    }

    my @acls;
    foreach (@{$acls}) {
        my $acl_line = $_;
        if ($acl_line =~ /^(in\||out\|)?(.*)/) {
            if ($self->supportsOutAcl) {
                push @acls, $acl_line;
            } else {
                if ($acl_line !~ /^out\|(.*)/) {
                    push @acls, $acl_line;
                }
            }
        }
    }

    $count = @acls;

    if (!$self->supportsAccessListBasedEnforcement() && !$self->supportsDownloadableListBasedEnforcement()) {
        return $self->makeACLsError($name, $pf::error::switch::ACLsNotSupportedErrCode);
    }

    if ($self->useDownloadableACLs()) {
        if ($count > $self->DownloadableACLsLimit()) {
            return $self->makeACLsError($name, $pf::error::switch::DownloadACLsLimitErrCode);
        }

        return undef;
    }

    if ($self->supportsAccessListBasedEnforcement()) {
        my $limit = $self->ACLsLimit();
        if ($count > $limit) {
            return $self->makeACLsError($name, $pf::error::switch::ACLsLimitErrCode)
        }
    }

    return undef;
}

sub makeACLsError {
    my ($self, $role, $code) = @_;
    return pf::error::switch::makeACLsError($self, $role, $code);
}

sub checkRolesACLs {
    my ($self, $roles) = @_;
    if (!defined $roles || keys %$roles == 0) {
        return undef;
    }

    my @warnings;
    if (!$self->supportsAccessListBasedEnforcement() && !$self->supportsDownloadableListBasedEnforcement()) {
        return [ map {$self->makeACLsError($_, $pf::error::switch::ACLsNotSupportedErrCode) } keys %$roles ];
    }

    while (my ($name, $role) = each %$roles) {
        my $warning = $self->checkRoleACLs($name, $role->{acls});
        if (defined $warning) {
            push @warnings, $warning;
        }
    }

    if (@warnings) {
        return \@warnings
    }

    return undef;
}

=head2 format_acl

Parse ACL to match with the expected switch format.

=cut

sub format_acl {
    my ($self, $acl) = @_;

    my $acls = "ip access-list extended packetfence\n";
    my $i = 0;
    my (@direction, @lines);
    while($acl =~ /([^\n]+)\n?/g) {
        my $acl_line = $1;
        next if($acl_line =~ /^remark/i);
        # The parser ignores blank lines (a lone \r in a CRLF list) and comments:
        # skip them too, so each parsed ACL keeps its direction
        next if($acl_line =~ /^\s*$/ || $acl_line =~ /^\s*!/);
        # Lookup for the current ip address of a node
        if ($acl_line =~ /^#.*\shost\s(([0-9A-Fa-f]{2}[:]){5}([0-9A-Fa-f]{2})).*/i) {
            my $mac = $1;
            if (my $ip = pf::ip4log::mac2ip($mac)) {
                $acl_line =~ s/^#//g;
                $acl_line =~ s/$mac/$ip/g;
            } else {
                get_logger->warn("Bypass ACL because no ip lookup available: ".$acl_line);
                next;
            }
        }
        if ($acl_line =~ /^#.*/i) {
            get_logger->warn("Bypass ACL because it is starting with #: ".$acl_line);
            next;
        }
        if ($acl_line =~ /^(in\||out\|)(.*)/) {
            my $direction = $1;
            my $raw_acl = $2;
            if (($self->supportsOutAcl || $self->aclsForPush) && $direction eq "out|") {
                $acls .= $raw_acl."\n";
                $direction[$i] = "out";
            } elsif ($direction eq "in|") {
                $acls .= $raw_acl."\n";
                $direction[$i] = "in";
            } else {
                next;
            }
            $lines[$i] = $raw_acl;
        } else {
            $acls .= $acl_line."\n";
            $direction[$i] = "in";
            $lines[$i] = $acl_line;
        }
        $i++;
    }
    my $p = Cisco::AccessList::Parser->new();
    my ($acl_ref, $objgrp_ref, $err) = $p->parse( 'input' => $acls );
    # The parser drops some qualifiers of a line, keep the line of each entry
    # for untranslatableAclQualifier
    my $entries = $acl_ref->{'packetfence'}->{'entries'} // [];
    if (@$entries == @lines) {
        $entries->[$_]->{'acl_line'} = $lines[$_] for 0 .. $#lines;
    } else {
        get_logger->error("Cannot parse the ACLs: " . join(' ', map { s/\s+$//r } @{$err // []}));
    }
    return ($acl_ref, @direction);
}

=head2 untranslatableAclQualifier

Why a parsed ACL entry cannot be translated whatever the switch, or undef when
it can.

Cisco::AccessList::Parser reads the dscp, precedence, tos, fragments,
time-range and option qualifiers of a line without returning them, so the entry
of "permit ip any any dscp ef" is the one of "permit ip any any". Translating
it would widen the ACL. It also drops the code of a numeric ICMP type: the entry
of "permit icmp any any 3 1" is the one of "permit icmp any any 3", every
destination unreachable. An "evaluate" line gives an entry with no action. An
object group (a service or network object defined on the switch) is given as a
hash in place of the protocol or the address: no module can send it.

=cut

sub untranslatableAclQualifier {
    my ($self, $entry) = @_;
    return "the ACL is not a permit or a deny" if ($entry->{'action'} // '') !~ /^(?:permit|deny)$/;
    return "the '".lc($1)."' qualifier is not sent" if ($entry->{'acl_line'} // '') =~ /\s(dscp|precedence|tos|fragments|time-range|option)(?:\s|$)/i;
    if (defined($entry->{'icmp_qualifier'}) && defined($entry->{'acl_line'})) {
        my $reason = $self->untranslatableIcmpTrailer($entry->{'acl_line'}, $entry->{'icmp_qualifier'});
        return $reason if defined $reason;
    }
    # An object group names an object defined on the switch: the parser gives a
    # hash in place of the protocol (object-group service) or of the address
    # (object-group network), which no module can send
    if (ref($entry->{'protocol'}) eq 'HASH') {
        return "the protocol object group '".join(',', values %{$entry->{'protocol'}})."' is not sent";
    }
    foreach my $side ('source', 'destination') {
        my $address = $entry->{$side};
        return "the $side has no address" if ref($address) ne 'HASH';
        return "the $side is not an IPv4 address (".join(', ', map { "$_ $address->{$_}" } sort keys %$address).")" if !defined($address->{'ipv4_addr'});
        # The modules tell "any" by the address 0.0.0.0 alone: an address 0.0.0.0
        # with another mask (host 0.0.0.0) would be sent as any
        return "the $side address 0.0.0.0 is only sent as any" if $address->{'ipv4_addr'} eq '0.0.0.0' && ($address->{'wildcard'} // '') ne '255.255.255.255';
    }
    return undef;
}

=head2 untranslatableIcmpTrailer

Why the words after the ICMP type of an ACL line cannot be translated, or undef
when there are none but a log keyword. Cisco::AccessList::Parser returns the
type and drops what follows it: the code of a numeric type ("permit icmp any any
3 1" would be every destination unreachable) and any other qualifier. A line
whose type cannot be found where it is expected is refused rather than guessed.

=cut

sub untranslatableIcmpTrailer {
    my ($self, $line, $type) = @_;
    my @tokens = split(' ', $line);
    my $i = 0;
    $i++ while $i < @tokens && $tokens[$i] !~ m{^(?:permit|deny)$}i;
    # the action and the protocol
    $i += 2;
    # the source and the destination: any, host <ip>, object-group <name> or
    # <ip> <wildcard>
    foreach my $side (1, 2) {
        return "the ICMP type '$type' cannot be found in the line" if $i >= @tokens;
        $i += (lc($tokens[$i]) eq 'any') ? 1 : 2;
    }
    return "the ICMP type '$type' cannot be found in the line" if $i >= @tokens || lc($tokens[$i]) ne lc($type);
    my @trailer = grep { $_ !~ m{^log(?:-input)?$}i } @tokens[$i + 1 .. $#tokens];
    return undef if !@trailer;
    return "the code of the ICMP type $type is not sent" if $type =~ m{^\d+$} && $trailer[0] =~ m{^\d+$};
    return "the ICMP qualifier '@trailer' is not sent";
}

# The Cisco port names Cisco::AccessList::Parser accepts, by IP protocol
# number. The modules whose format only takes port numbers resolve them with
# aclPortNumber.
our %CISCO_PORT_NAMES = (
    6 => {
        'bgp' => 179, 'chargen' => 19, 'cmd' => 514, 'daytime' => 13,
        'discard' => 9, 'domain' => 53, 'echo' => 7, 'exec' => 512,
        'finger' => 79, 'ftp' => 21, 'ftp-data' => 20, 'gopher' => 70,
        'hostname' => 101, 'ident' => 113, 'irc' => 194, 'klogin' => 543,
        'kshell' => 544, 'login' => 513, 'lpd' => 515, 'nntp' => 119,
        'pim-auto-rp' => 496, 'pop2' => 109, 'pop3' => 110, 'smtp' => 25,
        'sunrpc' => 111, 'syslog' => 514, 'tacacs' => 49, 'talk' => 517,
        'telnet' => 23, 'time' => 37, 'uucp' => 540, 'whois' => 43,
        'www' => 80,
    },
    17 => {
        'biff' => 512, 'bootpc' => 68, 'bootps' => 67, 'discard' => 9,
        'dnsix' => 195, 'domain' => 53, 'echo' => 7, 'isakmp' => 500,
        'mobile-ip' => 434, 'nameserver' => 42, 'netbios-dgm' => 138,
        'netbios-ns' => 137, 'netbios-ss' => 139, 'non500-isakmp' => 4500,
        'ntp' => 123, 'pim-auto-rp' => 496, 'rip' => 520, 'snmp' => 161,
        'snmptrap' => 162, 'sunrpc' => 111, 'syslog' => 514, 'tacacs' => 49,
        'talk' => 517, 'tftp' => 69, 'time' => 37, 'who' => 513,
        'xdmcp' => 177,
    },
);

=head2 aclPortNumber

The number of a port given as a number or as a Cisco port name of the
protocol, which is a number (6), the protocol of a parsed entry ("tcp(6)") or
its name (tcp, udp). Returns undef for a name the protocol does not know.

=cut

sub aclPortNumber {
    my ($self, $port, $protocol) = @_;
    return $port if $port =~ m{^\d+$};
    return if !defined $protocol;
    $protocol = $1 if $protocol =~ m{\((\d+)\)};
    $protocol = { tcp => 6, udp => 17 }->{lc($protocol)} if $protocol !~ m{^\d+$};
    return if !defined $protocol || !exists $CISCO_PORT_NAMES{$protocol};
    return $CISCO_PORT_NAMES{$protocol}{lc($port)};
}

=head2 untranslatableTcpFlags

Why a parsed ACL entry cannot be sent by a module whose format has no TCP flags
match, or undef when it has none: dropping the flags would widen the ACL.

=cut

sub untranslatableTcpFlags {
    my ($self, $entry) = @_;
    return "the TCP flags are not sent ('".$entry->{'tcp_flags'}."')" if defined $entry->{'tcp_flags'};
    return undef;
}

=head2 acl_chewer

Format ACL to match with the expected switch format.

=cut

sub acl_chewer {
    my ($self, $acl, $role) = @_;
    return $acl;
}

=head2 filterUntranslatableAcls

Drop the parsed ACL entries a switch module cannot translate without changing
their meaning, before it formats them.

C<$untranslatable> is called with each entry and returns why the switch format
cannot express it, or undef. Skipping a permit only narrows the role, so the
entry is dropped. Skipping a deny would let the entries after it allow what it
blocks, so the ACLs of that direction are cut there and end with a deny of
everything.

A direction whose entries were all skipped also gets that deny of everything:
sending no ACL at all would leave the device unrestricted, while the switch
denies whatever an ACL does not permit.

The entries L</untranslatableAclQualifier> rejects are handled the same way,
and ACLs the parser cannot read are replaced by a deny of everything in each
of their directions.

Returns the entries to translate and their direction, like L</format_acl>.

=cut

sub filterUntranslatableAcls {
    my ($self, $acl_ref, $direction, $role, $untranslatable) = @_;
    my $logger = $self->logger;

    my $parsed = $acl_ref->{'packetfence'}->{'entries'} // [];
    if (@$parsed != @$direction) {
        my %seen;
        my @denied = grep { !$seen{$_ // 'in'}++ } @$direction;
        $logger->warn("(".$self->{'_id'}.") Denying all the traffic of role '$role': its ACLs cannot be parsed, and sending none would leave the device unrestricted");
        return ([map { _denyAllAclEntry() } @denied], @denied);
    }

    my (@entries, @entries_direction, %cut, %kept, %skipped);
    my $i = 0;
    foreach my $entry (@$parsed) {
        my $dir = $direction->[$i++];
        my $dir_key = $dir // 'in';
        next if $cut{$dir_key};
        my $reason = $self->untranslatableAclQualifier($entry) // $untranslatable->($entry);
        if (!defined $reason) {
            push @entries, $entry;
            push @entries_direction, $dir;
            $kept{$dir_key} = 1;
            next;
        }
        if (($entry->{'action'} // '') ne 'deny') {
            $logger->warn("(".$self->{'_id'}.") Skipping ACL of role '$role': $reason");
            $skipped{$dir_key} //= $dir;
            next;
        }
        $logger->warn("(".$self->{'_id'}.") Ending the $dir_key ACLs of role '$role' with a deny all: $reason, and skipping a deny would let the ACLs after it through");
        push @entries, _denyAllAclEntry();
        push @entries_direction, $dir;
        $cut{$dir_key} = 1;
        $kept{$dir_key} = 1;
    }

    foreach my $dir_key (sort keys %skipped) {
        next if $kept{$dir_key};
        $logger->warn("(".$self->{'_id'}.") Denying all the $dir_key traffic of role '$role': none of its $dir_key ACLs can be sent, and sending none would leave the device unrestricted");
        push @entries, _denyAllAclEntry();
        push @entries_direction, $skipped{$dir_key};
    }

    return (\@entries, @entries_direction);
}

sub _denyAllAclEntry {
    return {
        action      => 'deny',
        protocol    => 'ip()',
        source      => { ipv4_addr => '0.0.0.0', wildcard => '255.255.255.255' },
        destination => { ipv4_addr => '0.0.0.0', wildcard => '255.255.255.255' },
    };
}

=head2 untranslatableFilterRule

Why a parsed ACL entry cannot be sent as a C<NAS-Filter-Rule> in the
"action in protocol from source to destination port" form built by the
modules, or undef when it can. The rule has no source port, TCP flags or ICMP
type, addresses are sent as a prefix, the destination port is sent as a bare
number, so only C<eq> keeps its meaning, and the protocol is sent as its
number, so a protocol without one is refused.

Options: C<ranges> when the module turns C<range> into a port range, C<source>
when it sends the source address (the others always send "from any").

=cut

sub untranslatableFilterRule {
    my ($self, $entry, %options) = @_;
    # The rule takes a protocol number: a protocol the parser returns without one
    # (nos, an object group) would be sent as ip, any protocol
    my $protocol = $entry->{'protocol'};
    return "the protocol has no number" if !defined($protocol) || ref($protocol) || ($protocol ne 'ip()' && $protocol !~ m{\(\d+\)});
    if ($entry->{'source'}->{'ipv4_addr'} ne '0.0.0.0') {
        return "the rule has no source address match" if !$options{'source'};
        return "the source mask '".$entry->{'source'}->{'wildcard'}."' is not contiguous" if !$self->aclWildcardIsContiguous($entry->{'source'}->{'wildcard'});
    }
    return "the destination mask '".$entry->{'destination'}->{'wildcard'}."' is not contiguous" if !$self->aclWildcardIsContiguous($entry->{'destination'}->{'wildcard'});
    return "the rule has no source port match" if defined $entry->{'source'}->{'port'};
    return "the rule has no TCP flags match ('".$entry->{'tcp_flags'}."')" if defined $entry->{'tcp_flags'};
    return "the rule has no ICMP type match ('".$entry->{'icmp_qualifier'}."')" if defined $entry->{'icmp_qualifier'};
    my $port = $entry->{'destination'}->{'port'};
    if (defined $port && $port !~ /^eq\s+\S+$/ && !($options{'ranges'} && $port =~ /^range\s+\S+\s+\S+$/)) {
        return "the port operator '$port' cannot be represented";
    }
    return undef;
}

=head2 aclWildcardIsContiguous

Whether an ACL mask, wildcard (0.0.0.255) or netmask (255.255.255.0), has a
prefix length. A non contiguous mask such as 0.255.0.255 cannot be written as
a prefix.

=cut

sub aclWildcardIsContiguous {
    my ($self, $wildcard) = @_;
    return 1 if !defined $wildcard;
    my @octets = split(/\./, $wildcard);
    return 0 if @octets != 4 || grep { !/^\d+$/ || $_ > 255 } @octets;
    my $bits = unpack('N', pack('C4', @octets));
    my $inverse = ~$bits & 0xFFFFFFFF;
    # a wildcard is a run of low bits, a netmask a run of high bits
    return ((($bits + 1) & $bits) == 0 || (($inverse + 1) & $inverse) == 0) ? 1 : 0;
}


=head2 returnAccessListAttribute

Returns the attribute to use when pushing an ACL using RADIUS

=cut

sub returnAccessListAttribute {
    my ($self, $acl_num, $acl) = @_;
    if ($acl =~ /^out\|(.*)/) {
        if ($self->supportsOutAcl) {
            return $TRUE, $self->returnOutAccessListAttribute.$acl_num."=".$1;
        } else {
            return $FALSE, '';
        }
    } elsif ($acl =~ /^in\|(.*)/) {
        return $TRUE, $self->returnInAccessListAttribute.$acl_num."=".$1;
    } else {
        return $TRUE, $self->returnInAccessListAttribute.$acl_num."=".$acl;
    }
}

=head2 returnInAccessListAttribute

Returns the attribute to use when pushing an input ACL using RADIUS

=cut

sub returnInAccessListAttribute {
    my ($self) = @_;
    return "in#";
}


=head2 returnOutAccessListAttribute

Returns the attribute to use when pushing an output ACL using RADIUS

=cut

sub returnOutAccessListAttribute {
    my ($self) = @_;
    return "out#";
}

=head2 compute_action

define based on the sub switch module if we have to compute role/acl/url/vpn attributes

=cut

sub compute_action {
    my ($self, $args) = @_;
    $$args->{'compute_vlan'} = (exists($$args->{'compute_vlan'}) ? $$args->{'compute_vlan'} : $TRUE );
    $$args->{'compute_role'} = (exists($$args->{'compute_role'}) ? $$args->{'compute_role'} : $TRUE );
    $$args->{'compute_acl'} = (exists($$args->{'compute_acl'}) ? $$args->{'compute_acl'} : $TRUE );
    $$args->{'compute_url'} = (exists($$args->{'compute_url'}) ? $$args->{'compute_url'} : $TRUE );
    $$args->{'compute_vpn'} = (exists($$args->{'compute_vpn'}) ? $$args->{'compute_vpn'} : $TRUE );
    $$args->{'compute_dpsk'} = (exists($$args->{'compute_dpsk'}) ? $$args->{'compute_dpsk'} : $TRUE );
}
=head2

Generate Ansible configuration to push ACLs

=cut

sub generateAnsibleConfiguration {
    my ($self,$oldSwitchConfig, $delete) = @_;
    my $logger = $self->logger;
    # $delete is set when when the switch is deleted
    $delete //= $FALSE;
    my %vars;
    umask(0002);
    my $tt = Template->new(
        ABSOLUTE => 1,
    );

    return if ($self->{_id} =~ /.*\/.*/ or $self->{_id} =~ /.*\:.*/ or $self->{_id} eq 'default' or $self->{_id} eq '100.64.0.1' or $self->{_id} eq '127.0.0.1');
    my $switch_id = $self->{_id};
    return unless ((defined($self->{'_cliUser'}) || defined($self->{'_wsUser'})) && isenabled($self->{'_UsePushACLs'}));

    my $switch_ip = $switch_id;
    $switch_id =~ s/\./_/g;

    if (! -e "$var_dir/conf/pfsetacls") {
        mkdir("$var_dir/conf/pfsetacls") or die "Can't create $var_dir/conf/pfsetacls/:$!";
    }
    if (! -e "$var_dir/conf/pfsetacls/$switch_id") {
        mkdir("$var_dir/conf/pfsetacls/$switch_id") or die "Can't create $var_dir/conf/pfsetacls/$switch_id:$!";
    }
    if (! -e "$var_dir/conf/pfsetacls/$switch_id/collections") {
        mkdir("$var_dir/conf/pfsetacls/$switch_id/collections") or die "Can't create $var_dir/conf/pfsetacls/$switch_id/collections:$!";
    }
    # Ship PacketFence-maintained Ansible collections (e.g. packetfence.comware
    # for H3C/Comware / NEC QX-S) alongside the Galaxy-installed ones so the push
    # does not depend on a fixed upstream collection being correct/available.
    if (-d "$conf_dir/pfsetacls/ansible_collections") {
        dircopy("$conf_dir/pfsetacls/ansible_collections", "$var_dir/conf/pfsetacls/$switch_id/pf_collections/ansible_collections")
            or $self->logger->warn("Can't copy bundled ansible_collections: $!");
    }
    if (! -e "$var_dir/conf/pfsetacls/$switch_id/roles") {
        mkdir("$var_dir/conf/pfsetacls/$switch_id/roles") or die "Can't create $var_dir/conf/pfsetacls/$switch_id/roles:$!";
    }

    $vars{'switches'}{$switch_id}{'cliEnablePwd'} = $self->{'_cliEnablePwd'};
    $vars{'switches'}{$switch_id}{'cliTransport'} = $self->{'_cliTransport'};
    $vars{'switches'}{$switch_id}{'cliUser'} = $self->{'_cliUser'};
    $vars{'switches'}{$switch_id}{'cliPwd'} = $self->{'_cliPwd'};
    $vars{'switches'}{$switch_id}{'wsUser'} = $self->{'_wsUser'};
    $vars{'switches'}{$switch_id}{'wsPwd'} = $self->{'_wsPwd'};
    $vars{'switches'}{$switch_id}{'wsPath'} = $self->{'_wsPath'};
    $vars{'switches'}{$switch_id}{'type'} = $self->{'_type'};
    $vars{'switches'}{$switch_id}{'id'} = $switch_ip;
    $vars{'switches'}{$switch_id}{'delete'} = $delete;
    switch($self->{'_type'}) {
            case /Cisco::ASA/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "cisco.asa" }
            case /Cisco::Cisco_WLC_AireOS/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "aireos" }
            case /Cisco::/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "cisco.ios.ios" }
            case /Aruba::CX/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "arubanetworks.aoscx.aoscx" }
            case /Arista::AristaSwitch/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "arista.eos.eos" }
            case /NEC::/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "packetfence.comware.comware" }
            case /Meraki::/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "meraki" }
            case /Aruba::Controller_200/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "aruba" }
            case /Aruba::Mobility_Master/ { $vars{'switches'}{$switch_id}{'ansible_network_os'} = "aos" }
    }

    # Track which role features went from enabled to disabled
    my @disabled_params;

    foreach my $role (keys %ConfigRoles) {
        # Check each type of enabled parameter
        my @param_types = ('InterfaceEnabled', 'VpnEnabled', 'RoleEnabled', 'UrlEnabled', 'AccessListEnabled');

        foreach my $param_type (@param_types) {
            my $param_name = $role . $param_type;

            # Check if parameter went from enabled to disabled
            my $was_enabled = exists $oldSwitchConfig->{$param_name} && !isdisabled($oldSwitchConfig->{$param_name});
            my $is_disabled = exists $self->{"_".$param_name} && isdisabled($self->{"_".$param_name});
            if ($was_enabled && $is_disabled) {
                $vars{'switches'}{$switch_id}{$param_type}{$role} = $TRUE;
                push @disabled_params, "$role $param_type";
            }
        }

        my $interfaces = $self->getInterfaceByName($role);
        if ($interfaces) {
            my @interfaces = split(',',$interfaces);
            if ($delete) {
                $vars{'switches'}{$switch_id}{'interfaces_delete'}{$role} = \@interfaces;
            } else {
                $vars{'switches'}{$switch_id}{'interfaces'}{$role} = \@interfaces;
            }
        }
    }

    # Log the disabled parameters if any were found
    if (@disabled_params) {
        $logger->info("Parameters that went from enabled to disabled: " . join(", ", @disabled_params));
    }

    if (!$delete) {
        # Remove useless acl on old interfaces
        my %diff;
        foreach my $old_role_interface (@{$oldSwitchConfig->{InterfaceMapping}}) {
            #Old interface list
            my @oldinterfaces = uniq split(',',$old_role_interface->{interface});
            my $newinterfaces = $self->getInterfaceByName($old_role_interface->{role});
            if ($newinterfaces) {
                # New interface list
                my @newinterfaces = uniq split(',',$newinterfaces);
                @diff{ @oldinterfaces } = @oldinterfaces;
                delete @diff{ @newinterfaces };
                @oldinterfaces = uniq %diff;
            }
            if (@oldinterfaces) {
                $vars{'switches'}{$switch_id}{'interfaces_delete'}{$old_role_interface->{role}} = \@oldinterfaces;
            }
        }
    }

    foreach my $role (keys %ConfigRoles) {
        my $acls = $self->getRoleAccessListByName($role);
        if (ref($acls) eq 'ARRAY') {
           $vars{'switches'}{$switch_id}{'acls_array'}{$role} = $acls;
        }
        elsif (defined($acls)) {
            my $out_acls;
            my $in_acls;
            while($acls =~ /([^\n]+)\n?/g) {
                my $acl_line = $1;
                if ($acl_line =~ /^(out\|)(.*)/) {
                    $out_acls .= $2."\n";
                } elsif ($acl_line =~ /^(in\|)(.*)/) {
                    $in_acls .= $2."\n";
                } else {
                    $in_acls .= $acl_line."\n";
                }
            }
            my $implicit_acl = $self->implicit_acl();
            foreach my $direction (['in', $in_acls], ['out', $out_acls]) {
                my ($dir, $dir_acls) = @$direction;
                $dir_acls = $implicit_acl if (!defined($dir_acls) || $dir_acls eq "") && $implicit_acl;
                next if !defined($dir_acls);
                my $name = $self->pushAclsName($role, $dir);
                $vars{'switches'}{$switch_id}{'acls'}{$name} = $dir_acls if defined($name);
            }
            my %roleacls;
            $roleacls{'acls'}{$role} = $vars{'switches'}{$switch_id}{'acls'}{$role};
            $roleacls{'type'} = $vars{'switches'}{$switch_id}{'type'};
            $tt->process("$conf_dir/pfsetacls/acl.cfg", \%roleacls, "$var_dir/conf/pfsetacls/$switch_id/$role-$switch_id.cfg") or die $tt->error();
        }
    }

    $tt->process("$conf_dir/pfsetacls/acl.cfg", $vars{'switches'}{$switch_id}, "$var_dir/conf/pfsetacls/$switch_id/$switch_id.cfg") or die $tt->error();
    $tt->process("$conf_dir/pfsetacls/del-acl.cfg", $vars{'switches'}{$switch_id}, "$var_dir/conf/pfsetacls/$switch_id/del-$switch_id.cfg") or die $tt->error();
    $tt->process("$conf_dir/pfsetacls/inventory.cfg", \%vars, "$var_dir/conf/pfsetacls/$switch_id/inventory.yml") or die $tt->error();
    $tt->process("$conf_dir/pfsetacls/ansible.cfg", \%vars, "$var_dir/conf/pfsetacls/$switch_id/ansible.cfg") or die $tt->error();
    $tt->process("$conf_dir/pfsetacls/switch_acls.yml", $vars{'switches'}{$switch_id}, "$var_dir/conf/pfsetacls/$switch_id/switch_acls.yml") or die $tt->error();
    $tt->process("$conf_dir/pfsetacls/collections/requirements.yml", \%vars, "$var_dir/conf/pfsetacls/$switch_id/collections/requirements.yml") or die $tt->error();
    $tt->process("$conf_dir/pfsetacls/roles/requirements.yml", \%vars, "$var_dir/conf/pfsetacls/$switch_id/roles/requirements.yml") or die $tt->error();
    find(\&pf::util::chown_pf, "$var_dir/conf/pfsetacls/$switch_id/");
    if (-e "$var_dir/conf/pfsetacls/$switch_id/ansible.log") { unlink "$var_dir/conf/pfsetacls/$switch_id/ansible.log" };
    my %args;
    $args{'switch_id'} = $switch_ip;
    #Send in the cluster queue
    pf::api::queue_cluster->new(
        queue => "general",
        jsonrpc_args => {
            connect_timeout_ms => 500,
            timeout_ms => 500,
        }
    )->notify('push_acls', %args);
}

=head2 pushAclsName

The name of the ACL PushACLs creates on the switch for the in or out ACLs of a
role, or undef to not push them. Only called for ACLs there are to push.

=cut

sub pushAclsName {
    my ($self, $role, $direction) = @_;
    return $direction eq 'out' ? $role."out" : $role;
}

=head2 implicit_acl

Return implicit acl

=cut

sub implicit_acl {
    my ($self) = @_;
    return $FALSE;
}

=item populateAccessPointMACIP

Fetch all the AP on the controller and cache it

=cut


sub populateAccessPointMACIP {
    my ($self) = @_;
    my $logger = $self->logger;
    $logger->warn("populateAccessPointMACIP not implemented for this switch module");

    return $FALSE;
}

sub iterate_user_by_psk {
    my ($self, $args, $radius_request, $ssid, $bssid, $username, $anonce, $snonce, $eapol_key_frame, $cache_key) = @_;
    my $pid;
    my $cache = $self->cache;
    # Try first the pid of the mac address
    if (exists $args->{'owner'} && $args->{'owner'}->{'pid'} ne "" && exists $args->{'owner'}->{'psk'} && defined $args->{'owner'}->{'psk'} && $args->{'owner'}->{'psk'} ne "") {
        if (check_if_radius_request_psk_matches($cache, $radius_request, $args->{'owner'}->{'psk'}, $ssid, $bssid, $username, $anonce, $snonce, $eapol_key_frame, $cache_key)) {
            get_logger->info("PSK matches the pid associated with the mac ".$args->{'owner'}->{'pid'});
            return $args->{'owner'}->{'pid'};
        }
    }

    my ($status, $iter) = pf::dal::person->search(
        -where => {
            psk => {'!=' => [-and => '', undef]},
        },
        -columns => [qw(pid psk)],
        -no_default_join => 1,
    );

    while (my $person = $iter->next) {
        get_logger->debug("User ".$person->{pid}." has a PSK. Checking if it matches the one in the packet");
        if (check_if_radius_request_psk_matches($cache, $radius_request, $person->{psk}, $ssid, $bssid, $username, $anonce, $snonce, $eapol_key_frame, $cache_key)) {
            get_logger->info("PSK matches the one of ".$person->{pid});
            $pid = $person->{pid};
            last;
        }
    }
    return $pid;
}

sub check_if_radius_request_psk_matches {
    my ($cache, $radius_request, $psk, $ssid, $bssid, $username, $anonce, $snonce, $eapol_key_frame, $cache_key) = @_;

    my $pmk = $cache->compute(
        $cache_key."$ssid+$psk",
        {expires_in => '1 month', expires_variance => '.20'},
        sub { pf::util::wpa::calculate_pmk($ssid, $psk) },
    );

    return pf::util::wpa::match_mic(
      pf::util::wpa::calculate_ptk(
        $pmk,
        $bssid,
        $username,
        $anonce,
        $snonce,
      ),
      $eapol_key_frame,
    );
}

# Same statement as go/db/switch_observability.go MarkSwitchAsSeen: a plain
# upsert (no CTE, no VALUES()) so it runs on both MariaDB and MySQL, with the
# same rows semantics: 1 = inserted, 2 = refreshed, 0 = row exists and is
# still fresh (left untouched).
my $sql_mark_as_seen = <<"SQL";
INSERT INTO switch_observability (switch_id, visibility_timestamp)
VALUES (?, NOW())
ON DUPLICATE KEY UPDATE visibility_timestamp = IF(
    visibility_timestamp IS NULL OR visibility_timestamp < DATE_SUB(NOW(), INTERVAL ? MINUTE),
    NOW(),
    visibility_timestamp
);
SQL

sub mark_as_seen {
    my ($self) = @_;
    my $id = $self->{_id};
    my %options = (expires_in => '1m');
    $cache_switch_observability->compute(
        $id,
        \%options,
        sub {
            my ($status, $sth, $info) = pf::dal::switch_observability->db_execute(
                    $sql_mark_as_seen,
                    $id,
                    1,
            );

            if (!is_success($status)) {
                return undef;
            }

            if (!$sth->rows) {
                $options{expires_in} = '30s';
            }

            return 1;
        }
    );
}


=item handleRadiusDisconnect

Wrapper around perform_disconnect to allow subclasses to intercept and modify the response.

=cut

sub handleRadiusDisconnect {
    my ($self, $connection_info, $attributes_ref, $vsa) = @_;
    $self->_setDynauthPort($connection_info, '_disconnectPort');
    my $response = perform_disconnect($connection_info, $attributes_ref, $vsa);
    return $self->_handleRadiusResponse($response);
}

=item handleRadiusCoa

Wrapper around perform_coa to allow subclasses to intercept and modify the response.

=cut

sub handleRadiusCoa {
    my ($self, $connection_info, $attributes_ref, $vsa) = @_;
    $self->_setDynauthPort($connection_info, '_coaPort');
    my $response = perform_coa($connection_info, $attributes_ref, $vsa);
    return $self->_handleRadiusResponse($response);
}

=item _setDynauthPort

Send the request to the port configured on the switch entry (disconnectPort or
coaPort) unless the module already chose one. Without it, perform_dynauth falls
back to 3799 and the configured port is ignored.

=cut

sub _setDynauthPort {
    my ($self, $connection_info, $port_param) = @_;
    return if defined($connection_info->{'nas_port'}) && $connection_info->{'nas_port'} ne '';
    my $port = $self->{$port_param};
    $connection_info->{'nas_port'} = $port if defined($port) && $port ne '';
}

=item handleRadiusRsso

Wrapper around perform_rsso to allow subclasses to intercept and modify the response.

=cut

sub handleRadiusRsso {
    my ($self, $connection_info, $attributes_ref, $vsa) = @_;
    my $response = perform_rsso($connection_info, $attributes_ref, $vsa);
    return $self->_handleRadiusResponse($response);
}

=item _handleRadiusResponse

Common handler for RADIUS dynauth responses. Override in subclasses to wrap or modify the response.

=cut

sub _handleRadiusResponse {
    my ($self, $response) = @_;
    $self->mark_as_seen();
    return $response;
}

=back

=head1 AUTHOR

Inverse inc. <info@inverse.ca>

=head1 COPYRIGHT

Copyright (C) 2005-2026 Inverse inc.

=head1 LICENSE

This program is free software; you can redistribute it and/or
modify it under the terms of the GNU General Public License
as published by the Free Software Foundation; either version 2
of the License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program; if not, write to the Free Software
Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA  02110-1301,
USA.

=cut

1;

# vim: set shiftwidth=4:
# vim: set expandtab:
# vim: set backspace=indent,eol,start:
