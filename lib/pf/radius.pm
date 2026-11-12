package pf::radius;

=head1 NAME

pf::radius - Module that deals with everything RADIUS related

=head1 SYNOPSIS

The pf::radius module contains the functions necessary for answering RADIUS queries.
RADIUS is the network access component known as AAA used in 802.1x, MAC authentication, etc.
This module acts as a proxy between our FreeRADIUS perl module's SOAP requests
(packetfence.pm) and PacketFence core modules.

All the behavior contained here can be overridden in lib/pf/radius/custom.pm.

=cut

use strict;
use warnings;

use pf::log;
use Readonly;

use pf::authentication;
use pf::Connection;
use pf::constants;
use pf::constants::trigger qw($TRIGGER_TYPE_ACCOUNTING);
use pf::constants::role qw($VOICE_ROLE);
use pf::constants::realm;
use pf::constants::domain qw($NTLM_REDIS_CACHE_HOST $NTLM_REDIS_CACHE_PORT);
use pf::error qw(is_error);
use pf::config qw(
    $ROLE_API_LEVEL
    $WIRELESS
    $VOIP
    $NO_VOIP
    %Config
    %ConfigDomain
    $ACCOUNTING_POLICY_TIME
    $ACCOUNTING_POLICY_BANDWIDTH
    $WIRED
    $WIRED_MAC_AUTH
    $WIRED_802_1X
    %ConfigFloatingDevices
    %ConfigRealm
    @ConfigOrderedRealm
    $WIRELESS_MAC_AUTH
    $WIRELESS_802_1X
    $VIRTUAL_VPN
    $WEBAUTH_WIRED
    $WEBAUTH_WIRELESS
);
use pf::client;
use pf::locationlog;
use pf::node;
use pf::Switch;
use pf::SwitchFactory;
use pf::util;
use pf::config::util;
use pf::security_event;
use pf::role::custom $ROLE_API_LEVEL;
use pf::floatingdevice::custom;
# constants used by this module are provided by
use pf::radius::constants;
use List::Util qw(first);
use pf::util::statsd qw(called);
use pf::StatsD::Timer;
use pf::accounting;
use pf::cluster;
use pf::api::queue;
use pf::access_filter::radius;
use pf::registration;
use pf::access_filter::switch;
use pf::firewallsso();
use pf::role::pool;
use pf::dal;
use pf::security_event;
use pf::constants::security_event qw($LOST_OR_STOLEN);
use pf::Redis;
use pf::constants::eap_type qw($EAP_TLS $MS_EAP_AUTHENTICATION $EAP_PSK);
use pf::person;
use pf::factory::mfa;
use MIME::Base64;

our $VERSION = 1.03;

=head1 SUBROUTINES

=over

=cut

=item * new - get a new instance of the pf::radius object

=cut

sub new {
    my $logger = get_logger();
    $logger->debug("instantiating new pf::radius object");
    my ( $class, %argv ) = @_;
    my $self = bless { }, $class;
    return $self;
}

=item * _unregister_on_unmatch

When the role is recomputed for an autoregistered 802.1X node and no rule
matched, pf::role::getNodeInfoForAutoReg leaves the node unregistered. If the
connection profile unsets the role on unmatch ("Dot1x unset on unmatch"), keep
it unregistered instead of registering it without a role, so it gets the
registration role. A role computed anyway (ex: applied by a provisioner) keeps
the node registered with it.

=cut

sub _unregister_on_unmatch {
    my ($self, $args, $node_defaults) = @_;
    return $FALSE unless ($node_defaults->{'status'} // '') eq 'unreg';
    return $FALSE unless ($node_defaults->{'category'} // '') eq '';
    my $profile = $args->{'profile'};
    return $FALSE unless $profile && isenabled($profile->dot1xUnsetOnUnmatch);
    $self->logger->info("No rule matched for $args->{'mac'} and the connection profile " . $profile->getName . " unsets the role on unmatch, the node stays unregistered");
    return $TRUE;
}

=item * _keep_unregistered

Leave the node unregistered, as pf::node::node_deregister does: no
autoregistration and no registration dates kept from a previous registration

=cut

sub _keep_unregistered {
    my ($node_obj) = @_;
    $node_obj->{status} = "unreg";
    $node_obj->{autoreg} = "no";
    $node_obj->{regdate} = $ZERO_DATE;
    $node_obj->{unregdate} = $ZERO_DATE;
}

=item * _teap_identity

On the outer request of an EAP-TEAP authentication the User-Name is the outer
(usually anonymous) identity. Use the inner TEAP user identity, or the machine
identity for a machine-only authentication, as the username so the role,
the owner and the authentication sources are computed for it.

Returns ($user_name, $stripped_user_name, $realm), unchanged when there is no
TEAP identity.

=cut

sub _teap_identity {
    my ($user_name, $stripped_user_name, $realm, $teap_username, $teap_machinename) = @_;
    my $identity = (defined $teap_username && $teap_username ne '') ? $teap_username : $teap_machinename;
    return ($user_name, $stripped_user_name, $realm) unless defined $identity && $identity ne '';
    get_logger()->info("EAP-TEAP: using the inner identity '$identity' instead of the outer identity '" . ($user_name // '') . "'");
    my ($stripped, $teap_realm) = strip_username($identity);
    return ($identity, $stripped, $teap_realm // $realm);
}

=item * authorize - handling the RADIUS authorize call

Returns an arrayref (tuple) with element 0 being a response code for Radius and second element an hash meant
to fill the Radius reply (RAD_REPLY). The arrayref is to workaround a quirk in SOAP::Lite and have everything in result()

See http://search.cpan.org/~byrne/SOAP-Lite/lib/SOAP/Lite.pm#IN/OUT,_OUT_PARAMETERS_AND_AUTOBINDING

=cut

# WARNING: You cannot change the return structure of this sub unless you also update its clients (like the SOAP 802.1x
# module). This is because of the way perl mangles a returned hash as a list. Clients would get confused if you add a
# scalar return without updating the clients.
sub authorize {
    my $timer = pf::StatsD::Timer->new();
    my ($self, $radius_request) = @_;
    local $pf::dal::node::TRIGGER_NODE_DISCOVERED = 1;
    my $logger = $self->logger;
    my ($do_auto_reg, %autoreg_node_defaults, $action);

    my($switch_mac, $switch_ip,$source_ip,$stripped_user_name,$realm) = $self->_parseRequest($radius_request);

    # The TEAP identities are only known on the outer request, the outer post-auth
    # copies them from session-state. An inner TEAP round (the inner tunnel tags
    # it with PacketFence-TEAP-Identity-Type) passes undef so the locationlog
    # neither compares nor clears them; an outer request without them passes ''
    # so a non-TEAP authentication clears the previous ones.
    my ($teap_username, $teap_machinename);
    unless (defined $radius_request->{'PacketFence-TEAP-Identity-Type'}) {
        $teap_username    = listify($radius_request->{'PacketFence-TEAP-User-Name'})->[0] // '';
        $teap_machinename = listify($radius_request->{'PacketFence-TEAP-Machine-Name'})->[0] // '';
    }

    my $RAD_REPLY_REF;

    $self->handleNtlmCaching($radius_request);

    $logger->debug("instantiating switch");
    my $switch = pf::SwitchFactory->instantiate({ switch_mac => $switch_mac, switch_ip => $switch_ip, controllerIp => $switch_ip}, {radius_request => $radius_request});

    # is switch object correct?
    if (!$switch) {
        $logger->warn(
            "Can't instantiate switch ($switch_ip). This request will be failed. "
            ."Are you sure your switches.conf is correct?"
        );
        $RAD_REPLY_REF = [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Switch is not managed by PacketFence") ];
        goto AUDIT;
    }

    my ($nas_port_type, $eap_type, $mac, $port, $user_name, $nas_port_id, $session_id, $ifDesc) = $switch->parseRequest($radius_request);

    if (!$mac) {
        $RAD_REPLY_REF = [$RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Mac is empty")];
        goto AUDIT;
    }

    Log::Log4perl::MDC->put( 'mac', $mac );

    ($user_name, $stripped_user_name, $realm) = _teap_identity($user_name, $stripped_user_name, $realm, $teap_username, $teap_machinename);

    if (exists $radius_request->{"Framed-IP-Address"} && valid_ip($radius_request->{"Framed-IP-Address"})) {
        if (isenabled($Config{advanced}{update_iplog_with_authentication})) {
            my $client = pf::client::getClient();
            $logger->debug("Updating iplog from authentication request");
            $client->notify("update_ip4log", mac => $mac, ip => $radius_request->{"Framed-IP-Address"});
        }
    }

    my $connection = pf::Connection->new;
    $connection->identifyType($nas_port_type, $eap_type, $mac, $user_name, $switch, $radius_request);
    my $connection_type = $connection->attributesToBackwardCompatible;
    my $connection_sub_type = $connection->subType;
    # switch-specific information retrieval
    my $ssid;
    if (($connection_type & $WIRELESS) == $WIRELESS) {
        $ssid = $switch->extractSsid($radius_request);
        $logger->debug("SSID resolved to: $ssid") if (defined($ssid));
    }

    $self->handleConnectionTypeChange($mac, $connection);

    {
        my $timer = pf::StatsD::Timer->new({ 'stat' => called() . ".getIfIndex", level => 7});
        $port = $switch->getIfIndexByNasPortId($nas_port_id) || $self->_translateNasPortToIfIndex($connection_type, $switch, $port);
    }

    my $args = {
        switch => $switch,
        switch_mac => $switch_mac,
        switch_ip => $switch_ip,
        source_ip => $source_ip,
        stripped_user_name => $stripped_user_name,
        realm => $realm,
        nas_port_type => $nas_port_type,
        eap_type => $eap_type // '',
        mac => $mac,
        ifIndex => $port,
        ifDesc => $ifDesc,
        user_name => $user_name,
        username => $user_name,
        nas_port_id => $nas_port_type // '',
        session_id => $session_id,
        connection_type => $connection_type,
        connection_sub_type => $connection_sub_type,
        radius_request => $radius_request,
        scope => "packetfence.post-auth",
        connection => $connection,
    };

    $logger->trace( sub { "received a radius authorization request with parameters: ".
        "nas port type => $args->{nas_port_type}, switch_ip => ($switch_ip), EAP-Type => $args->{eap_type}, ".
        "mac => [$mac], port => $port, username => \"$user_name\"" });

    # let's check if an old port sec entry needs to be removed in another switch
    $self->_handleStaticPortSecurityMovement($args);

    $logger->info("handling radius autz request: from switch_ip => ($switch_ip), "
        . "connection_type => " . connection_type_to_str($connection_type) . ","
        . " switch_mac => ".( defined($switch_mac) ? "($switch_mac)" : "(Unknown)" ).", mac => [$mac], port => $port, username => \"$user_name\""
        . ( defined $ssid ? ", ssid => $ssid" : '' ) );

    my ($status_code, $node_obj) = pf::dal::node->find_or_create({"mac" => $mac});
    if (is_error($status_code)) {
        # The node could not be read (e.g. the DB is down). Answering with a
        # fabricated default node would move a registered device to the
        # registration VLAN and saving it at CLEANUP would clobber the real
        # row once the DB comes back; fail the request so the NAS retries.
        $logger->error("Unable to read node $mac from the database ($status_code). This request will be failed to avoid altering the access of the device.");
        $RAD_REPLY_REF = [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Database is unavailable", RADIUS_FAILURE => 'database') ];
        goto AUDIT;
    }
    $node_obj->_load_locationlog;
    if ($status_code != $STATUS::CREATED) {
        # update last_seen of MAC address as some activity from it has been seen
        $node_obj->update_last_seen();
    }

    #define the current connection value to instantiate the correct portal
    my $options = {};

    # Handling machine auth detection
    $self->_machine_auth_detection($user_name,\$node_obj,\$options);

    if (defined($session_id)) {
        $node_obj->sessionid($session_id);
    }

    my $switch_id =  $switch->{_id};

    # verify if switch supports this connection type
    if (!$self->_isSwitchSupported($args)) {
        # if not supported, return
        $RAD_REPLY_REF = $self->_switchUnsupportedReply($args);
        goto CLEANUP;
    }
    my %info;


    my $role_obj = new pf::role::custom();

    $args->{'ssid'} = $ssid;
    $args->{'node_info'} = $node_obj;
    $args->{'fingerbank_info'} = pf::node::fingerbank_info($mac, $node_obj);
    $args->{'owner'} = person_view_simple($node_obj->{'pid'});
    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test('preProcess', $args);
    if ($rule) {
        my ($reply, $status) = $filter->handleAnswerInRule({%$rule, merge_answer => 'enabled' }, $args, $radius_request);
        %$radius_request = %$reply;
        $args->{'user_name'} = $switch->parseRequestUsername($radius_request);
        if ($user_name ne $args->{'user_name'}) {
            $logger->info("Username has been changed from '$user_name' to ".$args->{'user_name'});
    }
        $args->{'username'} = $args->{'user_name'};
        $self->_machine_auth_detection($args->{'user_name'},\$node_obj,\$options);
    }
    my $result = $role_obj->filterVlan('IsPhone',$args);
    # determine if we need to perform automatic registration
    # either the switch detects that this is a phone or we take the result from the vlan filters
    if (defined($result)) {
        $args->{'isPhone'} = $result;
    } elsif ($port) {
        $args->{'isPhone'} =$switch->isPhoneAtIfIndex($mac, $port);
    } else {
        $args->{'isPhone'} = $FALSE;
    }

    $options->{'last_connection_sub_type'} = $args->{'connection_sub_type'};
    $options->{'last_connection_type'}     = connection_type_to_str($args->{'connection_type'});
    $options->{'last_switch'}              = $switch_id;
    $options->{'last_port'}                = $port if defined $port && length($port);
    $options->{'last_vlan'}                = $args->{'vlan'} if (defined($args->{'vlan'}));
    $options->{'last_ssid'}                = $args->{'ssid'} if (defined($args->{'ssid'}));
    $options->{'last_dot1x_username'}      = $args->{'user_name'} if (defined($args->{'user_name'}));
    $options->{'realm'}               = $args->{'realm'} if (defined($args->{'realm'}));
    $options->{'radius_request'}      = $args->{'radius_request'};
    $options->{'fingerbank_info'}     = $args->{'fingerbank_info'};

    my $profile = pf::Connection::ProfileFactory->instantiate($args->{'mac'},$options);
    $args->{'profile'} = $profile;
    $args->{'portal'} = $profile->getName;

    (my $dpsk_accept, $connection, $connection_type, $connection_sub_type, $args) = $self->handleUnboundDPSK($radius_request, $switch, $profile, $connection, $args);
    if(!$dpsk_accept) {
        $logger->error("Unable to find a valid PSK for this request. Rejecting user.");
        $RAD_REPLY_REF = [ $RADIUS::RLM_MODULE_USERLOCK, ('Reply-Message' => "Invalid PSK") ];
        goto CLEANUP;
    }

    $args->{'autoreg'} = 0;
    # should we auto-register? let's ask the VLAN object
    my ( $status, $status_msg );
    $do_auto_reg = $role_obj->shouldAutoRegister($args);
    if ($do_auto_reg) {
        $args->{'autoreg'} = 1;
        (my $attributes, $action , %autoreg_node_defaults) = $role_obj->getNodeInfoForAutoReg($args);
        $args->{'action'} = $action;
        $args = { %$args, %$attributes } if (ref($attributes) eq 'HASH');
        $node_obj->merge(\%autoreg_node_defaults);
        if ($self->_unregister_on_unmatch($args, \%autoreg_node_defaults)) {
            $do_auto_reg = 0;
            $args->{'autoreg'} = 0;
            _keep_unregistered($node_obj);
        } else {
            $logger->debug("[$mac] auto-registering node");
            # automatic registration
            $info{autoreg} = 1;
            ($status, $status_msg) = pf::registration::setup_node_for_registration($node_obj, \%info, $action);
            if (is_error($status)) {
                $logger->error("auto-registration of node failed $status_msg");
                $do_auto_reg = 0;
                $node_obj->{status} = "unreg";
                $RAD_REPLY_REF = [ $RADIUS::RLM_MODULE_USERLOCK, ('Reply-Message' => $status_msg) ];
                goto CLEANUP;
            }
        }
    }

    # if it's an IP Phone, let _authorizeVoip decide (extension point)
    if ($args->{'isPhone'} && isenabled($switch->{_VoIPEnabled})) {
        my $voip_reply_ref = $self->_authorizeVoip($args);

        if (!isenabled($switch->{_VoIPFullAuthorization})) {
            $RAD_REPLY_REF = $voip_reply_ref;
            $args->{'user_role'} = $VOICE_ROLE;
            goto CLEANUP;
        }

        # VoIPFullAuthorization is enabled: keep the Voice VSA but continue through the regular
        # authorize flow so the FULL Access-Accept (VLAN tunnel attributes, role
        # attributes, push/downloadable ACLs, access-filter rules) is computed as
        # if this were a regular endpoint. The Voice VSA is merged on top after
        # returnRadiusAccessAccept(). Note: the data VLAN attributes returned
        # alongside the Voice VSA may conflict with the voice VLAN unless the
        # switch is configured to accept both (e.g. Cisco device-traffic-class=voice
        # with a separate access VLAN).
        if (ref($voip_reply_ref) eq 'ARRAY' && @$voip_reply_ref >= 1
            && $voip_reply_ref->[0] == $RADIUS::RLM_MODULE_OK) {
            my @voip_pairs = @$voip_reply_ref;
            shift @voip_pairs;
            $args->{'_voip_vsa'} = { @voip_pairs };
            $logger->info("VoIPFullAuthorization enabled on switch ($switch_id): captured Voice VSA, "
                . "continuing through regular flow to compute full Access-Accept for phone $mac");
        } else {
            # _authorizeVoip refused (e.g. switch does not support VoIP via RADIUS);
            # fall back to the original behavior so the failure is returned.
            $RAD_REPLY_REF = $voip_reply_ref;
            $args->{'user_role'} = $VOICE_ROLE;
            goto CLEANUP;
        }
    }

    # if switch is not in production, we don't interfere with it: we log and we return OK
    if (!$switch->isProductionMode()) {
        $logger->warn("Should perform access control on switch ($switch_id) but the switch "
            ."is not in production -> Returning ACCEPT");
        $RAD_REPLY_REF = [ $RADIUS::RLM_MODULE_OK, ('Reply-Message' => "Switch is not in production, so we allow this request") ];
        goto CLEANUP;
    }

    # Check if a floating just plugged in
    $self->_handleAccessFloatingDevices($args);

    # Fetch VLAN depending on node status
    my $role = $role_obj->fetchRoleForNode($args);

    if (defined($role->{attributes}) && exists($role->{attributes})) {
        $args = { %$args, %{$role->{'attributes'}} };
    }

    if (!exists($args->{'action'})) {
        $args->{'action'} = $role->{action};
    }
    my $vlan;
    if (defined($role->{'source'}) && $role->{'source'} ne '') {
        # Persisted on the node; pf::dal::node derives source_type and
        # source_base_type from it when it changes.
        $args->{'node_info'}{'source'} = $role->{'source'};
        # node_info also carries the source persisted by an earlier login, so the
        # audit log takes the source matched by this request from here instead.
        $args->{'matched_source'} = $role->{'source'};
    }
    $args->{'node_info'}{'portal'} = $role->{'portal'} if (defined($role->{'portal'}) && $role->{'portal'} ne '');
    $info{source} = $args->{node_info}{source};
    $info{portal} = $args->{node_info}{portal};
    $args->{'wasInline'} = $role->{wasInline};
    $args->{'user_role'} = $role->{role};

    my $switch_filter = pf::access_filter::switch->new;
    $switch_filter->filterSwitch('radius_authorize',\$switch, $args);

    if (isenabled($switch->{_VlanMap})) {
        $vlan = $switch->getVlanByName($role->{role}) if (isenabled($switch->{_VlanMap}));
        $args->{'vlan'} = $vlan;
        my $vlanpool = new pf::role::pool;
        $vlan = $vlanpool->getVlanFromPool($args);
    }
    $vlan = $role->{vlan} || $vlan || 0;
    $args->{'vlan'} = $vlan;

    #closes old locationlog entries and create a new one if required
    #TODO: Better deal with INLINE RADIUS
    $switch->synchronize_locationlog($port, $vlan, $mac,
        $args->{'isPhone'} ? $VOIP : $NO_VOIP, $connection_type, $connection_sub_type, $user_name, $ssid, $stripped_user_name, $realm, $args->{'user_role'}, $ifDesc, $teap_username, $teap_machinename
    ) if ( (!$role->{wasInline}) && ($vlan ne "-1") );

    # does the switch support Dynamic VLAN Assignment, bypass if using Inline
    if (!$switch->supportsRadiusDynamicVlanAssignment() && !$role->{wasInline}) {
        $logger->info(
            "Switch doesn't support Dynamic VLAN assignment. " .
            "Setting VLAN with SNMP on ($switch_id) ifIndex $port to $vlan"
        );
        # WARNING: passing empty switch-lock for now
        # When the _setVlan of a switch who can't do RADIUS VLAN assignment uses the lock we will need to re-evaluate
        $switch->_setVlan( $port, $vlan, undef, {} );
    }

    $RAD_REPLY_REF = $switch->returnRadiusAccessAccept($args);

    # If we are in VoIPFullAuthorization mode, merge the previously captured Voice VSA
    # on top of the regular Access-Accept (VLAN tunnel attributes, role
    # attributes, push/downloadable ACLs, access-filter rules).
    if (defined $args->{'_voip_vsa'} && ref($args->{'_voip_vsa'}) eq 'HASH'
        && ref($RAD_REPLY_REF) eq 'ARRAY' && @$RAD_REPLY_REF >= 1) {
        my @reply = @$RAD_REPLY_REF;
        my $status = shift @reply;
        $RAD_REPLY_REF = [
            $status,
            pf::radius::_merge_radius_attrs(@reply, %{$args->{'_voip_vsa'}}),
        ];
    }

CLEANUP:
    # If the device is lost or stolen, then ensure we execute the actions of the violation so the emails can be sent on connection
    $self->check_lost_stolen($mac);
    if ($do_auto_reg) {
        pf::registration::finalize_node_registration($node_obj, {}, $options, $pf::constants::realm::RADIUS_CONTEXT);
    }
    $status = $node_obj->save;
    if (is_error($status)) {
        $logger->error("Cannot save $mac error ($status)");
    }

    # cleanup
    $switch->disconnectRead();
    $switch->disconnectWrite();

AUDIT:
    $args->{'time'} = time;
    push @$RAD_REPLY_REF, $self->_addRadiusAudit($args);
    return $RAD_REPLY_REF;
}

=item accounting

=cut

sub accounting {
    my $timer = pf::StatsD::Timer->new();
    my ($self, $radius_request, $headers) = @_;
    my $logger = $self->logger;

    my ( $switch_mac, $switch_ip, $source_ip, $stripped_user_name, $realm ) = $self->_parseRequest($radius_request);

    $logger->debug("instantiating switch");
    my $switch = pf::SwitchFactory->instantiate( { switch_mac => $switch_mac, switch_ip => $switch_ip, controllerIp => $switch_ip }, {radius_request => $radius_request} );

    # is switch object correct?
    if ( !$switch ) {
        $logger->warn( "Can't instantiate switch ($switch_ip). This request will be failed. "
                . "Are you sure your switches.conf is correct?" );
        $pf::StatsD::statsd->increment(called() . ".error" );
        return [ $RADIUS::RLM_MODULE_FAIL, ( 'Reply-Message' => "Switch is not managed by PacketFence" ) ];
    }

    my ($nas_port_type, $eap_type, $mac, $port, $user_name, $nas_port_id, $session_id, $ifDesc) = $switch->parseRequest($radius_request);

    my %handled_natively = map { $_ => 1 }
        split(/,/, ($headers->{'X-PacketFence-Handled-Natively'} // ''));

    # update last_seen of MAC address as some activity from it has been seen
    # (skipped when pfacct already refreshed it natively for this packet)
    node_update_last_seen($mac) unless $handled_natively{node_last_seen};
    my $acct_status_type = $radius_request->{'Acct-Status-Type'};

    my $isStart  = $acct_status_type  == $ACCOUNTING::START;
    my $isStop   = $acct_status_type  == $ACCOUNTING::STOP;
    my $isUpdate = $acct_status_type  == $ACCOUNTING::INTERIM_UPDATE;

    my $connection = pf::Connection->new;
    $connection->identifyType($nas_port_type, $eap_type, $mac, $user_name, $switch, $radius_request);
    my $connection_type = $connection->attributesToBackwardCompatible;
    my $connection_sub_type = $connection->subType;

    if($isStart || $isUpdate){
        pf::accounting->cache->set($mac, $radius_request);
        pf::fingerbank::process($mac);
    }

    if ($isStop || $isUpdate) {

        $port = $switch->getIfIndexByNasPortId($nas_port_id) || $self->_translateNasPortToIfIndex($connection_type, $switch, $port);

        if($isStop){
            #handle radius floating devices
            $self->_handleAccountingFloatingDevices($switch, $mac, $port);
        }

    }

    if(isenabled($Config{radius_configuration}{filter_in_packetfence_accounting})){
        my %RAD_REPLY_REF;
        my $node_obj = node_attributes($mac);
        my $ssid;
        if (($connection_type & $WIRELESS) == $WIRELESS) {
            $ssid = $switch->extractSsid($radius_request);
        }
        my $args = {
            switch => $switch,
            switch_mac => $switch_mac,
            switch_ip => $switch_ip,
            source_ip => $source_ip,
            stripped_user_name => $stripped_user_name,
            realm => $realm,
            nas_port_type => $nas_port_type,
            eap_type => $eap_type // '',
            mac => $mac,
            ifIndex => $port,
            ifDesc => $ifDesc,
            user_name => $user_name,
            nas_port_id => $nas_port_type // '',
            session_id => $session_id,
            connection_type => $connection_type,
            connection_sub_type => $connection_sub_type,
            radius_request => $radius_request,
            ssid => $ssid,
            node_info => $node_obj,
            owner => person_view_simple($node_obj->{'pid'}),
            scope => "packetfence.accounting",
            connection => $connection,
        };
        my $filter = pf::access_filter::radius->new;
        my $rule = $filter->test($headers->{'X-FreeRADIUS-Server'}.".".$headers->{'X-FreeRADIUS-Section'}, $args);
        my ($reply, $status) = $filter->handleAnswerInRule($rule,$args,\%RAD_REPLY_REF);
        return [$status, %$reply];
    }
    return [ $RADIUS::RLM_MODULE_OK, ('Reply-Message' => "Accounting ok") ];
}

=item update_locationlog_accounting

Update the location log based on the accounting information

=cut

sub update_locationlog_accounting {
    my $timer = pf::StatsD::Timer->new({ sample_rate => 0.05, level => 6 });
    my ($self, $radius_request) = @_;
    my $logger = $self->logger;

    my ( $switch_mac, $switch_ip, $source_ip, $stripped_user_name, $realm ) = $self->_parseRequest($radius_request);

    $logger->debug("instantiating switch");
    my $switch = pf::SwitchFactory->instantiate( { switch_mac => $switch_mac, switch_ip => $switch_ip, controllerIp => $switch_ip }, {radius_request => $radius_request} );

    # is switch object correct?
    if ( !$switch ) {
        $logger->warn( "Can't instantiate switch ($switch_ip). This request will be failed. "
                . "Are you sure your switches.conf is correct?" );
        $pf::StatsD::statsd->increment(called() . ".error" );
        return [ $RADIUS::RLM_MODULE_FAIL, ( 'Reply-Message' => "Switch is not managed by PacketFence" ) ];
    }

    if ($switch->supportsRoamingAccounting()) {
        my ($nas_port_type, $eap_type, $mac, $port, $user_name, $nas_port_id, $session_id, $ifDesc) = $switch->parseRequest($radius_request);
        my $locationlog_mac = locationlog_last_entry_mac($mac);
        if (defined($locationlog_mac) && ref($locationlog_mac) eq 'HASH') {
            my $connection_type = str_to_connection_type($locationlog_mac->{connection_type});
            my $connection_sub_type = $locationlog_mac->{connection_sub_type};
            my $ssid;
            if (($connection_type & $WIRELESS) == $WIRELESS) {
                $ssid = $switch->extractSsid($radius_request);
                $logger->debug("SSID resolved to: $ssid") if (defined($ssid));
            }
            my $vlan;
            $vlan = $radius_request->{'Tunnel-Private-Group-ID'} if ( (defined( $radius_request->{'Tunnel-Type'}) && $radius_request->{'Tunnel-Type'} eq '13') && (defined($radius_request->{'Tunnel-Medium-Type'}) && $radius_request->{'Tunnel-Medium-Type'} eq '6') );
            $port = $switch->getIfIndexByNasPortId($nas_port_id) || $self->_translateNasPortToIfIndex($connection_type, $switch, $port);
            $switch->synchronize_locationlog($port, $vlan, $mac, undef, $connection_type, $connection_sub_type, $user_name, $ssid, $stripped_user_name, $realm, $locationlog_mac->{role}, $ifDesc, $locationlog_mac->{teap_username}, $locationlog_mac->{teap_machinename});
            return [ $RADIUS::RLM_MODULE_OK, ('Reply-Message' => "Update locationlog from accounting ok") ];
        }
    }
    return [ $RADIUS::RLM_MODULE_OK, ('Reply-Message' => "Did not update locationlog from the accounting") ];
}

=item * _parseRequest

Takes FreeRADIUS' RAD_REQUEST hash and process it to return
  AP-MAC
  Network Device IP
  Source-IP

=cut

sub _parseRequest {
    my ($self, $radius_request) = @_;
    my $logger = get_logger();
    my $ap_mac = $self->extractApMacFromRadiusRequest($radius_request);
    # freeradius 2 provides the client IP in NAS-IP-Address not Client-IP-Address (non-standard freeradius1 attribute)
    my $networkdevice_ip = $radius_request->{'NAS-IP-Address'} || $radius_request->{'Client-IP-Address'};
    my $source_ip = $radius_request->{'FreeRADIUS-Client-IP-Address'};
    my $stripped_user_name;
    if (defined($radius_request->{'Stripped-User-Name'})) {
        $stripped_user_name = $radius_request->{'Stripped-User-Name'};
    }
    my $realm;
    if (defined($radius_request->{'Realm'})) {
        # Handling possible FreeRADIUS multiple realms
        if ( ref($radius_request->{'Realm'}) eq 'ARRAY' ) {
            $realm = $radius_request->{'Realm'}->[0];
            $logger->info("RADIUS request contains more than one realm. Keeping the first one '$realm'");
        } else {
            $realm = $radius_request->{'Realm'};
        }
    }
    return ($ap_mac, $networkdevice_ip, $source_ip, $stripped_user_name, $realm);
}

sub extractApMacFromRadiusRequest {
    my ($self, $radius_request) = @_;
    my $logger = get_logger();
    # it's put in Called-Station-Id
    # ie: Called-Station-Id = "aa-bb-cc-dd-ee-ff:Secure SSID" or "aa:bb:cc:dd:ee:ff:Secure SSID"
    if (defined($radius_request->{'Called-Station-Id'})) {
        if ($radius_request->{'Called-Station-Id'} =~ /^
            # below is MAC Address with supported separators: :, - or nothing
            ([a-f0-9]{2}([-:]?[a-f0-9]{2}){5})
        /ix) {
            return clean_mac($1);
        } else {
            $logger->info("Unable to extract MAC from Called-Station-Id: ".$radius_request->{'Called-Station-Id'});
        }
    }

    return;
}


=item * _authorizeVoip - RADIUS authorization of VoIP

All of the parameters from the authorize method call are passed just in case someone who override this sub
need it. However, connection_type is passed instead of nas_port_type and eap_type and the switch object
instead of switch_ip.

Returns the same structure as authorize(), see it's POD doc for details.

=cut

sub _authorizeVoip {
    my $timer = pf::StatsD::Timer->new({ sample_rate => 0.05, level => 7 });
    my ($self, $args) = @_;
    my $logger = $self->logger;

    if (!$args->{'switch'}->supportsRadiusVoip()) {
        $logger->warn("Returning failure to RADIUS.");
        $args->{'switch'}->disconnectRead();
        $args->{'switch'}->disconnectWrite();
        return [
            $RADIUS::RLM_MODULE_FAIL,
            ('Reply-Message' => "Server reported: VoIP authorization over RADIUS not supported for this network device")
        ];
    }

    # When VoIPFullAuthorization is enabled the caller will continue through the regular
    # authorize flow, which performs its own synchronize_locationlog with the
    # computed role/vlan. Skip the VoIP-only locationlog write here to avoid
    # an immediately-overwritten entry.
    if (!isenabled($args->{'switch'}->{_VoIPFullAuthorization})) {
        $args->{'switch'}->synchronize_locationlog($args->{'ifIndex'}, $args->{'switch'}->getVlanByName($VOICE_ROLE), $args->{'mac'}, $VOIP, $args->{'connection_type'}, $args->{'connection_sub_type'}, $args->{'user_name'}, $args->{'ssid'}, undef, undef, $VOICE_ROLE, $args->{ifDesc}, undef, undef);
    }

    my %RAD_REPLY = $args->{'switch'}->getVoipVsa();
    $args->{'switch'}->disconnectRead();
    $args->{'switch'}->disconnectWrite();
    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test('returnAuthorizeVoip', $args);
    my ($reply, $status) = $filter->handleAnswerInRule($rule,$args,\%RAD_REPLY);
    return [$status, %$reply];
}

=item * _translateNasPortToIfIndex - convert the number in NAS-Port into an ifIndex only when relevant

=cut

sub _translateNasPortToIfIndex {
    my ($self, $conn_type, $switch, $port) = @_;
    my $logger = $self->logger;

    if (($conn_type & $WIRED) == $WIRED) {
        $logger->trace("(" . $switch->{_id} . ") translating NAS-Port to ifIndex for proper accounting");
        return $switch->NasPortToIfIndex($port);
    } elsif (($conn_type & $WIRELESS) == $WIRELESS && !defined($port)) {
        $logger->debug("(" . $switch->{_id} . ") got empty NAS-Port parameter, setting 0 to avoid breakage");
        $port = 0;
    }
    return $port;
}

=item * _isSwitchSupported

Determines if switch is supported by current connection type.

=cut

sub _isSwitchSupported {
    my ($self, $args) = @_;
    my $logger = $self->logger;

    if ($args->{'connection_type'} == $WIRED_MAC_AUTH) {
        return $args->{'switch'}->supportsWiredMacAuth();
    } elsif ($args->{'connection_type'} == $WIRED_802_1X) {
        return $args->{'switch'}->supportsWiredDot1x();
    } elsif ($args->{'connection_type'} == $WEBAUTH_WIRED) {
        return $args->{'switch'}->supportsWiredWebAuth();
    } elsif ($args->{'connection_type'} == $WEBAUTH_WIRELESS) {
        return $args->{'switch'}->supportsWirelessWebAuth();
    } elsif ($args->{'connection_type'} == $WIRELESS_MAC_AUTH) {
        # TODO implement supportsWirelessMacAuth (or supportsWireless)
        $logger->trace("Wireless doesn't have a supports...() call for now, always say it's supported");
        return $TRUE;
    } elsif ($args->{'connection_type'} == $WIRELESS_802_1X) {
        # TODO implement supportsWirelessMacAuth (or supportsWireless)
        $logger->trace("Wireless doesn't have a supports...() call for now, always say it's supported");
        return $TRUE;
    }
}

=item * _switchUnsupportedReply - what is sent to RADIUS when a switch is unsupported

=cut

sub _switchUnsupportedReply {
    my ($self, $args) = @_;
    my $logger = $self->logger;

    $logger->warn("(" . $args->{'switch'}->{_id} . ") Sending REJECT since switch is unsupported");
    $args->{'switch'}->disconnectRead();
    $args->{'switch'}->disconnectWrite();
    return [$RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Network device does not support this mode of operation")];
}

sub _handleStaticPortSecurityMovement {
    my $timer = pf::StatsD::Timer->new({level => 7});
    my ($self,$args) = @_;
    my $logger = $self->logger;
    #determine if $mac is authorized elsewhere
    my $locationlog_mac = locationlog_view_open_mac($args->{'mac'});
    #Nothing to do if there is no location log
    if ( !defined($locationlog_mac) || $locationlog_mac eq "0" ) {
        return undef;
    }

    my $old_switch_id = $locationlog_mac->{'switch'};
    #Nothing to do if it is the same switch
    if ( $old_switch_id eq $args->{'switch'}->{_id} ) {
        return undef;
    }

    my $oldSwitch = pf::SwitchFactory->instantiate($old_switch_id, {radius_request => $args->{radius_request}});
    if (!$oldSwitch) {
        $logger->error("Can not instantiate switch $old_switch_id !");
        return;
    }
    my $old_port   = $locationlog_mac->{'port'};
    if (!$oldSwitch->isStaticPortSecurityEnabled($old_port)){
        $logger->debug("Stopping port-security handling in radius since old location is not port sec enabled");
        return;
    }
    my $old_vlan   = $locationlog_mac->{'vlan'};
    my $is_old_voip = is_node_voip($args->{'mac'});

    # We check if the mac moved in a different switch. If it's a different port we don't care.
    # Let's say MAB + port sec on the same switch is a bit too extreme

    $logger->debug("has still open locationlog entry at $old_switch_id ifIndex $old_port");

    $logger->info("Will try to check on this node's previous switch if secured entry needs to be removed. ".
        "Old Switch IP: $old_switch_id");
    my $secureMacAddrHashRef = $oldSwitch->getSecureMacAddresses($old_port);
    if ( exists( $secureMacAddrHashRef->{$args->{'mac'}} ) ) {
        my $fakeMac = $oldSwitch->generateFakeMac( $is_old_voip, $old_port );
        $logger->info("de-authorizing $args->{'mac'} (new entry $fakeMac) at old location $old_switch_id ifIndex $old_port");
        $oldSwitch->authorizeMAC( $old_port, $args->{'mac'}, $fakeMac,
            ( $is_old_voip ? $oldSwitch->getVoiceVlan($old_port) : $oldSwitch->getVlan($old_port) ),
            ( $is_old_voip ? $oldSwitch->getVoiceVlan($old_port) : $oldSwitch->getVlan($old_port) ) );
    } else {
        $logger->info("MAC not found on node's previous switch secure table or switch inaccessible.");
    }
    locationlog_update_end_mac($args->{'mac'});
}

=item * _handleFloatingDevices

Takes care of handling the flow for the RADIUS floating devices when receiving an Accept-Request

=cut

sub _handleAccessFloatingDevices{
    my ($self, $args) = @_;
    my $logger = $self->logger;
    if( exists( $ConfigFloatingDevices{$args->{'mac'}} ) ){
        my $floatingDeviceManager = new pf::floatingdevice::custom();
        $floatingDeviceManager->enableMABFloating($args->{'mac'}, $args->{'switch'}, $args->{'ifIndex'});
    }
}

=item * _handleAccountingFloatingDevices

Takes care of handling the flow for the RADIUS floating devices when receiving an accounting stop

=cut

sub _handleAccountingFloatingDevices{
    my ($self, $switch, $mac, $port) = @_;
    my $logger = $self->logger;
    $logger->debug("Verifying if $mac has to be handled as a floating");
    if (exists( $ConfigFloatingDevices{$mac} ) ){
        my $floatingDeviceManager = new pf::floatingdevice::custom();

        my $floating_location = locationlog_view_open_mac($mac);
        $port = $floating_location->{port};
        if(!defined($port)){
            $logger->info("Cannot find locationlog entry for floating device $mac. Assuming floating device mode is off.");
            return;
        }

        $logger->info("Floating device $mac has just been detected as unplugged. Disabling floating device mode on $switch->{_ip} port $port");
        # close location log entry to remove the port from the floating mode.
        locationlog_update_end_mac($mac);
        # disable floating device mode on the port
        $floatingDeviceManager->disableMABFloating($switch, $port);
    }
}

=item logger

Return the current logger for the object

=cut

sub logger {
    my ($proto) = @_;
    return get_logger( ref($proto) || $proto );
}

=item switch_access

return RADIUS attributes or reject for switch login or VPN

=cut

sub switch_access {
    my ($self, $radius_request) = @_;
    my $logger = $self->logger;
    my $timer = pf::StatsD::Timer->new();
    my($switch_mac, $switch_ip,$source_ip,$stripped_user_name,$realm) = $self->_parseRequest($radius_request);
    $logger->debug("instantiating switch");
    my $switch = pf::SwitchFactory->instantiate({ switch_mac => $switch_mac, switch_ip => $switch_ip, controllerIp => $switch_ip}, {radius_request => $radius_request});
    # is switch object correct?
    if ( !$switch ) {
        $logger->warn( "Can't instantiate switch ($switch_ip). This request will be failed. "
                . "Are you sure your switches.conf is correct?" );
        $pf::StatsD::statsd->increment(called() . ".error" );
        return [ $RADIUS::RLM_MODULE_FAIL, ( 'Reply-Message' => "Switch is not managed by PacketFence" ) ];
    }
    my ($nas_port_type, $eap_type, $mac, $port, $user_name, $nas_port_id, $session_id, $ifDesc) = $switch->parseRequest($radius_request);

    my $connection = pf::Connection->new;
    $connection->identifyType($nas_port_type, $eap_type, $mac, $user_name, $switch, $radius_request);
    my $connection_type = $connection->attributesToBackwardCompatible;
    my $connection_sub_type = $connection->subType;
    my $password = $radius_request->{'User-Password'};
    if (exists($radius_request->{'PacketFence-UserPassword'})) {
        $password = decode_base64($radius_request->{'PacketFence-UserPassword'});
    }
    my $otp;

    # is switch object correct?
    if (!$switch) {
        $logger->warn(
            "Unknown switch ($switch_ip). This request will be failed."
        );
        return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Switch is not managed by PacketFence") ];
    }

    $logger->info("handling radius autz request: from switch_ip => ($switch_ip), "
        . "connection_type => " . connection_type_to_str($connection_type) . ","
        . "switch_mac => ".( defined($switch_mac) ? "($switch_mac)" : "(Unknown)" ).", mac => [$mac], port => ".( defined($port) ? "($port)" : "(Unknown)" ).", username => \"$user_name\"" );

    if ( !$switch->canDoCliAccess && !$switch->supportsVPN() && !$connection->isServiceTemplate && !$connection->isACLDownload)  {
        $logger->warn("CLI Access is not permit on this switch $switch->{_id}");
        return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "CLI or VPN Access is not allowed by PacketFence on this switch") ];
    }

    my $args = {
        switch => $switch,
        switch_mac => $switch_mac,
        switch_ip => $switch_ip,
        source_ip => $source_ip,
        stripped_user_name => $stripped_user_name,
        realm => $realm,
        username => $user_name,
        user_name => $user_name,
        radius_request => $radius_request,
        switch_group => $switch->{_group},
        switch_id => $switch->{_id},
        connection => $connection,
        scope => "packetfence.post-auth",
    };

    my $options = {};

    $options->{'last_connection_sub_type'} = $connection_sub_type;
    $options->{'last_connection_type'}     = connection_type_to_str($connection_type);
    $options->{'last_switch'}              = $switch->{_id};
    $options->{'last_port'}                = $port if defined $port && length($port);
    $options->{'last_vlan'}                = $args->{'vlan'} if (defined($args->{'vlan'}));
    $options->{'last_ssid'}                = $args->{'ssid'} if (defined($args->{'ssid'}));
    $options->{'last_dot1x_username'}      = $args->{'user_name'} if (defined($args->{'username'}));
    $options->{'realm'}                    = $args->{'realm'} if (defined($args->{'realm'}));
    $options->{'radius_request'}           = $args->{'radius_request'};

    my @sources = @{pf::authentication::getInternalAuthenticationSources()};
    my ( $return, $message, $extra );

    if ($connection->isVPN()) {
        $return = $self->vpn($args, $options, \@sources, \$extra, \$otp, \$password);
        return $return if (ref($return) eq 'ARRAY');
    } elsif ($connection->isServiceTemplate || $connection->isACLDownload) {
        if ($connection->isACLDownload && is_server_downloadable_acl($user_name)) {
            # Only the RADIUS server that defined the ACL can answer it: send its answer as is
            if (my $home_server = proxied_to($radius_request)) {
                $logger->info("Downloadable ACL $user_name defined by a RADIUS server, the answer of $home_server is sent as is");
                return [ $RADIUS::RLM_MODULE_OK ];
            }
            $logger->warn("Downloadable ACL $user_name defined by a RADIUS server was not proxied to that server: rejected. "
                . "Enable ProxyServerDownloadableACL in radius_filters.conf with the realm of that server "
                . "(requires filter_in_packetfence_authorize=enabled in pf.conf and a radiusd restart)");
            return [ $RADIUS::RLM_MODULE_REJECT ];
        }
        return  $self->advancedAccess($args, $options);
    } else {
        $return = $self->cli($args, $options, \@sources, \$extra, \$otp, \$password);
        return $return if (ref($return) eq 'ARRAY');
    }
}

sub advancedAccess {
    my ($self, $args, $options) = @_;
    return $args->{'switch'}->returnRadiusAdvanced($args, $options);
}


sub authenticate {
    my ($self, $args, $sources, $source_id, $extra, $otp, $password) = @_;
    my $logger = $self->logger;
    my ($return, $message);
    ( $return, $message, $$source_id, $$extra ) = pf::authentication::authenticate( {
            'username' =>  $args->{'radius_request'}->{'User-Name'},
            'password' =>  $$password,
            'rule_class' => $Rules::ADMIN,
            'context' => $pf::constants::realm::RADIUS_CONTEXT,
        }, @$sources );

    if ( !( defined($return) && $return == $TRUE ) ) {
        $logger->info("User $args->{'username'} tried to login in $args->{'switch'}{'_id'} but authentication failed");
        return [ $RADIUS::RLM_MODULE_USERLOCK, ( 'Reply-Message' => "Authentication failed on PacketFence" ) ];
    }
}

sub vpn {
    my ($self, $args, $options, $sources, $extra, $otp, $password) = @_;
    my $logger = $self->logger;

    my ($message);

    my ($nas_port_type, $eap_type, $mac, $port, $user_name, $nas_port_id, $session_id, $ifDesc) = $args->{'switch'}->parseVPNRequest($args->{'radius_request'});

    $args->{'nas_port_type'} = $nas_port_type // '';
    $args->{'eap_type'} = $eap_type // '';
    $args->{'mac'} = $mac // '';
    $args->{'ifIndex'} = $port // '';
    $args->{'ifDesc'} = $ifDesc // '';
    $args->{'nas_port_id'} = $nas_port_type // '';
    $args->{'session_id'} = $session_id // '';

    my $return = $self->mfa_pre_auth($args, $options, $sources, $extra, $otp, $password);
    return $return if (ref($return) eq 'ARRAY');
    $args->{'message'} = $return;
    if (defined($mac)) {
        Log::Log4perl::MDC->put( 'mac', $mac );
        my $role_obj = new pf::role::custom();

        my ($status_code, $node_obj) = pf::dal::node->find_or_create({"mac" => $mac});
        if (is_error($status_code)) {
            # Node unreadable (e.g. DB down): fail instead of proceeding with
            # a fabricated default node that would be saved over the real row.
            $logger->error("Unable to read node $mac from the database ($status_code). This request will be failed to avoid altering the access of the device.");
            return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Database is unavailable", RADIUS_FAILURE => 'database') ];
        }
        $node_obj->_load_locationlog;
        if ($status_code != $STATUS::CREATED) {
            # update last_seen of MAC address as some activity from it has been seen
            $node_obj->update_last_seen();
        }

        if (defined($session_id)) {
            $node_obj->sessionid($session_id);
        }
        $args->{'node_info'} = $node_obj;
        $args->{'node_info'}->{'last_seen'} = pf::util::mysql_date();
        $args->{'fingerbank_info'} = pf::node::fingerbank_info($mac, $node_obj);
        $options->{'fingerbank_info'} = $args->{'fingerbank_info'};

        my $profile = pf::Connection::ProfileFactory->instantiate($args->{'mac'},$options);
        $args->{'profile'} = $profile;
        @$sources = $profile->getFilteredAuthenticationSources($args->{'stripped_user_name'}, $args->{'realm'});

        $args->{'autoreg'} = 0;
        # should we auto-register? let's ask the role object
        my ( %info, $status, $status_msg, $do_auto_reg);
        $do_auto_reg = $role_obj->shouldAutoRegister($args);
        if ($do_auto_reg) {
            $args->{'autoreg'} = 1;
            my ($attributes, $action , %autoreg_node_defaults) = $role_obj->getNodeInfoForAutoReg($args);
            $args->{'action'} = $action;
            $args = { %$args, %$attributes } if (ref($attributes) eq 'HASH');
            $node_obj->merge(\%autoreg_node_defaults);
            if ($self->_unregister_on_unmatch($args, \%autoreg_node_defaults)) {
                $do_auto_reg = 0;
                $args->{'autoreg'} = 0;
                _keep_unregistered($node_obj);
            } else {
                $logger->debug("[$mac] auto-registering node");
                # automatic registration
                $info{autoreg} = 1;
                ($status, $status_msg) = pf::registration::setup_node_for_registration($node_obj, \%info, $action);
                if (is_error($status)) {
                    $logger->error("auto-registration of node failed $status_msg");
                    $do_auto_reg = 0;
                    $node_obj->{status} = "unreg";
                    return [ $RADIUS::RLM_MODULE_USERLOCK, ('Reply-Message' => $status_msg) ];
                }
            }
        }

        my $role = $role_obj->fetchRoleForNode($args);
        $args->{'user_role'} = $role->{role};
        $status = $node_obj->save;
        if (is_error($status)) {
            $logger->error("Cannot save $mac error ($status)");
        }
        $args->{'switch'}->synchronize_locationlog($port, undef, $mac,
            $args->{'isPhone'} ? $VOIP : $NO_VOIP, $VIRTUAL_VPN, undef, $user_name, undef, $args->{'stripped_user_name'}, $args->{'realm'}, $args->{'user_role'}, $ifDesc, undef, undef
        );
    }
    my $source_id = \@$sources;
    if (!defined($args->{'radius_request'}->{'MS-CHAP-Challenge'}) && ( !exists($args->{'radius_request'}->{"EAP-Type"}) || ( exists($args->{'radius_request'}->{"EAP-Type"}) && $args->{'radius_request'}->{"EAP-Type"} != $EAP_TLS && $args->{'radius_request'}->{"EAP-Type"} != $MS_EAP_AUTHENTICATION ) ) ) {
        my $return = $self->authenticate($args, $sources, \$source_id, $extra, $otp, $password);
        return $return if (ref($return) eq 'ARRAY');
    }
    $return = $self->mfa_post_auth($args, $options, $sources, $source_id, $extra ,$otp, $password);
    return $return if (ref($return) eq 'ARRAY');
    $args->{'message'} = $return;
    return $self->returnRadiusVpn($args, $options, $sources, $source_id, $extra);
}

sub cli {
    my ($self, $args, $options, $sources, $extra, $otp, $password) = @_;
    my $logger = $self->logger;

    my $profile = pf::Connection::ProfileFactory->instantiate($FAKE_MAC,$options);
    $args->{'profile'} = $profile;
    @$sources = $profile->getFilteredAuthenticationSources($args->{'stripped_user_name'}, $args->{'realm'});

    my $source_id = \@$sources;
    my $return = $self->mfa_pre_auth($args, $options, $sources, $extra, $otp, $password);
    return $return if (ref($return) eq 'ARRAY');
    $args->{'message'} = $return;
    return $self->returnRadiusCli($args, $options, $sources, $source_id, $extra) if $return;

    if (!defined($args->{'radius_request'}->{'MS-CHAP-Challenge'}) && ( !exists($args->{'radius_request'}->{"EAP-Type"}) || ( exists($args->{'radius_request'}->{"EAP-Type"}) && $args->{'radius_request'}->{"EAP-Type"} != $EAP_TLS && $args->{'radius_request'}->{"EAP-Type"} != $MS_EAP_AUTHENTICATION ) ) ) {
        my $return = $self->authenticate($args, $sources, \$source_id, $extra, $otp, $password);
        return $return if (ref($return) eq 'ARRAY');
    }

    $return = $self->mfa_post_auth($args, $options, $sources, $source_id, $extra ,$otp, $password);
    return $return if (ref($return) eq 'ARRAY');
    $args->{'message'} = $return;
    return $self->returnRadiusCli($args, $options, $sources, $source_id, $extra);
}

sub returnRadiusVpn{
    my ($self, $args, $options, $sources, $source_id, $extra) = @_;
    my $logger = $self->logger;
    if (!( defined($args->{'user_role'}) && $args->{'user_role'} ne "" )) {
        my $merged = { %$options, %$args };
        $merged->{'rule_class'} = $Rules::AUTH;
        $merged->{'context'} = $pf::constants::realm::RADIUS_CONTEXT;
        my $attributes;
        my $matched = pf::authentication::match2([@$sources], $merged, undef, \$attributes);

        my $values = $matched->{values};
        $args->{'user_role'} = $values->{$Actions::SET_ROLE};
    }
    pf::firewallsso::cache_vpn_role($args->{'radius_request'}{'NAS-IP-Address'} // $args->{'switch'}{'_ip'}, $args->{'user_name'}, $args->{'user_role'});
    return $args->{'switch'}->returnAuthorizeVPN($args);
}

sub returnRadiusCli{
    my ($self, $args, $options, $sources, $source_id, $extra) = @_;
    my $logger = $self->logger;
    my $merged = { %$options, %$args };
    $merged->{'rule_class'} = $Rules::AUTH;
    $merged->{'context'} = $pf::constants::realm::RADIUS_CONTEXT;
    my $attributes;
    my $matched = pf::authentication::match2([@$sources], $merged, undef, \$attributes);

    my $values = $matched->{values};
    $args->{'user_role'} = $values->{$Actions::SET_ROLE};

    $merged->{'rule_class'} = $Rules::ADMIN;
    $merged->{'context'} = $pf::constants::realm::RADIUS_CONTEXT;
    $merged->{'action'} = $Actions::SET_ACCESS_LEVEL;
    $matched = pf::authentication::match2($source_id, $merged, $extra, \$attributes);
    my $value = $matched->{values}{$Actions::SET_ACCESS_LEVEL} if $matched;
    if ($value) {
        my @values = split(',', $value);
        foreach $value (@values) {
            if (exists $pf::config::ConfigAdminRoles{$value}->{'ACTIONS'}->{'SWITCH_LOGIN_WRITE'}) {
                return $args->{'switch'}->returnAuthorizeWrite($args);
            }
            if (exists $pf::config::ConfigAdminRoles{$value}->{'ACTIONS'}->{'SWITCH_LOGIN_READ'}) {
                return $args->{'switch'}->returnAuthorizeRead($args);
            }
            if (exists $pf::config::ConfigAdminRoles{$value}->{'ACTIONS'}->{'SWITCH_PROBE'}) {
                return $args->{'switch'}->returnAuthorizeProbe($args);
            }
        }
        $logger->error("User $args->{'user_name'} has no role (Switches CLI - Read or Switches CLI - Write or Switches Probe) to permit to login in $args->{'switch'}{'_id'} ");
        return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "User has no role defined in PacketFence to allow switch login (SWITCH_LOGIN_READ or SWITCH_LOGIN_WRITE or SWITCH_PROBE)") ];
    } else {
        $logger->info("User $args->{'user_name'} has no role (Switches CLI - Read or Switches CLI - Write or Switches Probe) to permit to login in $args->{'switch'}{'_id'}");
        return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "User has no role defined in PacketFence to allow switch login (SWITCH_LOGIN_READ or SWITCH_LOGIN_WRITE or SWITCH_PROBE)") ];
    }
}

=head2 _mfa_or_reject

The MFA triggered by a source action, or the rejection of the request when no
such MFA is configured (ex: deleted after the source was configured): the
second factor required by the source cannot be checked, so the request is
rejected instead of being accepted without it.

Returns C<($mfa, undef)> or C<(undef, $radius_reply)>.

=cut

sub _mfa_or_reject {
    my ($self, $mfa_id, $matched) = @_;
    my $mfa = pf::factory::mfa->new($mfa_id);
    return ($mfa, undef) if defined $mfa;
    my $source_id = $matched->{source_id} // 'unknown';
    $self->logger->error("The source $source_id triggers the MFA $mfa_id, which is not configured: rejecting the request");
    # Do not leak the MFA name to the RADIUS client: the log has the details
    return (undef, [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "Multi-factor authentication is not available") ]);
}

sub mfa_post_auth {
    my ($self, $args, $options, $sources, $source_id, $extra ,$otp, $password) = @_;
    my $logger = $self->logger;
    $logger->info("MFA Post Authentication");
    my $merged = { %$options, %$args };
    $merged->{'rule_class'} = $Rules::AUTH;
    $merged->{'context'} = $pf::constants::realm::RADIUS_CONTEXT;
    my $attributes;

    my $matched = pf::authentication::match2($source_id, $merged, $$extra, \$attributes);

    my $value = $matched->{values}{$Actions::TRIGGER_RADIUS_MFA} if $matched;
    if ($value) {
        my ($mfa, $reject) = $self->_mfa_or_reject($value, $matched);
        return $reject if $reject;
        # If the mfa method is secondary password do nothing, the mfa will be triggered on a second request.
        if ($mfa->radius_mfa_method eq 'second-password') {
            my $cache = pf::mfa->cache;
            if (!$cache->get($args->{'radius_request'}->{'User-Name'}." authenticated")) {
                $cache->set($args->{'radius_request'}->{'User-Name'}." authenticated", $TRUE, normalize_time($mfa->cache_duration));
                return "Authenticated, waiting for the OTP code";
            }
        } else {
            my ($result, $message) = $mfa->check_user($args->{'radius_request'}->{'User-Name'}, $$otp);
            if ($result != $TRUE) {
                return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => $message) ];
            }
            return $message;
        }
    }
}

sub mfa_pre_auth {
    my ($self, $args, $options, $sources, $extra, $otp, $password) = @_;
    my $logger = $self->logger;
    my $caller = (caller(1))[3];

    $logger->info("MFA Pre Authentication");
    # Special case where we need to check if there is a MFA config who exist and if we need to split the password field
    $args->{'mac'} = $FAKE_MAC unless defined($args->{'mac'});
    my $profile = pf::Connection::ProfileFactory->instantiate($args->{'mac'},$options);
    $args->{'profile'} = $profile;
    @$sources = $profile->getFilteredAuthenticationSources($args->{'stripped_user_name'}, $args->{'realm'});
    my $merged = { %$options, %$args };
    $merged->{'rule_class'} = $Rules::AUTH;
    $merged->{'context'} = $pf::constants::realm::RADIUS_CONTEXT;
    my $attributes;
    my $matched = pf::authentication::match2([@$sources], $merged, $$extra, \$attributes);
    my $source_id = \@$sources;
    # Verify if the user succeed the MFA on the portal
    # Only relevant when the switch validates the portal MFA
    my $value = $matched->{values}{$Actions::TRIGGER_PORTAL_MFA} if $matched;
    if ($value && isenabled($args->{switch}->{_PostMfaValidation})) {
        my (undef, $reject) = $self->_mfa_or_reject($value, $matched);
        return $reject if $reject;
        my $cache = pf::mfa->cache;
        if ($cache->get($args->{'username'}."mfapreauth") && $cache->get($args->{'username'}."mfapostauth")) {
            $cache->remove($args->{'username'}."mfapostauth");
            $cache->remove($args->{'username'}."mfapreauth");
            return $self->returnRadiusVpn($args, $options, $sources, $source_id, $extra);
        }
        if ($cache->get($args->{'username'}."mfapreauth") && !$cache->get($args->{'username'}."mfapostauth")) {
            return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => "MFA portal verification failed") ];
        }
    }

    $value = $matched->{values}{$Actions::TRIGGER_RADIUS_MFA} if $matched;
    if ($value) {
        my ($mfa, $reject) = $self->_mfa_or_reject($value, $matched);
        return $reject if $reject;
        my $cache = pf::mfa->cache;
        my $split_char = $mfa->split_char;
        if ($$password =~ /^(.*)$split_char(sms|push|phone)(\d?)$/i) {
            $$password = $1;
            $$otp = $2;
        }
        if ($mfa->radius_mfa_method eq 'strip-otp' || $mfa->radius_mfa_method eq 'sms' || $mfa->radius_mfa_method eq 'phone' || $cache->get($args->{'radius_request'}->{'User-Name'})) {
            # Previously did a authentication request ?
            if (my $infos = $cache->get($args->{'radius_request'}->{'User-Name'})) {
                my ($result, $message)= $mfa->check_user($args->{'radius_request'}->{'User-Name'}, $$password, $infos->{'device'});
                if ($result != $TRUE) {
                    return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => $message) ];
                } else {
                    if ($caller eq "pf::radius::vpn") {
                        $args->{'message'} = $message;
                        return $self->returnRadiusVpn($args, $options, $sources, $source_id, $extra);
                } else {
                        return $message;
                    }
                }
            }
            my @otp = split($mfa->split_char,$$password);
            $$password = $otp[0];
            $$otp = $otp[1];
        } elsif ($mfa->radius_mfa_method eq 'second-password') {
            if (my $authenticated = $cache->get($args->{'radius_request'}->{'User-Name'}." authenticated")) {
                if ($authenticated) {
                    my ($result, $message) = $mfa->check_user($args->{'radius_request'}->{'User-Name'}, $$password);
                    if ($result != $TRUE) {
                        return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => $message)];
                    } else {
                        if ($caller eq "pf::radius::vpn") {
                            $args->{'message'} = $message;
                            return $self->returnRadiusVpn($args, $options, $sources, $source_id, $extra);
                        } else {
                            return $message;
                        }
                    }
                } else {
                    my $device = $cache->get($args->{'radius_request'}->{'User-Name'});
                    my ($result, $message) = $mfa->check_user($args->{'radius_request'}->{'User-Name'}, $$password, $device);
                    if ($result != $TRUE) {
                        return [ $RADIUS::RLM_MODULE_FAIL, ('Reply-Message' => $message) ];
                    } else {
                        if ($caller eq "pf::radius::vpn") {
                            $args->{'message'} = $message;
                            return $self->returnRadiusVpn($args, $options, $sources, $source_id, $extra);
                        } else {
                            return $message;
                        }
                    }
                }
            }
        }
    }
    return $FALSE;
}

our %ARGS_TO_RADIUS_ATTRIBUTES = (
    mac => 'PacketFence-Mac',
    user_name => 'PacketFence-UserName',
    ifIndex => 'PacketFence-IfIndex',
    isPhone => 'PacketFence-IsPhone',
    ssid => 'PacketFence-SSID',
    autoreg => 'PacketFence-AutoReg',
    eap_type => 'PacketFence-Eap-Type',
    connection_type => 'PacketFence-Connection-Type',
    user_role => 'PacketFence-Role',
    time => 'PacketFence-Request-Time',
    portal => 'PacketFence-Profile',
    matched_source => 'PacketFence-Source',
);

# source is deliberately not mapped: node.source is persisted, so it would report
# the source of a past login on requests that matched none (see matched_source).
our %NODE_ATTRIBUTES_TO_RADIUS_ATTRIBUTES = (
    status => 'PacketFence-Status',
    portal => 'PacketFence-Profile',
    computername => 'PacketFence-Computer-Name',
);

our %SWITCH_ATTRIBUTES_TO_RADIUS_ATTRIBUTES = (
    _id => 'PacketFence-Switch-Id',
    _ip => 'PacketFence-Switch-Ip-Address',
    _switchMac => 'PacketFence-Switch-Mac',
);

=item _addRadiusAudit

=cut

sub _addRadiusAudit {
    my ($self, $args) = @_;
    my $stash = {};
    _update_audit_stash($stash, \%ARGS_TO_RADIUS_ATTRIBUTES, $args);
    my $switch = $args->{switch};
    if ($switch) {
        _update_audit_stash($stash, \%SWITCH_ATTRIBUTES_TO_RADIUS_ATTRIBUTES, $switch);
    }
    my $node = $args->{node_info};
    if($node) {
        _update_audit_stash($stash, \%NODE_ATTRIBUTES_TO_RADIUS_ATTRIBUTES, $node);
    }
    $stash->{'PacketFence-Connection-Type'} = connection_type_to_str($stash->{'PacketFence-Connection-Type'})
      if exists $stash->{'PacketFence-Connection-Type'} && defined $stash->{'PacketFence-Connection-Type'};
    return (RADIUS_AUDIT => $stash);
}

sub _update_audit_stash {
    my ($stash, $lookup, $args) = @_;
    foreach my $key (keys %$lookup) {
        next unless exists $args->{$key} && defined $args->{$key};
        $stash->{$lookup->{$key}} = $args->{$key};
    }
}

=item handleNtlmCaching

Handle NTLM caching if necessary

=cut

sub handleNtlmCaching {
    my ($self, $radius_request) = @_;
    my $logger = get_logger;
    my $domain = $radius_request->{"PacketFence-Domain"};
    my $usedNtHash = $radius_request->{"PacketFence-NTCacheHash"};

    if($domain && isenabled($ConfigDomain{$domain}{ntlm_cache})) {
        my $radius_username = $radius_request->{'Stripped-User-Name'} || $radius_request->{'User-Name'};
        my $cache_key = "$domain.$radius_username";
        my $username = pf::domain::ntlm_cache::get_from_cache($cache_key);
        if (defined($usedNtHash) && $usedNtHash && defined($username)) {
            my $client = pf::api::queue_cluster->new(queue => "general");
            $client->notify_all("update_user_in_redis_cache", $domain, $username);
        }
        else {
            my $client = pf::api::queue->new(queue => "general");
            $client->notify("cache_user_ntlm", $domain, $radius_username);
        }
    }
}

=head2 checkConnectionTypeChange

Detect if a device has changed its transport type (wired vs wireless) since a MAC shouldn't switch from one to another

=cut

sub handleConnectionTypeChange {
    my ($self, $mac, $current_connection) = @_;
    if (isenabled($Config{network}{connection_type_change_detection})) {
        my $client = pf::api::queue->new(queue => "general");
        $client->notify("detect_connection_type_transport_change", $mac, $current_connection);
    }
}

# Scopes already warned about a request without a switch IP, see radius_filter
my %WARNED_NO_SWITCH_IP;

=head2 radius_filter

Handle radius filter request

=cut

sub radius_filter {
    my ($self, $scope, $radius_request) = @_;
    my $logger = $self->logger;
    my ($do_auto_reg, %autoreg_node_defaults);
    my($switch_mac, $switch_ip,$source_ip,$stripped_user_name,$realm) = $self->_parseRequest($radius_request);
    my %RAD_REPLY_REF;

    # The proxy sections of FreeRADIUS body the proxied copy / the home server's
    # reply unless rest.conf asks for the original request as well
    # (body_lists = "request ..."): without NAS-IP-Address nor switch MAC there
    # is no switch and no endpoint to evaluate the filters against. A switch
    # defined by its MAC (Called-Station-Id) is still looked up.
    # Warned once per process and scope, and no Reply-Message: in post-proxy it
    # would end up in the Access-Accept sent to the switch.
    if ((!defined($switch_ip) || $switch_ip eq '') && (!defined($switch_mac) || $switch_mac eq '')) {
        unless ($WARNED_NO_SWITCH_IP{$scope}++) {
            $logger->warn(
                "No switch IP (NAS-IP-Address / Client-IP-Address) nor switch MAC (Called-Station-Id) in the RADIUS request handed to the $scope filter: skipping the filters. "
                ."In the pre-proxy/post-proxy sections make sure rest.conf sends the request list (body_lists). "
                ."Logged once per process."
            );
        }
        return [ $RADIUS::RLM_MODULE_NOOP ];
    }

    $logger->debug("instantiating switch");
    my $switch = pf::SwitchFactory->instantiate({ switch_mac => $switch_mac, switch_ip => $switch_ip, controllerIp => $switch_ip}, {radius_request => $radius_request});

    # is switch object correct?
    if (!$switch) {
        $logger->warn(
            "Can't instantiate switch (" . ($switch_ip // $switch_mac) . "). This request will be failed. "
            ."Are you sure your switches.conf is correct?"
        );
        return [ $RADIUS::RLM_MODULE_NOOP, ('Reply-Message' => "Switch is not managed by PacketFence") ];
    }

    my ($nas_port_type, $eap_type, $mac, $port, $user_name, $nas_port_id, $session_id, $ifDesc) = $switch->parseRequest($radius_request);

    if (!$mac) {
        #define manually the mac since in radius_filter it's not something mandatory
        $mac = "00:11:22:33:44:55";
    }
    Log::Log4perl::MDC->put( 'mac', $mac );
    my ($status_code, $node_obj) = pf::dal::node->find_or_create({"mac" => $mac});
    if (is_error($status_code)) {
        # Node unreadable (e.g. DB down): don't evaluate filters against a
        # fabricated default node; decline like the unknown-switch case above.
        $logger->error("Unable to read node $mac from the database ($status_code). Skipping radius filters.");
        return [ $RADIUS::RLM_MODULE_NOOP, ('Reply-Message' => "Database is unavailable") ];
    }
    my $connection = pf::Connection->new;
    $connection->identifyType($nas_port_type, $eap_type, $mac, $user_name, $switch, $radius_request);
    my $connection_type = $connection->attributesToBackwardCompatible;
    my $connection_sub_type = $connection->subType;
    # switch-specific information retrieval
    my $ssid;
    if (($connection_type & $WIRELESS) == $WIRELESS) {
        $ssid = $switch->extractSsid($radius_request);
        $logger->debug("SSID resolved to: $ssid") if (defined($ssid));
    }
    my $args = {
        switch => $switch,
        switch_mac => $switch_mac,
        switch_ip => $switch_ip,
        source_ip => $source_ip,
        stripped_user_name => $stripped_user_name,
        realm => $realm,
        nas_port_type => $nas_port_type,
        eap_type => $eap_type // '',
        mac => $mac,
        ifIndex => $port,
        ifDesc => $ifDesc,
        user_name => $user_name,
        nas_port_id => $nas_port_type // '',
        session_id => $session_id,
        connection_type => $connection_type,
        connection_sub_type => $connection_sub_type,
        radius_request => $radius_request,
        ssid => $ssid,
        node_info => $node_obj,
        owner => person_view_simple($node_obj->{'pid'}),
        scope => $scope,
        connection => $connection,
    };

    my $options = {};

    $options->{'last_connection_sub_type'} = $connection_sub_type;
    $options->{'last_connection_type'}     = connection_type_to_str($connection_type);
    $options->{'last_switch'}              = $switch->{_id};
    $options->{'last_port'}                = $port if defined $port && length($port);
    $options->{'last_vlan'}                = $args->{'vlan'} if (defined($args->{'vlan'}));
    $options->{'last_ssid'}                = $args->{'ssid'} if (defined($args->{'ssid'}));
    $options->{'last_dot1x_username'}      = $args->{'user_name'} if (defined($args->{'username'}));
    $options->{'realm'}                    = $args->{'realm'} if (defined($args->{'realm'}));
    $options->{'radius_request'}           = $args->{'radius_request'};

    # Exception for cisco DACL
    if ($connection->isServiceTemplate || $connection->isACLDownload) {
        # A downloadable ACL defined by the RADIUS server of a proxied realm
        # (Cisco ISE and ACS name it #ACSACL#-IP-<name>-<version>, a name
        # PacketFence never gives to a role) can't be answered here: in authorize
        # a filter sends it to that server, the other scopes use the filters as usual
        if (!($connection->isACLDownload && is_server_downloadable_acl($user_name))) {
            return $self->advancedAccess($args, $options);
        }
        return $self->server_downloadable_acl_filter($scope, $args) if $scope eq 'packetfence.authorize';
    }

    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test($scope, $args);
    my ($reply, $status) = $filter->handleAnswerInRule($rule,$args,\%RAD_REPLY_REF);
    return [$status, %$reply];
}

=head2 server_downloadable_acl_filter

Authorize filter of a downloadable ACL defined by a RADIUS server: the matching
rule must send it to a realm proxied to RADIUS servers (control:Proxy-To-Realm)
or reject it. Anything else is rejected, the request would otherwise be
answered locally with an empty Access-Accept.

=cut

sub server_downloadable_acl_filter {
    my ($self, $scope, $args) = @_;
    my $logger = $self->logger;
    my $user_name = $args->{user_name};
    my $filter = pf::access_filter::radius->new;
    my $rule = $filter->test($scope, $args);
    if (!defined $rule) {
        $logger->warn("No $scope rule matched downloadable ACL $user_name defined by a RADIUS server: rejected. "
            . "Enable ProxyServerDownloadableACL in radius_filters.conf with the realm of that server");
        return [ $RADIUS::RLM_MODULE_REJECT ];
    }

    my %RAD_REPLY_REF;
    my ($reply, $status) = $filter->handleAnswerInRule($rule, $args, \%RAD_REPLY_REF);
    return [$status, %$reply] if $status == $RADIUS::RLM_MODULE_REJECT;
    my $realm = proxy_to_realm($reply);
    if (!is_proxied_realm($realm)) {
        $logger->warn("$scope rule $rule->{_rule} matched downloadable ACL $user_name defined by a RADIUS server "
            . (defined $realm ? "with Proxy-To-Realm = $realm, which is not a realm with RADIUS authentication servers" : "without setting control:Proxy-To-Realm")
            . ": rejected");
        return [ $RADIUS::RLM_MODULE_REJECT ];
    }
    return [$status, %$reply];
}

=head2 proxy_to_realm

The realm a filter answer proxies the request to (control:Proxy-To-Realm, or
its config: alias), undef if none

=cut

sub proxy_to_realm {
    my ($reply) = @_;
    my ($key) = sort grep { /^(?:control|config):Proxy-To-Realm$/ } keys %$reply;
    return undef unless defined $key;
    my $realm = $reply->{$key};
    $realm = $realm->[-1] if ref($realm) eq 'ARRAY';
    return $realm;
}

=head2 is_proxied_realm

Whether FreeRADIUS proxies a request sent to this realm: the realm FreeRADIUS
selects for it (see freeradius_realm) has RADIUS authentication servers.
LOCAL, NULL and a realm without servers answer locally.

=cut

sub is_proxied_realm {
    my ($realm) = @_;
    my $name = freeradius_realm($realm);
    return defined($name) && $ConfigRealm{$name}{radius_auth} ? $TRUE : $FALSE;
}

=head2 freeradius_realm

The PacketFence realm FreeRADIUS selects for a Proxy-To-Realm value, as its
realm_find2 does (src/main/realms.c): the realm with that name (not case
sensitive), else the regex realm whose name in proxy.conf, "~" followed by its
regex, is the value (case sensitive), else DEFAULT. The value is never matched
against a regex. undef when no Proxy-To-Realm is set or no realm is found.

=cut

sub freeradius_realm {
    my ($realm) = @_;
    return undef if !defined($realm) || $realm eq '';
    my $name = _freeradius_realm_by_name($realm);
    return $name if defined $name;
    foreach my $name (@ConfigOrderedRealm) {
        my $regex = $ConfigRealm{$name}{regex};
        return $name if _is_regex_realm($name) && "~$regex" eq $realm;
    }
    return _freeradius_realm_by_name($pf::constants::realm::DEFAULT);
}

sub _freeradius_realm_by_name {
    my ($realm) = @_;
    my $name = lc($realm);
    return exists($ConfigRealm{$name}) && !_is_regex_realm($name) ? $name : undef;
}

sub _is_regex_realm {
    my ($name) = @_;
    my $regex = $ConfigRealm{$name}{regex};
    return defined($regex) && $regex ne '';
}

=head2 proxied_to

The home server a request was proxied to (PacketFence-Proxied-To, set in the
request by the post-proxy section of the packetfence virtual server), undef if
it was not proxied

=cut

sub proxied_to {
    my ($radius_request) = @_;
    my $home_server = $radius_request->{'PacketFence-Proxied-To'};
    $home_server = $home_server->[0] if ref($home_server) eq 'ARRAY';
    return defined($home_server) && $home_server ne '' ? $home_server : undef;
}

=head2 is_server_downloadable_acl

Whether the downloadable ACL requested by a Cisco device is one defined by a
RADIUS server (Cisco ISE or ACS) rather than by PacketFence

=cut

sub is_server_downloadable_acl {
    my ($user_name) = @_;
    return defined($user_name) && $user_name =~ /^#ACSACL#-IP(?:V6)?-/ ? $TRUE : $FALSE;
}

=head2 check_lost_stolen

Check if device is lost or stolen and execute the actions (including email)

=cut

sub check_lost_stolen {
    my ($self, $mac) = @_;
    my $is_lost_stolen = security_event_exist_open($mac, $LOST_OR_STOLEN);

    if($is_lost_stolen) {
        pf::action::action_execute( $mac, $LOST_OR_STOLEN, "Endpoint has just connected on the network" );
    }
}

sub handleUnboundDPSK {
    my ($self, $radius_request, $switch, $profile, $connection, $args) = @_;
    my $logger = get_logger;

    if($profile->unboundDpskEnabled()) {
        my $accept = $FALSE;
        if(my $pid = $switch->find_user_by_psk($radius_request,$args)) {
            $logger->info("Unbound DPSK user found $pid. Changing this request to use the 802.1x logic");
            $connection->isMacAuth($FALSE);
            $connection->is8021X($TRUE);
            $connection->isEAP($TRUE);
            $connection->subType($EAP_PSK);
            $connection->_attributesToString;
            $args->{connection_type} = $connection->attributesToBackwardCompatible;
            $args->{connection_sub_type} = $connection->subType;
            $args->{username} = $args->{stripped_user_name} = $args->{user_name} = $pid;
            $accept = $TRUE;
        }
        return ($accept, $connection, $args->{connection_type}, $args->{connection_sub_type}, $args);
    }
    else {
        return ($TRUE, $connection, $args->{connection_type}, $args->{connection_sub_type}, $args);
    }
}

sub _machine_auth_detection {
    my ($self, $user_name, $node_obj, $options) = @_;
    my $logger = get_logger;
    if ( defined($user_name) && $user_name =~ /^host\// ) {
        $logger->info("is doing machine auth with account '$user_name'.");
        $$node_obj->machine_account($user_name);
        $$options->{'machine_account'} = $user_name;
    }
}

=item _merge_radius_attrs

Merge two flat lists of RADIUS attribute key/value pairs. When the same
attribute appears on both sides, values are combined into an arrayref so
multivalued attributes (e.g. Cisco-AVPair, Filter-Id) are preserved.

=cut

sub _merge_radius_attrs {
    my (@pairs) = @_;
    my @order;
    my %merged;
    while (my ($k, $v) = splice(@pairs, 0, 2)) {
        if (exists $merged{$k}) {
            my @existing = ref($merged{$k}) eq 'ARRAY' ? @{$merged{$k}} : ($merged{$k});
            my @incoming = ref($v)         eq 'ARRAY' ? @$v             : ($v);
            $merged{$k}  = [@existing, @incoming];
        } else {
            push @order, $k;
            $merged{$k} = $v;
        }
    }
    return map { ($_ => $merged{$_}) } @order;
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
# vim: set tabstop=4:
# vim: set backspace=indent,eol,start:
