package pf::api;

=head1 NAME

pf::api RPC methods exposing PacketFence features

=cut

=head1 DESCRIPTION

pf::api

=cut

use strict;
use warnings;

use JSON::MaybeXS;
use base qw(pf::api::attributes);
use pf::log();
use Module::Load qw();
use pf::freeradius();
use pfconfig::manager;
use pf::authentication();
use pf::activation();
use pf::Authentication::constants;
use pf::config();
use pf::config::util();
use pf::config::trapping_range;
use pf::ConfigStore::Interface();
use pf::ConfigStore::Pf();
use pf::ConfigStore::Roles();
use pf::ConfigStore::Switch();
use pf::SwitchFactory;
use pf::ip4log();
use pf::fingerbank;
use pf::Connection::ProfileFactory();
use pf::radius::custom();
use pf::security_event();
use pf::util();
use pf::node();
use pf::locationlog();
use pf::ipset();
use pfconfig::util;
use pfconfig::manager;
use pfconfig::cached_hash;
use pf::api::jsonrpcclient;
use pf::cluster;
use pf::config::cluster;
use fingerbank::DB;
use File::Slurp;
use pf::file_paths qw($captiveportal_profile_templates_path $conf_dir $install_dir);
use pf::CHI;
use pf::services();
use pf::firewallsso();
use pf::pfqueue::stats();
use pf::pfqueue::producer::redis();
use pf::util qw(mysql_date);

# Tolerance (seconds) between the reception of an Accounting-Stop and a
# (re)registration of the node, to absorb clock skew between cluster members.
use constant ACCT_STOP_REG_TOLERANCE => 10;
use pf::bandwidth_accounting qw();
use pf::cidr_role();

use List::MoreUtils qw(uniq);
use List::Util qw(pairmap any);
use File::Copy::Recursive qw(dircopy);
use File::Basename qw(dirname);
use NetAddr::IP;

use pf::radius::rest();
use pf::radius::constants;
use pf::scan();
use pf::person();
use pf::lookup::person();
use pf::enforcement();
use pf::password();
use pf::web::guest();
use pf::dhcp::processor_v4();
use pf::dhcp::processor_v6();
use pf::util::dhcp();
use pf::util::dhcpv6();
use MIME::Base64();
use pf::domain::ntlm_cache();
use pf::access_filter::switch;
use Hash::Merge qw (merge);

use pf::constants::api;
use pf::constants::realm;
use pf::constants::firewallsso qw($ACCOUNTING $API);
use DateTime::Format::MySQL;
use pf::constants::domain qw($NTLM_REDIS_CACHE_HOST $NTLM_REDIS_CACHE_PORT);
use pf::Redis;
use pf::acls_push;
use Digest::MD5 qw(md5_base64);
use pf::config::crypt::object;
use pf::config::crypt::object::freeze;

my $logger = pf::log::get_logger();

sub event_add : Public :Queue {
    my ($class, %postdata) = @_;
    my $events = $postdata{'events'};
    my $srcip = pf::util::clean_ip($postdata{'srcip'});
    my $dstip = pf::util::clean_ip($postdata{'dstip'});
    my $notes = $postdata{'notes'} || '';
    if ( !defined $events || keys %$events == 0) {
        $logger->warn("No events to add for " . (defined $srcip ? "source ip $srcip": "unknown source ip" ) . (defined $dstip ? "destination ip $dstip " : "unknown destination ip") );
        return;
    }
    if ((!defined($srcip) ) && (!defined($dstip))) {
        $logger->warn("Received event(s) with out a source or destination id");
        return;
    }
    my $srcmac = pf::ip4log::ip2mac($srcip) if defined $srcip;
    # If trapping range is defined then check
    my $range = $pf::config::Config{'fencing'}{'range'};
    if (defined ($range) && $range ne '') {
        my $dstmac = pf::ip4log::ip2mac($dstip) if defined $dstip;
        my ($source_net_ip, $dest_net_ip);
        $source_net_ip = NetAddr::IP::Lite->new($srcip) if defined $srcmac;
        $dest_net_ip = NetAddr::IP::Lite->new($dstip) if defined $dstmac;
        foreach my $net_addr (@TRAPPING_RANGE) {
            if (defined $srcmac) {
                if ($net_addr->contains($source_net_ip)) {
                    while( my ($type, $id) = each %$events) {
                        pf::security_event::security_event_trigger( { 'mac' => $srcmac, 'tid' => $id, 'type' => $type, 'notes' => $notes } );
                    }
                }
            }
            if (defined $dstmac) {
                if ($net_addr->contains($dest_net_ip)) {
                    while( my ($type, $id) = each %$events) {
                        pf::security_event::security_event_trigger( { 'mac' => $dstmac, 'tid' => $id, 'type' => $type, 'notes' => $notes } );
                    }
                }
            }
        }
    }
    else {
        if (defined $srcmac) {
            while( my ($type, $id) = each %$events) {
                pf::security_event::security_event_trigger( { 'mac' => $srcmac, 'tid' => $id, 'type' => $type, 'notes' => $notes } );
            }
        }
    }

}

sub echo : Public {
    my ($class, @args) = @_;
    require Data::Dumper;
    pf::log::get_logger->info(Data::Dumper::Dumper(\@args));
    return @args;
}

=head2 pfconnector_refresh_radius_nas

Make every remote connector reload its RADIUS clients, after the switches or
the connectors changed. Each connector is asked through the pfconnector
server instance holding its tunnel (see pf::connector::refresh_radius_nas);
the local connector has no remote RADIUS server and is skipped. Queued by
pf::ConfigStore::Switch::commit.

=cut

sub pfconnector_refresh_radius_nas : Public :Queue {
    my ($class) = @_;
    require pf::factory::connector;
    require pf::ConfigStore::Connector;
    for my $id (@{ pf::ConfigStore::Connector->new->readAllIds // [] }) {
        next if $id eq 'local_connector';
        my $connector = pf::factory::connector->new($id) or next;
        $connector->refresh_radius_nas();
    }
    return;
}

sub switch_freeradius_populate_nas_config : Public :Queue {
    my ($class, $switches, $timestamp) = @_;
    if (ref($switches) eq 'HASH') {
        # Config supplied by the producer (normal path). It is authoritative, so
        # there is no need to read it back from pfconfig. In k8s the pfconfig
        # replicas may still be syncing the change from git, so reading it here
        # could serve pre-sync data.
        pf::freeradius::freeradius_populate_nas_config($switches, $timestamp);
    }
    else {
        # Fallback for jobs enqueued without config (e.g. an in-flight job during
        # an upgrade). Best-effort read from pfconfig; may lag git sync in k8s.
        tie my %s, 'pfconfig::cached_hash', "config::Switch";
        pf::freeradius::freeradius_populate_nas_config(\%s);
    }
    return;
}

sub radius_authorize : Public {
    my ($class, %radius_request) = @_;

    my $radius = new pf::radius::custom();
    my $return;
    eval {
        $return = $radius->authorize(\%radius_request);
    };
    if ($@) {
        $logger->error("radius authorize failed with error: $@");
    }

    return $return;
}

sub send_activation_email : Queue {
    my ($self, $type, $activation_code, $template, %info) = @_;
    return pf::activation::send_email_now($type, $activation_code, $template, %info);
}

sub radius_filter : Public {
    my ($class, $scope, %radius_request) = @_;

    my $radius = new pf::radius::custom();
    my $return;
    eval {
        $return = $radius->radius_filter($scope, \%radius_request);
    };
    if ($@) {
        $logger->error("radius $scope failed with error: $@");
    }

    return $return;
}

sub radius_accounting : Public {
    my ($class, $request) = @_;
    my $return = $class->handle_accounting_metadata($request);
    my $radius = new pf::radius::custom();
    eval {
        $return = $radius->accounting( $request, delete $request->{PF_HEADERS} // {} );
    };
    if ($@) {
        $logger->error("radius accounting failed with error: $@");
    }

    return $return;
}

sub radius_update_locationlog : Public :Queue {
    my ($class, %radius_request) = @_;

    my $radius = new pf::radius::custom();
    my $return;
    eval {
        $return = $radius->update_locationlog_accounting(\%radius_request);
    };
    if ($@) {
        $logger->error("radius update locationlog accounting failed with error: $@");
    }
    return $return;
}

=head2 radius_switch_access

Return RADIUS attributes to allow switch's CLI access

=cut

sub radius_switch_access : Public {
    my ($class, %radius_request) = @_;

    my $radius = new pf::radius::custom();
    my $return;
    eval {
        $return = $radius->switch_access(\%radius_request);
    };
    if ($@) {
        $logger->error("radius switch access failed with error: $@");
    }
    return $return;
}


=head2 update_ip4log

Update ip4log based on provided IP addresses and MAC addresses

=cut

sub update_ip4log : Public :AllowedAsAction(mac, $mac, ip, $ip) {
    my ($class, %postdata) = @_;
    my @require = qw(mac ip);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    $postdata{'oldip'}  = pf::ip4log::mac2ip($postdata{'mac'}) if (!defined($postdata{'oldip'}));
    $postdata{'oldmac'} = pf::ip4log::ip2mac($postdata{'ip'}) if (!defined($postdata{'oldmac'}));

    if ($postdata{'oldip'} && $postdata{'oldip'} ne $postdata{'ip'}) {
        $logger->info(
            "oldip ($postdata{'oldip'}) and newip ($postdata{'ip'}) are different for $postdata{'mac'} - closing ip4log entry"
        );
        pf::ip4log::close($postdata{'oldip'});
    }

    return (pf::ip4log::open($postdata{'ip'}, $postdata{'mac'}, $postdata{'lease_length'}));
}


=head2 update_ip6log

Update ip6log based on provided IP addresses and MAC addresses

=cut

sub update_ip6log : Public :AllowedAsAction(mac, $mac, ip, $ip) {
    my ($class, %postdata) = @_;
    my @require = qw(mac ip);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    $postdata{'oldip'}  = pf::ip6log::mac2ip($postdata{'mac'}) if (!defined($postdata{'oldip'}));
    $postdata{'oldmac'} = pf::ip6log::ip2mac($postdata{'ip'}) if (!defined($postdata{'oldmac'}));

    if ( $postdata{'oldmac'} && $postdata{'oldmac'} ne $postdata{'mac'} ) {
        $logger->info(
            "oldmac ($postdata{'oldmac'}) and newmac ($postdata{'mac'}) are different for $postdata{'ip'} - closing ip6log entry"
        );
        pf::ip6log::close($postdata{'ip'});
    } elsif ($postdata{'oldip'} && $postdata{'oldip'} ne $postdata{'ip'}) {
        $logger->info(
            "oldip ($postdata{'oldip'}) and newip ($postdata{'ip'}) are different for $postdata{'mac'} - closing ip6log entry"
        );
        pf::ip6log::close($postdata{'oldip'});
    }

    return (pf::ip6log::open($postdata{'ip'}, $postdata{'mac'}, $postdata{'ip_type'}, $postdata{'lease_length'}));
}

sub unreg_node_for_pid : Public:AllowedAsAction(pid, $pid) {
    my ($class, %postdata) = @_;
    my @require = qw(pid);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);
    my $pid = $postdata{'pid'};

    my @node_infos = pf::node::node_view_reg_pid($pid);
    my $count = scalar(@node_infos);
    $logger->info("Unregistering $count node(s) for $pid");

    foreach my $node_info ( @node_infos ) {
        pf::node::node_deregister($node_info->{'mac'});
        pf::enforcement::reevaluate_access( $node_info->{'mac'}, 'manage_deregister' );
    }

    return $count;
}

sub synchronize_locationlog : Public {
    my ( $class, $switch, $switch_ip, $switch_mac, $ifIndex, $vlan, $mac, $voip_status, $connection_type, $connection_sub_type, $user_name, $ssid, $stripped_user_name, $realm, $role, $ifDesc, $switch_id, $multi_auth, $teap_username, $teap_machinename) = @_;

    return (pf::locationlog::locationlog_synchronize($switch, $switch_ip, $switch_mac, $ifIndex, $vlan, $mac, $voip_status, $connection_type, $connection_sub_type, $user_name, $ssid, $stripped_user_name, $realm, $role, $ifDesc, $switch_id, $multi_auth, $teap_username, $teap_machinename));
}

sub open_iplog : Public {
    my ( $class, $mac, $ip, $lease_length ) = @_;

    return (pf::ip4log::open($ip, $mac, $lease_length));
}

sub close_iplog : Public {
    my ( $class, $ip ) = @_;

    return (pf::ip4log::close($ip));
}

sub ipset_node_update : Public {
    my ( $class, $oldip, $srcip, $srcmac ) = @_;

    return(pf::ipset->update_node($oldip, $srcip, $srcmac));
}

sub firewallsso : Public :Queue {
    my ( $class, %postdata ) = @_;
    my @require = qw(method mac ip timeout);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    return pf::firewallsso::do_sso(%postdata);
}

sub ReAssignVlan : Public : Fork :Queue {
    my ($class, $postdata )  = @_;
    my @require = qw(connection_type switch mac ifIndex);
    my @found = grep {exists $postdata->{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    if ( not defined( $postdata->{'connection_type'} )) {
        $logger->error("Connection type is unknown. Could not reassign VLAN.");
        return;
    }

    my $switch = pf::SwitchFactory->instantiate( $postdata->{'switch'}, {locationlog => pf::locationlog::locationlog_view_open_mac($postdata->{'mac'})} );
    unless ($switch) {
        $logger->error("switch $postdata->{'switch'} not found for ReAssignVlan");
        return;
    }

    my $filter = pf::access_filter::switch->new;
    $filter->filterSwitch('reevaluate',\$switch, $postdata);

    sleep $pf::config::Config{'fencing'}{'wait_for_redirect'};

    # SNMP traps connections need to be handled specially to account for port-security etc.
    if ( ($postdata->{'connection_type'} & $pf::config::WIRED_SNMP_TRAPS) == $pf::config::WIRED_SNMP_TRAPS ) {
        _reassignSNMPConnections($switch, $postdata->{'mac'}, $postdata->{'ifIndex'}, $postdata->{'connection_type'} );
    }
    elsif ( $postdata->{'connection_type'} & $pf::config::WIRED) {
        # Honours the switch host mode: a multi-auth port gets a per-session RADIUS
        # CoA/Disconnect instead of a port bounce that would drop its other endpoints.
        my $deauthTechnique = $switch->wiredReevaluationDeauthTechnique( $postdata->{'connection_type'} );
        unless (defined $deauthTechnique) {
            $logger->error("Could not reassign VLAN of $postdata->{'mac'} on ifIndex $postdata->{'ifIndex'} of switch ".$switch->{'_id'}.": no deauthentication technique");
            return;
        }
        $logger->debug("reassigning VLAN of $postdata->{'mac'} on ifIndex $postdata->{'ifIndex'} of switch ".$switch->{'_id'}." with $deauthTechnique");
        $switch->$deauthTechnique( $postdata->{'ifIndex'}, $postdata->{'mac'} );
    }
    else {
        $logger->error("Connection type is not wired. Could not reassign VLAN.");
    }
}

sub rebless_switch {
    my ($switch) = @_;
    if (ref($switch) eq 'HASH') {
        my $type = $switch->{_type};
        my $module = exists $pf::SwitchFactory::TemplateSwitches{$type} ? "pf::Switch::Template" : "pf::Switch::$type";
        Module::Load::load($module);
        return bless($switch, $module);
    }

    return $switch;
}

=head2 ReAssignVlan_in_queue

ReAssignVlan_in_queue is use to localy use ReAssignVlan function in pfqueue to get rid of perl modules that crashed apache

=cut

sub ReAssignVlan_in_queue : Public :Queue {
    my ($class, $postdata )  = @_;
    my $client = pf::api::queue->new(queue => 'priority');
    $client->notify( 'ReAssignVlan', $postdata );
}

sub desAssociate : Public : Fork :Queue {
    my ($class, $postdata )  = @_;
    my @require = qw(switch mac connection_type ifIndex);
    my @found = grep {exists $postdata->{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    my $switch = pf::SwitchFactory->instantiate($postdata->{'switch'}, {locationlog => pf::locationlog::locationlog_view_open_mac($postdata->{'mac'})});
    unless ($switch) {
        $logger->error("switch $postdata->{'switch'} not found for desAssociate");
        return;
    }

    my $filter = pf::access_filter::switch->new;
    $filter->filterSwitch('reevaluate',\$switch, $postdata);

    my ($switchdeauthMethod, $deauthTechniques) = $switch->deauthTechniques($switch->{'_deauthMethod'}, $postdata->{'connection_type'});

    # sleep long enough to give the device enough time to fetch the redirection page.
    sleep $pf::config::Config{'fencing'}{'wait_for_redirect'};

    $logger->info("[$postdata->{'mac'}] DesAssociating mac on switch (".$switch->{'_id'}.")");
    $switch->$deauthTechniques($postdata->{'mac'});
}

=head2 desAssociate_in_queue

desAssociate is use to localy use desAssociate function in pfqueue to get rid of perl modules that crashed apache

=cut

sub desAssociate_in_queue : Public :Queue {
    my ($class, $postdata )  = @_;
    my $client = pf::api::queue->new(queue => 'priority');
    $client->notify( 'desAssociate', $postdata );
}


sub firewall : Public :Queue {
    my ($class, %postdata )  = @_;
    my @require = qw(mac);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    # verify if firewall rule is ok
    my $inline = new pf::inline::custom();
    $inline->performInlineEnforcement($postdata{'mac'});
}


# Handle connection types $WIRED_SNMP_TRAPS
sub _reassignSNMPConnections {
    my ( $switch, $mac, $ifIndex, $connection_type ) = @_;
    # find open non VOIP entries in locationlog. Fail if none found.
    my @locationlog = pf::locationlog::locationlog_view_open_switchport_no_VoIP( $switch->{_id}, $ifIndex );
    unless ( (@locationlog) && ( scalar(@locationlog) > 0 ) && ( $locationlog[0]->{'mac'} ne '' ) ) {
        $logger->warn(
            "received reAssignVlan trap on (".$switch->{'_id'}.") ifIndex $ifIndex but can't determine non VoIP MAC"
        );
        return;
    }

    # case PORTSEC : When doing port-security we need to reassign the VLAN before
    # bouncing the port.
    if ( $switch->isPortSecurityEnabled($ifIndex) ) {
        $logger->info( "security traps are configured on (".$switch->{'_id'}.") ifIndex $ifIndex. Re-assigning VLAN" );

        _node_determine_and_set_into_VLAN( $mac, $switch, $ifIndex, $connection_type );

        # We treat phones differently. We never bounce their ports except if there is an outstanding
        # security_event.
        if ( $switch->hasPhoneAtIfIndex($ifIndex)  ) {
            my @security_events = pf::security_event::security_event_view_open_desc($mac);
            if ( scalar(@security_events) == 0 ) {
                $logger->warn("VLAN changed and is behind VoIP phone. Not bouncing the port!");
                return;
            }
        }

    } # end case PORTSEC

    $logger->info( "Flipping admin status on switch (".$switch->{'_id'}.") ifIndex $ifIndex. " );
    $switch->bouncePort($ifIndex);
}

=head2 _node_determine_and_set_into_VLAN

Set the vlan for the node on the switch

=cut

sub _node_determine_and_set_into_VLAN {
    my ( $mac, $switch, $ifIndex, $connection_type ) = @_;

    my $role_obj = new pf::role::custom();
    my $args = {
        mac => $mac,
        node_info => pf::node::node_attributes($mac),
        switch => $switch,
        ifIndex => $ifIndex,
        connection_type => $connection_type,
        profile => pf::Connection::ProfileFactory->instantiate($mac),
    };

    my $role = $role_obj->fetchRoleForNode($args);
    my $vlan = $role->{vlan} || $switch->getVlanByName($role->{role});

    my %locker_ref;

    $switch->setVlan(
        $ifIndex,
        $vlan,
        \%locker_ref,
        $mac
    );
}


=head2 security_event_delayed_run

runs the delayed security_event now

=cut

sub security_event_delayed_run : Public {
    my ($self, $security_event) = @_;
    pf::security_event::_security_event_run_delayed($security_event);
    return ;
}

=head2 trigger_violation

For backward compatibility purposes. Points to the new name of the subroutine (trigger_security_event)

=cut

sub trigger_violation :Public {
  return trigger_security_event(@_);
}

=head2 trigger_security_event

Trigger a security_event

=cut

sub trigger_security_event : Public :AllowedAsAction(mac, $mac, tid, TYPEID, type, TYPE) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac tid type);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    return (pf::security_event::security_event_trigger( { 'mac' => $postdata{'mac'}, 'tid' => $postdata{'tid'}, 'type' => $postdata{'type'}, 'notes' => $postdata{'notes'} } ));
}

=head2 release_all_security_events

Release all security_events for a node

=cut

sub release_all_security_events : Public:AllowedAsAction($mac){
    my ($class, $mac) = @_;
    $mac = pf::util::clean_mac($mac);
    die "Missing MAC address" unless($mac);
    my $closed_security_event = 0;
    foreach my $security_event (pf::security_event::security_event_view_open($mac)){
        $logger->info("Releasing security_event $security_event->{security_event_id} for $mac though release_all_security_events");
        if(pf::security_event::security_event_force_close($mac,$security_event->{security_event_id})){
            $closed_security_event += 1;
        }
        else {
            $logger->error("Cannot close security_event $security_event->{security_event_id} for $mac");
        }
    }
    return $closed_security_event;
}


=head2 add_node

Modify a node

=cut

sub modify_node : Public :AllowedAsAction(mac, $mac) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    if (defined($postdata{'unregdate'})) {
        if (pf::util::valid_date($postdata{'unregdate'})) {
            $postdata{'unregdate'} = pf::config::dynamic_unreg_date($postdata{'unregdate'});
        } else {
            $postdata{'unregdate'} = pf::config::access_duration($postdata{'unregdate'});
        }
    }
    pf::node::node_modify($postdata{'mac'}, %postdata);
    return;
}

=head2 register_node

Register a node

=cut

sub register_node : Public :AllowedAsAction(mac, $mac, pid, $pid) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac pid);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    return pf::node::node_register($postdata{'mac'}, $postdata{'pid'}, %postdata);
}

=head2 deregister_node

Deregister a node

=cut

sub deregister_node : Public :Queue {
    my ($class, %postdata )  = @_;
    my @require = qw(mac);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    return pf::node::node_deregister($postdata{'mac'}, %postdata);
}

=head2 deregister_node_on_acct_stop

Deregister a node following an Accounting-Stop, unless the node was
(re)registered after the Stop was received.

On 802.1X ports the NAS can send the Accounting-Stop of a previous session
(e.g. the machine-auth session on Windows logon, or the MAB session when the
supplicant starts) a few seconds *after* the Access-Accept of the new session.
Deregistering unconditionally in that case unregisters a node that has just
been auto-registered and resets its regdate/unregdate, even though the
device is connected and authorized.

The comparison is done against the time the Stop was received minus
ACCT_STOP_REG_TOLERANCE seconds, to absorb clock skew between cluster
members (the Stop and the authentication can be handled by different nodes).

=cut

sub deregister_node_on_acct_stop : Public {
    my ($class, %args) = @_;
    my $mac = $args{'mac'} or return;
    my $stop_time  = $args{'stop_time'}       // '';
    my $threshold  = $args{'stop_threshold'}  // '';
    my $session_id = $args{'acct_session_id'} // '';

    my $node = pf::node::node_view($mac);
    if (!$node || ($node->{'status'} // '') ne $pf::constants::node::STATUS_REGISTERED) {
        $logger->debug("Accounting-Stop for $mac: node is not registered, nothing to do");
        return;
    }

    my $regdate = $node->{'regdate'} // '';
    if ($threshold ne '' && $regdate ne '' && $regdate !~ /^0000-00-00/ && $regdate ge $threshold) {
        $logger->info("Ignoring Accounting-Stop for $mac (Acct-Session-Id: '$session_id', received $stop_time): "
            . "node was registered at $regdate, after the Stop threshold $threshold. "
            . "The Stop belongs to a previous session, keeping the node registered");
        return;
    }

    $logger->info("Unregistering $mac on Accounting-Stop (Acct-Session-Id: '$session_id', received $stop_time, regdate $regdate)");
    return pf::node::node_deregister($mac);
}

=head2 register_node_ip

Register a node by IP address

=cut

sub register_node_ip : Public :AllowedAsAction(ip, $ip, pid, $pid) {
    my ($class, %postdata )  = @_;
    my @require = qw(ip pid);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    my $mac = pf::ip4log::ip2mac($postdata{'ip'});
    die "Cannot find host with IP address $postdata{'ip'}" unless $mac;

    return pf::node::node_register($mac, $postdata{'pid'}, %postdata);
}

=head2 deregister_node_ip

Deregister a node by IP address

=cut

sub deregister_node_ip : Public:AllowedAsAction(ip, $ip) {
    my ($class, %postdata )  = @_;
    my @require = qw(ip);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    my $mac = pf::ip4log::ip2mac($postdata{'ip'});
    die "Cannot find host with IP address $postdata{'ip'}" unless $mac;

    return pf::node::node_deregister($mac, %postdata);
}

=head2 node_information

Return all the node attributes

=cut

sub node_information : Public {
    my ($class, %postdata )  = @_;
    my @require = qw(mac);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    my $node_info = pf::node::node_view($postdata{'mac'});
    return $node_info;
}

=head2 synced_file_directories

The directories that hold the files the members of a cluster exchange

=cut

sub synced_file_directories {
    require fingerbank::FilePath;
    return (
        $conf_dir,
        "$install_dir/raddb/certs",
        $captiveportal_profile_templates_path,
        dirname($fingerbank::FilePath::CONF_FILE),
        dirname($fingerbank::FilePath::UPSTREAM_DB_FILE),
    );
}

=head2 assert_synced_file_path

Die unless the path is inside one of the directories of synced_file_directories

=cut

sub assert_synced_file_path {
    my ($path) = @_;
    die "No path given\n" unless defined $path && !ref($path) && length($path);
    die "$path has invalid characters\n" if $path =~ m{(?:^|/)\.\.(?:/|$)} || $path =~ /\0/;
    foreach my $dir (synced_file_directories()) {
        (my $prefix = $dir) =~ s{/+$}{};
        return 1 if $path =~ m{^\Q$prefix\E/+[^/]};
    }
    die "$path is not a file that can be synchronized\n";
}

sub notify_configfile_changed : Public {
    my ($class, %postdata) = @_;
    my @require = qw(server conf_file);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require, \@found);
    assert_synced_file_path($postdata{conf_file});

    # we light expire pfconfig cluster configuration on this server so it uses the distributed configuration
    my $payload = {
        method => "expire",
        namespace => 'config::Cluster',
        light => 1,
    };
    pfconfig::util::fetch_decode_socket(encode_json($payload));

    my $master_server = pf::cluster::find_server_by_hostname($postdata{server});
    die "Master server is not in configuration" unless ($master_server);

    my $apiclient = pf::cluster::api_client($master_server->{management_ip});

    eval {
        my %data = ( conf_file => $postdata{conf_file} );
        my ($result, $mode) = $apiclient->call( 'download_configfile', %data );
        pf::util::safe_file_update($postdata{conf_file}, $result, undef, $mode);

        $logger->info("Successfully downloaded configuration $postdata{conf_file} from $postdata{server}");
    };
    if($@){
        $logger->error("Couldn't download configuration file $postdata{conf_file} from $postdata{server}. $@");
        die $@;
    }

    return 1;
}

sub download_configfile : Public {
    my ($class, %postdata) = @_;
    my @require = qw(conf_file);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require, \@found);
    assert_synced_file_path($postdata{conf_file});

    die "Config file $postdata{conf_file} doesn't exist" unless(-f $postdata{conf_file});
    my $config = read_file($postdata{conf_file});
    # Apply the original source file's mode as-is
    my $mode = (stat($postdata{conf_file}))[2];

    return ($config, $mode);
}

sub distant_download_configfile : Public {
    my ($class, %postdata) = @_;
    my @require = qw(conf_file from);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require, \@found);

    my $file = $postdata{conf_file};
    assert_synced_file_path($file);
    my %data = ( conf_file => $file );
    # The file can be big (e.g. the Fingerbank database) and the link slow: abort only when the transfer stalls
    my $apiclient = pf::cluster::api_client($postdata{from}, timeout_ms => 0, low_speed_limit => 1, low_speed_time => 120);
    my ($result, $mode) = $apiclient->call( 'download_configfile', %data );
    pf::util::safe_file_update($file, $result, undef, $mode);
    return 1;
}

our $ALLOWED_PATHS_TO_BE_EMPTIED = qr/^\Q$captiveportal_profile_templates_path\E\/[^\.]/;

our $ALLOWED_DELETED_PATHS = qr/^\Q$captiveportal_profile_templates_path\E\/[^\.]/;

=head2 directory_empty

Empty a directory of all its files

=cut

sub directory_empty : Public {
    my ($class, $dir) = @_;
    die "$dir has invalid characters " if $dir =~ /(\.\.)/;
    die "$dir is not allowed to be empty" unless $dir =~ $ALLOWED_PATHS_TO_BE_EMPTIED;
    pf::util::empty_dir($dir);
}

=head2 delete_files

Delete files

=cut

sub delete_files : Public {
    my ($class, $files) = @_;
    foreach my $file (@$files) {
        die "$file has invalid characters " if $file =~ /(\.\.)/;
        die "$file is not allowed to be deleted" unless $file =~ $ALLOWED_DELETED_PATHS;
    }
    unlink(@$files);
}

sub expire_cluster : Public {
    my ($class, %postdata) = @_;
    my @require = qw(namespace conf_file);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require, \@found);


    $postdata{light} = 0;
    expire($class, %postdata);

    my @failed;
    foreach my $server (pf::cluster::config_enabled_servers()){
        next if($pf::cluster::host_id eq $server->{host});
        my $apiclient = pf::cluster::api_client($server->{management_ip});
        my %data = (
            namespace => $postdata{namespace},
            light => 1
        );
        eval {
            $apiclient->call('expire', %data );
        };

        if($@){
            $logger->error("An error occured while expiring the configuration on $server->{management_ip}. $@");
            push @failed, $server->{host};
            next;
        }

        %data = (
            conf_file => $postdata{conf_file},
            server => $pf::cluster::host_id,
        );

        eval {
            $apiclient->call('notify_configfile_changed', %data);
        };

        if($@){
            $logger->error("An error occured while notifying the change of configuration on $server->{management_ip}. $@");
            push @failed, $server->{host};
            next;
        }

        eval {
            $apiclient->call('set_config_version', version => pf::config::cluster::get_config_version());
        };

        if($@){
            $logger->error("An error occured while pushing the configuration version ID to $server->{management_ip}. $@");
            push @failed, $server->{host};
            next;
        }
    }

    if(@failed){
        die "Failed to sync configuration on server(s) ".join(',',@failed);
    }

    return 1;
}

sub expire : Public {
    my ($class, %postdata ) = @_;
    my @require = qw(namespace light);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require, \@found);

    my $all = $postdata{namespace} eq "__all__" ? 1 : 0;
    if($all){
        pfconfig::util::socket_expire(light => $postdata{light});
    }
    else{
        pfconfig::util::socket_expire(namespace => $postdata{namespace}, light => $postdata{light});
    }
    # There are currently no errors returned
    return { error => 0 };
}

=head2 add_person

Add a new person

=cut

sub add_person : Public :AllowedAsAction(pid, $pid) {
    my ($class, %params) = @_;
    my @require = qw(pid);
    my @found = grep {exists $params{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);
    my $pid    = delete $params{pid};
    my $sendmail = delete $params{sendmail};
    if(pf::person::person_exist($pid)) {
        my $msg = "person $pid already exists\n";
        $logger->error($msg);
        die $msg;
    }
    my $result = pf::person::person_modify($pid, %params);
    unless ($result) {
        my $msg = "Unable to create user $pid\n";
        $logger->error($msg);
        die $msg;
    }
    $logger->info("Created user account $pid.");
    # Add the registration window to the actions
    _update_person_actions(\%params);
    my $password = pf::password::generate($pid, $params{actions}, $params{password});
    unless ($password) {
        my $msg = "Unable to generate password\n";
        $logger->error($msg);
        die $msg;
    }

    return 1;
}

sub _update_person_actions {
    my ($params) = @_;
    $params->{actions} ||= [];
    if(exists $params->{valid_from}) {
        push(@{$params->{actions}}, {type => 'valid_from', value => delete $params->{valid_from}});
    }
    if(exists $params->{expiration} ) {
        push(@{$params->{actions}}, {type => 'expiration', value => delete $params->{expiration}});
    }
    if(exists $params->{access_level} ) {
        push(@{$params->{actions}}, {type => 'set_access_level', value => delete $params->{access_level}});
    }
    if(exists $params->{sponsor} ) {
        push(@{$params->{actions}}, {type => 'mark_as_sponsor', value => delete $params->{sponsor}});
    }
    if(exists $params->{role} ) {
        push(@{$params->{actions}}, {type => 'set_role', value => delete $params->{role}});
    }
    if(exists $params->{access_duration} ) {
        push(@{$params->{actions}}, {type => 'set_access_duration', value => delete $params->{access_duration}});
    }
    if(exists $params->{unreg_date} ) {
        push(@{$params->{actions}}, {type => 'set_unreg_date', value => delete $params->{unreg_date}});
    }
}

=head2 view_person

View a person entry

=cut

sub view_person : Public {
    my ($class,$pid) = @_;
    unless(pf::person::person_exist($pid)) {
        my $msg = "person $pid does not exist\n";
        $logger->error($msg);
        die $msg;
    }
    my $person = pf::person::person_view($pid);
    unless ($person) {
        my $msg = "Error retrieving $pid\n";
        $logger->error($msg);
        die $msg;
    }
    return $person;
}

=head2 modify_person

Modify an existing person

=cut

sub modify_person : Public :AllowedAsAction(pid, $pid) {
    my ($class, %params) = @_;
    my @require = qw(pid);
    my @found = grep {exists $params{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);
    my $pid = delete $params{pid};
    unless(pf::person::person_exist($pid)) {
        my $msg = "person $pid does not exist\n";
        $logger->error($msg);
        die $msg;
    }
    my $person = pf::person::person_view($pid);
    %params = (%$person,%params);
    _update_person_actions(\%params);
    pf::password::modify_actions( { pid => $pid},$params{actions});
    my $result = pf::person::person_modify($pid, %params);
    return $result;
}

=head2 delete_person

Delete a person

=cut

sub delete_person {
    my ($class,$pid) = @_;
    my $result = pf::person::person_delete($pid);
    return $result;
}

=head2 trigger_scan

Check if we have to launch a scan for the device

=cut

sub trigger_scan :Public :Fork :AllowedAsAction($ip, mac, $mac, net_type, TYPE) {
    my ($class, %postdata )  = @_;
    my @require = qw(ip mac net_type);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    return unless scalar keys %pf::config::ConfigScan;
    my $profile = pf::Connection::ProfileFactory->instantiate($postdata{'mac'});
    my @scanners = $profile->findScans($postdata{'mac'});
    my ($added, $current_scan);

    return unless scalar(@scanners) > 0; # return if there's no scanners available

    if ( $postdata{'net_type'} eq 'registration' ) { # On Registration Scans

        if( any { pf::util::isenabled($_->{'_registration'}) } @scanners ) {
            $added = pf::security_event::security_event_add( $postdata{'mac'}, $pf::constants::scan::SCAN_SECURITY_EVENT_ID, (ticket_ref => "Scan in progress, started at: ".mysql_date()));
        }

        return if (!defined($added) || $added == 0 || $added == -1);

        return if(pf::security_event::security_event_scaning($postdata{'mac'},$pf::constants::scan::SCAN_SECURITY_EVENT_ID));

        $current_scan = pop @scanners;

        while(defined($current_scan)){

            if(pf::util::isenabled($current_scan->{'_registration'})){

                $logger->info("On Registration Scan - Current Scan Engine is : $current_scan");

                sleep $pf::config::Config{'fencing'}{'wait_for_redirect'};

                pf::scan::run_scan($postdata{'ip'}, $postdata{'mac'}, $current_scan);
            }
            $current_scan = pop @scanners;
        }

    } elsif ( pf::util::is_prod_interface($postdata{'net_type'}) ) { # Post Registration Scans

        if( any { pf::util::isenabled($_->{'_post_registration'}) } @scanners ) {
            $added = pf::security_event::security_event_add( $postdata{'mac'}, $pf::constants::scan::POST_SCAN_SECURITY_EVENT_ID, (ticket_ref => "Scan in progress, started at: ".mysql_date()));
        }

        return if (!defined($added) || $added == 0 || $added == -1);

        return if(pf::security_event::security_event_scaning($postdata{'mac'},$pf::constants::scan::POST_SCAN_SECURITY_EVENT_ID));

        $current_scan = pop @scanners;

        while(defined($current_scan)){

            if(pf::util::isenabled($current_scan->{'_post_registration'})){

                $logger->info("Post Registration Scan - Current Scan Engine is : $current_scan");

                sleep $pf::config::Config{'fencing'}{'wait_for_redirect'};

                pf::scan::run_scan($postdata{'ip'}, $postdata{'mac'}, $current_scan);
            }
            $current_scan = pop @scanners;
        }

    } else { # Pre Registration Scans

        if (any { pf::util::isenabled($_->{'_pre_registration'}) } @scanners ) {
                $added = pf::security_event::security_event_add( $postdata{'mac'}, $pf::constants::scan::PRE_SCAN_SECURITY_EVENT_ID, (ticket_ref => "Scan in progress, started at: ".mysql_date()));
            }

        return if (!defined($added) || $added == 0 || $added == -1);

        return if(pf::security_event::security_event_scaning($postdata{'mac'},$pf::constants::scan::PRE_SCAN_SECURITY_EVENT_ID));

        $current_scan = pop @scanners;

        while(defined($current_scan)){ 

            if(pf::util::isenabled($current_scan->{'_pre_registration'})){
                
                $logger->info("Pre Registration Scan - Current Scan Engine is : $current_scan");

                sleep $pf::config::Config{'fencing'}{'wait_for_redirect'};

                pf::scan::run_scan($postdata{'ip'}, $postdata{'mac'}, $current_scan);
            }

            $current_scan = pop @scanners;
        }
    }
    
    return;
}

=head2 start_scan

Start a scan for a device

=cut

sub start_scan : Public {
    my ($self, %postdata) = @_;
    my @require = qw(ip);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    pf::scan::run_scan($postdata{'ip'}, $postdata{'mac'});
}

=head2 close_security_event

Close a security_event

=cut

sub close_security_event :Public :AllowedAsAction(mac, $mac, security_event_id , SECURITY_EVENT_ID) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac security_event_id);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    if(defined($postdata{force}) && $postdata{force}) {
        return pf::security_event::security_event_force_close($postdata{'mac'}, $postdata{'security_event_id'})
    }
    else {
        my $grace = pf::security_event::security_event_close($postdata{'mac'}, $postdata{'security_event_id'});
        if ( $grace == -1 ) {
            $logger->warn("Problem trying to close security_event");
            return $pf::config::FALSE;
        }
        return $pf::config::TRUE;
    }
}

=head2 dynamic_register_node

Register a node based on mac username
Per example fetch the current user connected on a device through a scan and register it.

=cut

sub dynamic_register_node : Public :AllowedAsAction(mac, $mac, username, $username) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac username);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    my $profile = pf::Connection::ProfileFactory->instantiate($postdata{'mac'});
    my $node_info = pf::node::node_view($postdata{'mac'});
    # We try this although the realm is not mandatory in case it proves to be useful in the future
    my @sources = $profile->getFilteredAuthenticationSources($postdata{'username'}, $postdata{'realm'});
    my $stripped_user = '';

    my $params = {
        username => $postdata{'username'},
        connection_type => $node_info->{'last_connection_type'},
        SSID => $node_info->{'last_ssid'},
        stripped_user_name => $stripped_user,
        realm => $node_info->{'realm'},
        context => $pf::constants::realm::RADIUS_CONTEXT,
        mac => $postdata{'mac'},
    };
    # Like the 802.1X/MAB role computation (pf::role::_connection_params)
    $params->{'computer_name'} = $node_info->{'computername'} if defined $node_info->{'computername'};

    my $matched = pf::authentication::match2([@sources], $params);
    unless ($matched) {
        $logger->warn("Did not find any actions to match");
        return;
    }
    my $values = $matched->{values};
    my $role = $values->{$Actions::SET_ROLE};
    my $unregdate = $values->{$Actions::SET_UNREG_DATE};
    my $time_balance =  $values->{$Actions::SET_TIME_BALANCE};
    my $bandwidth_balance =  $values->{$Actions::SET_BANDWIDTH_BALANCE};
    my $source = $matched->{source_id};
    if (defined $unregdate) {
        my %info = (
            'unregdate' => $unregdate,
            'category' => $role,
            'autoreg' => 'no',
            'pid' => $postdata{'username'},
            'source'  => $source,
            'portal'  => $profile->getName,
            'status' => 'reg',
        );
        if (defined $role) {
            %info = (%info, (category => $role));
        }
        if (defined $time_balance) {
            %info = (%info, (time_balance => pf::util::normalize_time($time_balance)));
        }
        if (defined $bandwidth_balance) {
            %info = (%info, (bandwidth_balance => pf::util::unpretty_bandwidth($bandwidth_balance)));
        }
        pf::node::node_register($postdata{'mac'}, $postdata{'username'}, %info);
        pf::enforcement::reevaluate_access( $postdata{'mac'}, 'manage_register' );
    }
}

=head2 fingerbank_lookup

=cut

sub fingerbank_lookup : Public :AllowedAsAction(mac, $mac) {
    my ($class, %params) = @_;
    my @require = qw(mac);
    my @found = grep {exists $params{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);
    pf::fingerbank::process($params{'mac'},$pf::config::TRUE);
}

=head2 fingerbank_process

=cut

sub fingerbank_process : Public :Queue {
    my ( $class, $mac, $overrides ) = @_;
    pf::fingerbank::process($mac, undef, $overrides);
}

=head2 fingerbank_process_retry

Process a device again after a failed Fingerbank lookup, scheduled by pf::fingerbank::process

=cut

sub fingerbank_process_retry : Public :Queue {
    my ( $class, $mac, $overrides ) = @_;
    pf::fingerbank::process($mac, undef, $overrides, retry => 1);
}

=head2 fingerbank_update_component

=cut

sub fingerbank_update_component : Public : Fork :Queue {
    my ( $class, %postdata ) = @_;
    my @require = qw(action);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,\@found);

    if(defined($postdata{'fork_to_queue'}) && $postdata{'fork_to_queue'}) {
        delete $postdata{'fork_to_queue'};
        $logger->info("Sending fingerbank component update to local queue.");
        pf::api::queue->new->notify('fingerbank_update_component', %postdata);
        return (200, "Sent to local queue");
    }

    my $action = $pf::fingerbank::ACTION_MAP{$postdata{action}};
    my ($status, $status_msg);
    if(defined($action)){
        ( $status, $status_msg ) = $action->();
        $status_msg //= "";
    }
    else {
        $status = 404;
        $status_msg = "Couldn't find action ".$postdata{action};
    }

    if(defined($postdata{email_admin}) && $postdata{email_admin}){
        pf::config::util::pfmailer(( subject => 'Fingerbank - '.$postdata{action}.' status', message => $status_msg ));
    }

    return ($status, $status_msg);
}

=head2 throw

Method throw for testing purposes

=cut

sub throw : Public {
    die "This will always die\n";
}

=head2 detect_computername_change

Will determine if a hostname has changed from what is currently stored in the DB
Will try to trigger a security_event with the trigger internal::hostname_change

=cut

sub detect_computername_change : Public {
    my ( $class, $mac, $new_computername ) = @_;
    my $node_attributes = pf::node::node_attributes($mac);

    if(defined($node_attributes->{computername}) && $node_attributes->{computername}){
        if($node_attributes->{computername} ne $new_computername){
            $logger->warn(
              "Computername change detected ".
              "( ".$node_attributes->{computername}." -> $new_computername ).".
              "Possible MAC spoofing.");

            pf::security_event::security_event_trigger( { 'mac' => $mac, 'tid' => "hostname_change", 'type' => "internal" } );
            return 1;
        }
    }
    return 0;
}

=head2 detect_computername_change

Will determine if a connection type transport has changed between requests
Will try to trigger a security_event with the trigger internal::connection_type_change

=cut

sub detect_connection_type_transport_change : Public :Queue {
    my ($class, $mac, $current_connection) = @_;

    my $locationlog = pf::locationlog::locationlog_view_open_mac($mac);
    if($locationlog) {
        my $old_connection = pf::Connection->new;
        $old_connection->backwardCompatibleToAttributes($locationlog->{connection_type});
        my $old_transport = $old_connection->transport;
        my $current_transport = $current_connection->transport;
        if($old_transport ne $current_transport) {
            $logger->info("Device transport has changed from $old_transport to $current_transport.");
            pf::security_event::security_event_trigger( { 'mac' => $mac, 'tid' => "connection_type_change", 'type' => "internal" } );
        }
        else {
            $logger->debug("Device transport hasn't changed ($old_transport)");
        }
    } 
    else {
        $logger->debug("Not performing connection type change detection for this device since there is no previously opened locationlog entry");
    }
}

=head2 reevaluate_access

Reevaluate the access of the mac address.

=cut

sub reevaluate_access : Public :AllowedAsAction(mac, $mac, reason, $reason) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac reason);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,\@found);


    pf::enforcement::reevaluate_access( $postdata{'mac'}, $postdata{'reason'} );
}

=head2 process_dhcpv4

Processes a DHCPv4 request through the pf::dhcp::processor_v4 module
The UDP payload must be base 64 encoded.

=cut

sub process_dhcpv4 : Public :Queue {
    my ($class, %postdata) = @_;
    my @require = qw(src_mac src_ip dest_mac dest_ip is_inline_vlan interface interface_ip interface_vlan net_type);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,\@found);

    my $dhcpv4Processor = pf::dhcp::processor_v4->new(%postdata);
    $dhcpv4Processor->process_packet();

    return $pf::config::TRUE;
}

=head2 process_dhcpv6

Processes a DHCPv6 udp payload to extract the fingerprint and enterprise ID.
It then uses these in Fingerbank and records them in the database.

The UDP payload must be base 64 encoded.

=cut

sub process_dhcpv6 : Public :Queue {
    my ( $class, $udp_payload ) = @_;

    my $dhcpv6Processor = pf::dhcp::processor_v6->new();
    $dhcpv6Processor->process_packet($udp_payload);
}

=head2 process_dhcp_event

Processes a DHCP packet forwarded by the fingerbank-collector (the
pfdhcplistener replacement). The collector sniffs raw DHCP frames off the wire
and ships the base64-encoded UDP payload here through the pfconnector-server,
which relays it over the webservices JSON-RPC endpoint.

Unlike pfdhcplistener, the collector has no listening interface, so it cannot
provide the interface/VLAN context process_dhcpv4 normally receives. We
synthesize it: collector-forwarded traffic is never inline (is_inline_vlan=0),
which is the only code path that reads interface/interface_ip/interface_vlan;
the remaining uses are log/statsd strings. net_type is set to 'internal' so
pf::util::is_prod_interface() returns false and DHCP packets do not trigger
per-packet post-registration conformity scans (which is how pfdhcplistener
behaved on a normal 'internal' capture interface).

Expects: version (4 or 6), payload (base64 UDP payload), and optionally
src_mac, dst_mac, src_ip, dst_ip. DHCPv6 is delegated to process_dhcpv6, whose
processor base64-decodes the payload itself.

=cut

sub process_dhcp_event : Public {
    my ($class, %postdata) = @_;
    my @require = qw(version payload);
    my @found = grep { exists $postdata{$_} } @require;
    return unless pf::util::validate_argv(\@require, \@found);

    my $version = $postdata{'version'};

    # DHCPv6: the v6 processor base64-decodes the payload itself, so hand it the
    # base64 string verbatim through the existing entry point.
    if ($version == 6) {
        return $class->process_dhcpv6($postdata{'payload'});
    }

    if ($version != 4) {
        $logger->warn("process_dhcp_event: unsupported DHCP version '$version'");
        return;
    }

    my $payload = MIME::Base64::decode_base64($postdata{'payload'});
    unless (length($payload)) {
        $logger->warn("process_dhcp_event: empty DHCPv4 payload");
        return;
    }

    my $dhcp;
    eval { $dhcp = pf::util::dhcp::decode_dhcp($payload); };
    if ($@ || !$dhcp) {
        $logger->warn("process_dhcp_event: unable to decode DHCPv4 packet: $@");
        return;
    }

    # Frame massaging mirrors pfdhcplistener: chaddr is the full 16-byte hardware
    # address field; the node MAC is its first 6 bytes.
    my $dhcp_mac = pf::util::clean_mac(substr($dhcp->{'chaddr'}, 0, 12));
    if ($dhcp_mac ne "00:00:00:00:00:00" && !pf::util::valid_mac($dhcp_mac)) {
        $logger->debug("process_dhcp_event: invalid CHADDR ($dhcp_mac), skipping");
        return;
    }
    unless ($dhcp_mac) {
        $logger->debug("process_dhcp_event: chaddr is undefined, skipping");
        return;
    }
    $dhcp->{'chaddr'}   = $dhcp_mac;
    $dhcp->{'src_mac'}  = pf::util::clean_mac($postdata{'src_mac'} // '');
    $dhcp->{'dest_mac'} = pf::util::clean_mac($postdata{'dst_mac'}) if defined $postdata{'dst_mac'};
    $dhcp->{'src_ip'}   = $postdata{'src_ip'} if defined $postdata{'src_ip'};
    $dhcp->{'dest_ip'}  = $postdata{'dst_ip'} if defined $postdata{'dst_ip'};

    # Match pfdhcplistener, which always sets src_mac from the L2 frame and drops
    # the packet on an invalid source MAC. Validate unconditionally so a
    # missing/empty src_mac is skipped rather than processed with a bogus MAC
    # (which would emit rogue-DHCP alerts with an empty server MAC).
    unless (pf::util::valid_mac($dhcp->{'src_mac'})) {
        $logger->debug("process_dhcp_event: source MAC '" . $dhcp->{'src_mac'} . "' is invalid, skipping");
        return;
    }

    my $processor = pf::dhcp::processor_v4->new(
        dhcp     => $dhcp,
        src_mac  => $dhcp->{'src_mac'},
        dest_mac => $dhcp->{'dest_mac'},
        src_ip   => $dhcp->{'src_ip'},
        dest_ip  => $dhcp->{'dest_ip'},
        # Collector-forwarded DHCP carries no interface/VLAN context. It is never
        # inline, so interface/interface_ip/interface_vlan (only read in the
        # inline branch and in log/statsd strings) get safe sentinels. net_type
        # is 'internal' (not 'dhcp-listener') so is_prod_interface() is false and
        # DHCP traffic does not trigger per-packet post-registration scans.
        is_inline_vlan => 0,
        interface      => 'dhcp-listener',
        interface_ip   => undef,
        interface_vlan => $pf::config::NO_VLAN,
        net_type       => 'internal',
    );
    $processor->process_packet();

    return $pf::config::TRUE;
}

=head2 copy_directory

Copy a directory on this server

=cut

sub copy_directory : Public {
    my ($class, $source_dir, $dest_dir) = @_;
    foreach my $dir ($source_dir, $dest_dir) {
        die "No directory given\n" unless defined $dir && !ref($dir);
        die "$dir has invalid characters\n" if $dir =~ /(\.\.)/;
        die "$dir is not allowed to be copied\n" unless $dir =~ $ALLOWED_PATHS_TO_BE_EMPTIED;
    }
    return dircopy($source_dir, $dest_dir);
}

sub rest_ping :Public :RestPath(/rest/ping){
    my ($class, $args, $headers) = @_;
    return "pong - ".$args->{message};
}

sub fingerbank_nba_webhook :Public :RestPath(/fingerbank/nba/webhook){
    my ($class, $args, $headers) = @_;
    if($args->{data}->{type} ne "events") {
        die "Unsupported webhook type\n";
    }

    my $mac = pf::util::clean_mac($args->{mac});
    for my $event (@{$args->{data}->{events}}) {
        my $notes = "\nTriggered via Network Anomaly Detection policy '$args->{data}->{policy}'\n";
        pf::security_event::security_event_trigger( { 'mac' => $mac, 'tid' => "fingerbank_".lc($event), 'type' => "internal", "notes" => $notes } );
        pf::security_event::security_event_trigger( { 'mac' => $mac, 'tid' => "fingerbank_".lc($event)."_".$args->{data}->{policy}, 'type' => "internal", "notes" => $notes } );
    }
    return "ok";
}

=head2 radius_rest_authorize

RADIUS authorize method that uses REST

=cut

sub radius_rest_authorize :Public :RestPath(/radius/rest/authorize) {
    my ($class, $radius_request, $headers) = @_;
    my $timer = pf::StatsD::Timer->new();

    my %remapped_radius_request = %{pf::radius::rest::format_request($radius_request)};

    my $return;
    my $calling_station_id;

    if (ref($remapped_radius_request{'Calling-Station-Id'}) eq 'ARRAY') {
        $calling_station_id = @{$remapped_radius_request{'Calling-Station-Id'}}[0];
    } else {
        $calling_station_id = $remapped_radius_request{'Calling-Station-Id'}
    }

    if (pf::util::valid_mac($calling_station_id) || _is_mac_auth_without_calling_station_id(\%remapped_radius_request)) {
        $return = $class->radius_authorize(%remapped_radius_request);
    } else {
        $return = $class->radius_switch_access(%remapped_radius_request);
    }

    # This will die with the proper code if it is a deny
    $return = pf::radius::rest::format_response($return);

    return $return;
}

=head2 _is_mac_auth_without_calling_station_id

Some switches (ex: Avaya ERS NEAP) do MAC authentication without a
Calling-Station-Id, the MAC address is only in the User-Name.
A request without a valid Calling-Station-Id is a MAC authentication if its
User-Name is a MAC address, its NAS-Port-Type is Ethernet or Wireless-802.11,
and it is not a login on the switch itself (Service-Type
NAS-Prompt-User/Administrative-User). Such a request isn't checked against a
password, so anything else (ex: no NAS-Port-Type) stays a switch login.

=cut

sub _is_mac_auth_without_calling_station_id {
    my ($radius_request) = @_;
    my $value = sub {
        my $v = $radius_request->{$_[0]};
        return ref($v) eq 'ARRAY' ? $v->[0] : $v;
    };
    return 0 unless pf::util::valid_mac($value->('User-Name'));
    # FreeRADIUS sends the numeric values (NAS-Port-Type 15 = Ethernet,
    # 19 = Wireless-802.11; Service-Type 6 = Administrative-User, 7 = NAS-Prompt-User)
    my $nas_port_type = $value->('NAS-Port-Type') // '';
    return 0 unless any { $nas_port_type eq $_ } qw(15 19 Ethernet Wireless-802.11);
    my $service_type = $value->('Service-Type') // '';
    return 0 if any { $service_type eq $_ } qw(6 7 Administrative-User NAS-Prompt-User);
    return 1;
}

=head2 radius_rest_filter

RADIUS filter method that uses REST

=cut

sub radius_rest_filter :Public :RestPath(/radius/rest/filter) {
    my ($class, $radius_request, $headers) = @_;
    my $timer = pf::StatsD::Timer->new();

    my %remapped_radius_request = %{pf::radius::rest::format_request($radius_request)};

    my $return;

    $return = $class->radius_filter($headers->{'X-FreeRADIUS-Server'}.".".$headers->{'X-FreeRADIUS-Section'},%remapped_radius_request);

    # This will die with the proper code if it is a deny
    $return = pf::radius::rest::format_response($return);

    return $return;
}

=head2 radius_rest_switch_authorize

RADIUS switch authorize method that uses REST

=cut

sub radius_rest_switch_authorize :Public :RestPath(/radius/rest/switch/authorize) {
    my ($class, $radius_request, $headers) = @_;
    my $timer = pf::StatsD::Timer->new();

    my %remapped_radius_request = %{pf::radius::rest::format_request($radius_request)};

    my $return = $class->radius_switch_access(%remapped_radius_request);

    # This will die with the proper code if it is a deny
    $return = pf::radius::rest::format_response($return);

    return $return;
}

=head2 radius_rest_accounting

RADIUS accounting method that uses REST

=cut

sub radius_rest_accounting :Public :RestPath(/radius/rest/accounting) {
    my ($class, $radius_request, $headers) = @_;
    my $timer = pf::StatsD::Timer->new();

    my $remapped_radius_request = pf::radius::rest::format_request($radius_request);

    my $return = $class->handle_accounting_metadata($remapped_radius_request, $headers);

    my $radius = new pf::radius::custom();
    eval {
        $return = $radius->accounting($remapped_radius_request, $headers);
    };
    if ($@) {
        $logger->error("radius accounting failed with error: $@");
    }

    # This will die with the proper code if it is a deny
    $return = pf::radius::rest::format_response($return);

    return $return;
}

sub handle_accounting_metadata : Public {
    my ($class, $RAD_REQUEST, $headers) = @_;
    $logger->debug("Entering handling of accounting metadata");
    my $client = pf::client::getClient();

    # pfacct advertises the primitives it already executed natively for this
    # packet (X-PacketFence-Handled-Natively); skip them here to avoid
    # duplicate DB writes. Requests from other sources carry no marker and
    # keep the full behavior. The JSON-RPC path carries the headers inside the
    # request (PF_HEADERS), the REST path passes them alongside it.
    $headers //= $RAD_REQUEST->{PF_HEADERS} // {};
    my %handled_natively = map { $_ => 1 }
        split(/,/, $headers->{'X-PacketFence-Handled-Natively'} // '');

    my $return = [ $RADIUS::RLM_MODULE_OK, ('Reply-Message' => "Accounting OK") ];
    my $mac = pf::util::clean_mac($RAD_REQUEST->{'Calling-Station-Id'});
    my $acct_status_type = $RAD_REQUEST->{'Acct-Status-Type'};
    if ($acct_status_type == $ACCOUNTING::START) {
        #
        # Updating location log in on initial ('Start') accounting run.
        #
        $logger->info("Updating locationlog from accounting request");
        $client->notify("radius_update_locationlog", %$RAD_REQUEST);
    }

    if ($acct_status_type != $ACCOUNTING::STOP) {
        my $advanced = $pf::config::Config{advanced};
        # Tracking IP address.
        my $framed_ip = $RAD_REQUEST->{"Framed-IP-Address"};
        if ($framed_ip) {
            if (pf::util::isenabled($advanced->{update_iplog_with_accounting}) && !$handled_natively{ip4log}) {
                $logger->info("Updating iplog from accounting request");
                $client->notify("update_ip4log", mac => $mac, ip => $framed_ip);
            }
            $client->notify('update_switch_role_network', ( mac => $mac, ip => $framed_ip, mask => undef, lease_length => undef) ) unless (pf::util::isdisabled($pf::config::Config{'network'}{'learn_network_cidr_by_role'}));
        }
        else {
            $logger->debug("Not handling iplog update because we're not configured to do so on accounting packets.");
        }

        if ($framed_ip && pf::util::isenabled($advanced->{scan_on_accounting})) {
            my $node = pf::node::node_attributes($mac);
            if($node->{status} eq $pf::constants::node::STATUS_REGISTERED) {
                $logger->debug("Will trigger scan engines for this device based on the data in the accounting packet");
                $client->notify("trigger_scan", mac => $mac, ip => $framed_ip, net_type => "management");
            }
        }
        else {
            $logger->debug("Not handling scan engines because we're not configured to do so on accounting packets or the IP address (Framed-IP-Address) is missing from the packet.");
        }
    }

    if ($acct_status_type == $ACCOUNTING::STOP) {
        my ($profile_name, undef) = pf::Connection::ProfileFactory->get_profile_name($mac);
        my $profile = $pf::config::Profiles_Config{$profile_name};
        if (pf::util::isenabled($profile->{unreg_on_acct_stop}) && pf::util::isenabled($profile->{autoregister})) {
            my $now = time;
            $logger->info("Accounting-Stop received for $mac (User-Name: '" . ($RAD_REQUEST->{'User-Name'} // '')
                . "', Acct-Session-Id: '" . ($RAD_REQUEST->{'Acct-Session-Id'} // '') . "'), queueing deregistration");
            $client->notify("deregister_node_on_acct_stop",
                mac             => $mac,
                stop_time       => POSIX::strftime("%Y-%m-%d %H:%M:%S", localtime($now)),
                stop_threshold  => POSIX::strftime("%Y-%m-%d %H:%M:%S", localtime($now - ACCT_STOP_REG_TOLERANCE)),
                acct_session_id => $RAD_REQUEST->{'Acct-Session-Id'} // '',
            );
        }
    }

    $client->notify("firewallsso_accounting", %$RAD_REQUEST) if (scalar keys %pf::config::ConfigFirewallSSO != 0);
    return $return;
}

=head2 firewallsso_accounting

Update the firewall sso based on radius accounting

=cut

sub firewallsso_accounting : Public :Queue {
    my ($class, %RAD_REQUEST) = @_;
    if ($RAD_REQUEST{'Calling-Station-Id'} && $RAD_REQUEST{'Framed-IP-Address'} && (any { pf::util::isenabled($_->{'sso_on_accounting'}) } values %pf::config::ConfigFirewallSSO) ) {
        my $mac = pf::util::clean_mac($RAD_REQUEST{'Calling-Station-Id'});
        my $node = pf::node::node_attributes($mac);
        my $ip = $RAD_REQUEST{'Framed-IP-Address'};
        my $firewallsso_method = "Stop";
        my $timeout = '3600'; #Default to 1 hour
        my $client = pf::client::getClient();
        my $username = $RAD_REQUEST{'User-Name'} // undef;
        my $session_id = $RAD_REQUEST{'Acct-Session-Id'};
        my $cache = pf::CHI->new(namespace => 'accounting');
        my $is_stop = ($RAD_REQUEST{'Acct-Status-Type'} == $ACCOUNTING::STOP);

        if ($node->{status} eq $pf::node::STATUS_REGISTERED) {
            $firewallsso_method = "Update";
            if ($node->{unregdate} ne '0000-00-00 00:00:00') {
                my $time = DateTime::Format::MySQL->parse_datetime($node->{unregdate});
                $time->set_time_zone("local");
                my $now = DateTime->now(time_zone => "local");
                $timeout = $time->epoch - $now->epoch;
            }
            my $oldip  = pf::ip4log::mac2ip($mac);
            if ( $oldip && $oldip ne $ip ) {
                $client->notify( 'firewallsso', (method => 'Stop', mac => $mac, ip => $oldip, timeout => undef, source => $ACCOUNTING) );
            }
        }

        $firewallsso_method = $is_stop ? "Stop" : "Update";

        # Cache the node role at session start so that accounting Stop sends the correct role
        # even if the node has re-authenticated with a different role in the meantime.
        my $role = $node->{category};
        if ($session_id) {
            my $cache_key = "sso_role:$mac:$session_id";
            if ($is_stop) {
                my $cached_role = $cache->get($cache_key);
                if ($cached_role) {
                    $logger->info("Using cached role '$cached_role' for SSO Stop (session $session_id)");
                    $role = $cached_role;
                } else {
                    $logger->info("No cached role for SSO Stop (session $session_id), using current role '$role'");
                }
                $cache->remove($cache_key);
            } else {
                # Only cache on first event (Start) so re-auth during the session doesn't overwrite it
                if (!$cache->get($cache_key)) {
                    $cache->set($cache_key, $role, "24 hours");
                    $logger->debug("Cached role '$role' for session $session_id");
                }
            }
        }

        $logger->warn("Firewall SSO Notify");
        $client->notify( 'firewallsso', (method => $firewallsso_method, mac => $mac, ip => $ip, timeout => $timeout, username => $username, role => $role, source => $ACCOUNTING) );
    }
}

=head2 vpn_accounting

The accounting of a VPN session, which has no MAC address (FortiGate SSL-VPN for
instance): pfacct sends it here instead of radius_accounting. It sends the
firewall SSO of the user with the address of its tunnel (Framed-IP-Address) and
the role it was given when it was authorized. The Stop of a session sends the
role the session started with (by Acct-Session-Id).

=cut

sub vpn_accounting : Public {
    my ($class, $RAD_REQUEST) = @_;
    my $logger = pf::log::get_logger();
    return if !(any { pf::util::isenabled($_->{'sso_on_accounting'}) } values %pf::config::ConfigFirewallSSO);

    my $username = $RAD_REQUEST->{'User-Name'};
    my $ip = $RAD_REQUEST->{'Framed-IP-Address'};
    if (!$username || !$ip) {
        $logger->debug("VPN accounting without user name or Framed-IP-Address, no firewall SSO");
        return;
    }

    my $is_stop = ($RAD_REQUEST->{'Acct-Status-Type'} == $ACCOUNTING::STOP);
    my $role = pf::firewallsso::vpn_role($RAD_REQUEST->{'NAS-IP-Address'}, $username);

    # As for the MAC sessions (firewallsso_accounting): the role at the start of the
    # session is kept for its Stop, so a re-authorization with another role during
    # the session doesn't make the Stop remove the wrong role
    my $session_id = $RAD_REQUEST->{'Acct-Session-Id'};
    if ($session_id) {
        my $cache = pf::CHI->new(namespace => 'accounting');
        my $cache_key = "sso_vpn_role:" . ($RAD_REQUEST->{'NAS-IP-Address'} // '') . ":" . lc($username) . ":$session_id";
        if ($is_stop) {
            my $cached_role = $cache->get($cache_key);
            $role = $cached_role if $cached_role;
            $cache->remove($cache_key);
        } elsif ($role && !$cache->get($cache_key)) {
            $cache->set($cache_key, $role, "24 hours");
        }
    }

    if (!$role) {
        $logger->info("No role known for VPN user '$username' (NAS $RAD_REQUEST->{'NAS-IP-Address'}), no firewall SSO: the VPN must authorize its users through PacketFence");
        return;
    }

    my $client = pf::client::getClient();
    $client->notify( 'firewallsso', (
        method   => $is_stop ? "Stop" : "Update",
        mac      => '',
        endpoint => $username,
        ip       => $ip,
        timeout  => '3600',
        username => $username,
        role     => $role,
        status   => $pf::node::STATUS_REGISTERED,
        source   => $ACCOUNTING,
    ) );
}

=head2 firewall_sso_call

Trigger a firewall SSO

=cut

sub firewall_sso_call : Public :AllowedAsAction(mac, $mac, ip, $ip, timeout, $timeout) {
    my ($class, %postdata )  = @_;
    my @require = qw(mac ip);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    my $timeout = $postdata{'timeout'} || '3600';
    my $node = pf::node::node_view($postdata{'mac'});
    my $client = pf::client::getClient();
    $client->notify( 'firewallsso', (method => "Update", mac => $postdata{'mac'}, ip => $postdata{'ip'}, timeout => $timeout, username => $node->{'pid'}, source => $API) );
}

=head2 services_status

Returns a hash of the managed services along with their status (0 means dead, otherwise it is the PID of the process)

=cut

sub services_status : Public {
    my ($class, $services) = @_;
    my @managers = pf::services::getManagers($services);

    my $statuses = {};
    foreach my $manager (@managers){
        if($manager->isManaged) {
            $statuses->{$manager->name} = $manager->status(1);
        }
    }
    return $statuses;
}

=head2 get_config_version

Get the configuration version

=cut

sub get_config_version :Public {
    my ($class) = @_;
    return { version => pf::config::cluster::get_config_version() };
}

=head2 set_config_version

Set the configuration version

=cut

sub set_config_version :Public {
    my ($class, %postdata) = @_;
    my @require = qw(version);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,\@found);

    return pf::config::cluster::set_config_version($postdata{version});
}

=head2 sync_config_as_master

Sync the configuration to the cluster members using this server as the master

=cut

sub sync_config_as_master :Public {
    my ($class) = @_;
    pf::cluster::sync_config_as_master();
}

=head2 chi_cache_clear

Clear a namespace in the CHI cache

=cut

sub chi_cache_clear : Public {
    my ($class, $namespace) = @_;
    my $cache = pf::CHI->new( namespace => $namespace );
    return $cache->clear();
}

=head2 clear_portal_session

Remove the captive portal sessions of devices (one or more MAC addresses) from the cache of this server (see pf::node::node_clear_portal_session)

=cut

sub clear_portal_session : Public {
    my ($class, @macs) = @_;
    pf::node::node_remove_portal_session($_) for @macs;
    return;
}

=head2 enableMABFloatingInQueue

Call enableMABFloating in the local queue

=cut

sub enableMABFloatingInQueue : Public {
    my ( $class, %postdata ) = @_;

    my $client = pf::api::queue->new(queue => 'general');
    $client->notify( 'enableMABFloating', %postdata );
}

=head2 disableMABConfigInQueue

Call disableMABFloating in the local queue

=cut

sub disableMABFloatingInQueue : Public {
    my ( $class, %postdata ) = @_;

    my $client = pf::api::queue->new(queue => 'general');
    $client->notify( 'disableMABFloating', %postdata );
}

=head2 enableMABFloating

Enable the MAB floating device mode on a switch port

=cut

sub enableMABFloating : Public :Queue {
    my ( $class, %postdata ) = @_;

    my $switch = pf::SwitchFactory->instantiate( $postdata{'switch'} );
    unless ($switch) {
        $logger->error("switch $postdata{'switch'} not found for enableMABFloating");
        return;
    }
    $switch->enableMABFloatingDevice($postdata{ifIndex});
}

=head2 disableMABFloating

Disable the MAB floating device mode on a switch port

=cut

sub disableMABFloating : Public :Queue {
    my ( $class, %postdata ) = @_;

    my $switch = pf::SwitchFactory->instantiate( $postdata{'switch'} );
    unless ($switch) {
        $logger->error("switch $postdata{'switch'} not found for disableMABFloating");
        return;
    }
    $switch->disableMABFloatingDevice($postdata{ifIndex});
}

=head2 queue_job

Submit a job to the queue

=cut

sub queue_job : Public {
    my ($class, $queue, $job_name, @args) = @_;
    my $client = pf::api::queue->new(queue => $queue);
    $client->notify($job_name, @args );
}

=head2 cache_user_ntlm

Called in order to populate the NTLM authentication cache with a single user

=cut

sub cache_user_ntlm : Queue {
    my ($class, $domain, $username) = @_;

    my ($result, $msg) = pf::domain::ntlm_cache::cache_user($domain, $username);
    $logger->error("Couldn't cache user: '$msg'") unless($result);

    return $result;
}

=head2 queue_stats

queue_stats

=cut

sub queue_stats : Public {
    my ($class) = @_;
    return pf::pfqueue::stats->new->stats_data;
}

=head2 update_role_configuration

Update the parameters of a role

=cut

sub update_role_configuration : Public :AllowedAsAction(role, $role) {
    my ($class, %postdata )  = @_;
    my @require = qw(role);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    my $role = delete $postdata{'role'};

    if(!$role) {
        pf::log::get_logger->error("Undefined role for update_role_configuration. Skipping reconfiguration.");
        return $pf::config::FALSE;
    }

    my $hash_ref = {};
    $hash_ref = \%postdata;

    my $role_cs = pf::ConfigStore::Roles->new;
    $role_cs->update_or_create($role, $hash_ref);

    $role_cs->commit();
    return $pf::config::TRUE;
}


=head2 role_detail

return the detail of a role

=cut

sub role_detail : Public :AllowedAsAction(role, $role) {
    my ($class, %postdata )  = @_;
    my @require = qw(role);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);


    my $role_cs = pf::ConfigStore::Roles->new;
    return $role_cs->read($postdata{'role'});
}

=head2

return the list of the roles

=cut

sub roles_list : Public {
    my ($class, %postdata )  = @_;

    my $role_cs = pf::ConfigStore::Roles->new;
    my $roles = $role_cs->readAll("name");
    my @role_list;
    foreach my $role (@{$roles}) {
        push @role_list, {'name' => $role->{'name'}};
    }
    return @role_list;
}

=head2 queue_submit

queue_submit

=cut

sub queue_submit :Public {
    my ($class, $queue, $task, $data, $expire_in) = @_;
    my $producer = pf::pfqueue::producer::redis->new;
    my $id = $producer->submit($queue, $task, $data, $expire_in);
    return $id;
}

=head2 queue_submit_delayed

queue_submit_delayed

=cut

sub queue_submit_delayed :Public {
    my ($class, $queue, $task_type, $delay, $task_data, $expire_in) = @_;
    my $producer = pf::pfqueue::producer::redis->new;
    my $id = $producer->submit_delayed($queue, $queue, $task_type, $delay, $task_data, $expire_in);
    return $id;
}

=head2 insert_user_in_redis_cache

insert_user_in_redis_cache

=cut

sub insert_user_in_redis_cache :Public :Queue {
    my ($class ,$domain, $user, $nthash) = @_;

    my $logger = pf::log::get_logger();
    my $config = $pf::config::ConfigDomain{$domain};

    my $expire = (pf::cluster::isSlaveMode()) ? 86400 : $config->{ntlm_cache_expiry};
    # pf::Redis has a cache for the connection
    my $redis = pf::Redis->new(server => "$NTLM_REDIS_CACHE_HOST:$NTLM_REDIS_CACHE_PORT", reconnect => 5);

    my $key = "NTHASH:$domain:$user";
    $logger->info("Inserting '$key' => '$nthash'");
    $redis->set($key, $nthash, 'EX', $expire);
}

=head2 update_user_in_redis_cache

Update a user/NT hash combination inside redis for a given domain

=cut

sub update_user_in_redis_cache : Queue {
    my ($class, $domain, $username) = @_;
    my $logger = pf::log::get_logger();
    my $config = $pf::config::ConfigDomain{$domain};

    my $expire = (pf::cluster::isSlaveMode()) ? 86400 : $config->{ntlm_cache_expiry};
    # pf::Redis has a cache for the connection
    my $redis = pf::Redis->new(server => "$NTLM_REDIS_CACHE_HOST:$NTLM_REDIS_CACHE_PORT", reconnect => 5);


    my $key = "NTHASH:$domain:$username";
    my $nthash = $redis->get($key);
    if (defined($nthash)) {
        $redis->set($key, $nthash, 'EX', $expire);
        $logger->info("Updating '$key' => '$nthash'");
    }
}

=head2 bandwidth_trigger

bandwidth_trigger

=cut

sub bandwidth_trigger :Public {
    my ($class, $args) = @_;
    pf::bandwidth_accounting::trigger_bandwidth();
    return $pf::config::TRUE;
}

=head2 pfmailer

pfmailer

=cut

sub pfmailer : Queue {
    my ($class, %data) = @_;
    return pf::config::util::pfmailer_now(%data);
}

sub send_email : Queue {
    my ($class, $template, $email, $subject, $data, $tmpoptions) = @_;
    return pf::config::util::send_email_now($template, $email, $subject, $data, $tmpoptions);
}

sub send_mime_lite : Queue {
    my ($class, $mime, @args) = @_;
    return pf::config::util::send_mime_lite($mime, @args);
}

=head2 push_acls

Contact the Semaphore api to launch the upload of the acls on the equipment.

=cut

sub push_acls : Public :Queue {
    my ($class, %postdata) = @_;
    my @require = qw(switch_id);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,\@found);

    my $push_acls = pf::acls_push->new();
    $push_acls->push_acls( $postdata{'switch_id'} );

    return $pf::config::TRUE;
}

=head2 generate_ansible_configuration_all_switches

Generate Ansible configuration for all switches as a background job.
This is called after role configuration changes to avoid blocking the API.

=cut

sub generate_ansible_configuration_all_switches : Public : Fork :Queue {
    my ($class, %postdata) = @_;

    $logger->info("Starting Ansible configuration generation for all switches");

    tie my %SwitchConfig, 'pfconfig::cached_hash', "config::Switch($pf::config::cluster::host_id)";

    foreach my $switch_id (keys(%SwitchConfig)) {
        next if ($switch_id =~ /^group / or $switch_id =~ /.*\/.*/ or $switch_id =~ /.*\:.*/ or $switch_id eq 'default' or $switch_id eq '100.64.0.1' or $switch_id eq '127.0.0.1');

        my $switch = pf::SwitchFactory->instantiate($switch_id);
        next unless $switch;

        $logger->debug("Generating Ansible configuration for switch $switch_id");
        $switch->generateAnsibleConfiguration();

        # Throttle Ansible job creation: when many switches are processed in rapid
        # succession, Ansible Semaphore can hit its rate/concurrency limits and
        # start rejecting requests (e.g. HTTP 429 / "too many concurrent jobs").
        # Sleeping one second between switches keeps job submissions under that
        # limit and avoids those intermittent errors.
        sleep(1);
    }

    $logger->info("Completed Ansible configuration generation for all switches");
    return $pf::config::TRUE;
}

=head2 update_switch_role_network

Update switch role network based on provided IP addresses and MAC addresses

=cut

sub update_switch_role_network : Public :AllowedAsAction(mac, $mac, ip, $ip) {
    my ($class, %postdata) = @_;
    my @require = qw(mac ip);
    my @found = grep {exists $postdata{$_}} @require;
    return unless pf::util::validate_argv(\@require,  \@found);

    $postdata{"mask"} = $postdata{"mask"} // undef;
    $postdata{"lease_length"} = $postdata{"lease_length"} // undef;

    my $cidr_role = pf::cidr_role->new();

    $cidr_role->update(%postdata);
}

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
