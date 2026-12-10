#!/usr/bin/perl

=head1 NAME

server_downloadable_acl

=head1 DESCRIPTION

A downloadable ACL defined by a RADIUS server (Cisco ISE or ACS,
#ACSACL#-IP-<name>-<version>) goes through the RADIUS filters, which must proxy
it to a realm with RADIUS servers, and the answer of the server is sent as is
only when the request was proxied. A downloadable ACL of PacketFence is still
answered by the switch module.

=cut

use strict;
use warnings;
#
BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 43;
use pf::radius;
use pf::radius::constants;
use pf::config qw(%Config);
use pf::SwitchFactory;
use pf::Switch::Cisco::Cisco_IOS_15_5;
use pf::access_filter::radius;
use pf::dal::node;
use Test::NoWarnings;

# Realms as pfconfig gives them (lowercased names, configured order): one
# proxied by name, a regex realm with servers, LOCAL, one without servers and
# DEFAULT, first without servers
untie %pf::config::ConfigRealm;
untie @pf::config::ConfigOrderedRealm;
%pf::config::ConfigRealm = (
    'ise.lab'    => { radius_auth => 'ISE' },
    'ise-regex'  => { radius_auth => 'ISE2', regex => '^ise[0-9]+\.example$' },
    'local'      => {},
    'no-servers' => { radius_acct => 'ACCT' },
    'default'    => {},
);
@pf::config::ConfigOrderedRealm = ('ise.lab', 'ise-regex', 'local', 'no-servers', 'default');

my (@advanced, @filter_tests, $rule_to_return, $answer_to_return, $status_to_return);
{
    no warnings qw(redefine once);
    *pf::SwitchFactory::instantiate = sub {
        return pf::Switch::Cisco::Cisco_IOS_15_5->new({ id => '192.0.2.24', ip => '192.0.2.24' });
    };
    *pf::dal::node::find_or_create = sub {
        return (200, bless {}, 'pf::dal::node');
    };
    *pf::radius::advancedAccess = sub {
        my ($self, $args) = @_;
        push @advanced, $args->{user_name};
        return [ $RADIUS::RLM_MODULE_OK, 'control:Proxy-To-Realm' => 'LOCAL' ];
    };
    *pf::access_filter::radius::test = sub {
        my ($self, $scope, $args) = @_;
        push @filter_tests, "$scope $args->{user_name}";
        return $rule_to_return;
    };
    *pf::access_filter::radius::handleAnswerInRule = sub {
        my ($self, $rule) = @_;
        return defined $rule ? ({ %$answer_to_return }, $status_to_return) : ({}, $RADIUS::RLM_MODULE_OK);
    };
}

my $SERVER_ACL = '#ACSACL#-IP-PERMIT_ALL-5f7e1a0b';

ok(pf::radius::is_server_downloadable_acl($SERVER_ACL), 'IPv4 downloadable ACL of a RADIUS server');
ok(pf::radius::is_server_downloadable_acl('#ACSACL#-IPV6-PERMIT_ALL-5f7e1a0b'), 'IPv6 downloadable ACL of a RADIUS server');
ok(!pf::radius::is_server_downloadable_acl('#ACSACL#guest-1a2b3c'), 'downloadable ACL of PacketFence (role-session)');
ok(!pf::radius::is_server_downloadable_acl(undef), 'no User-Name');

ok(pf::radius::is_proxied_realm('ise.lab'), 'a realm with RADIUS servers is proxied');
ok(pf::radius::is_proxied_realm('ISE.LAB'), 'realm names are not case sensitive');
ok(!pf::radius::is_proxied_realm('ise2.example'), 'the value is not matched against realm regexes: DEFAULT, without servers');
is(pf::radius::freeradius_realm('ise2.example'), 'default', 'a value matching a realm regex selects DEFAULT');
ok(pf::radius::is_proxied_realm('~^ise[0-9]+\.example$'), 'a regex realm is selected by its name in proxy.conf');
ok(!pf::radius::is_proxied_realm('~^ISE[0-9]+\.example$'), 'the name of a regex realm is case sensitive');
ok(!pf::radius::is_proxied_realm('ise-regex'), 'FreeRADIUS does not know a regex realm by its PacketFence name');
ok(!pf::radius::is_proxied_realm('LOCAL'), 'LOCAL is not proxied');
ok(!pf::radius::is_proxied_realm('no-servers'), 'a realm without RADIUS authentication servers is not proxied');
ok(!pf::radius::is_proxied_realm('ACME'), 'an unknown realm is not proxied');
ok(!pf::radius::is_proxied_realm(''), 'an empty realm is not proxied');
ok(!pf::radius::is_proxied_realm(undef), 'no realm is not proxied');

# DEFAULT with RADIUS servers: FreeRADIUS proxies a value it doesn't find
$pf::config::ConfigRealm{default} = { radius_auth => 'ISE' };
ok(pf::radius::is_proxied_realm('ACME'), 'an unknown realm is proxied when DEFAULT has RADIUS servers');
ok(pf::radius::is_proxied_realm('ise2.example'), 'a value matching a realm regex is proxied when DEFAULT has RADIUS servers');
ok(!pf::radius::is_proxied_realm('LOCAL'), 'LOCAL is still not proxied');
ok(!pf::radius::is_proxied_realm(undef), 'no realm is still not proxied');
$pf::config::ConfigRealm{default} = {};

is(pf::radius::proxy_to_realm({ 'config:Proxy-To-Realm' => 'ise.lab' }), 'ise.lab', 'config: is an alias of control:');
is(pf::radius::proxy_to_realm({ 'control:Proxy-To-Realm' => [ 'ise.lab' ] }), 'ise.lab', 'a list answer');
is(pf::radius::proxy_to_realm({ 'Reply-Message' => 'x' }), undef, 'no realm in the answer');

sub acl_download {
    my ($user_name, %extra) = @_;
    return {
        'NAS-IP-Address' => '192.0.2.24',
        'User-Name'      => $user_name,
        'Cisco-AVPair'   => [ 'aaa:service=ip_admission', 'aaa:event=acl-download' ],
        %extra,
    };
}

my $radius = pf::radius->new;

sub authorize {
    my ($answer, $status) = @_;
    $rule_to_return = { _rule => 'ProxyServerDownloadableACL' };
    $answer_to_return = $answer;
    $status_to_return = $status // $RADIUS::RLM_MODULE_UPDATED;
    @advanced = (); @filter_tests = ();
    return $radius->radius_filter('packetfence.authorize', acl_download($SERVER_ACL));
}

# authorize: matching rule → proxy to realm
my $reply = authorize({ 'control:Proxy-To-Realm' => 'ise.lab' });
is_deeply(\@filter_tests, ["packetfence.authorize $SERVER_ACL"], 'authorize: the filters are tested for a downloadable ACL of a RADIUS server');
is($reply->[0], $RADIUS::RLM_MODULE_UPDATED, 'authorize: the status of the matching filter is used');
is({ @{$reply}[1 .. $#$reply] }->{'control:Proxy-To-Realm'}, 'ise.lab', 'authorize: the answer of the matching filter is used');
is(scalar @advanced, 0, 'authorize: the switch module does not answer it');

$reply = authorize({ 'config:Proxy-To-Realm' => 'ise.lab' });
is($reply->[0], $RADIUS::RLM_MODULE_UPDATED, 'authorize: config:Proxy-To-Realm proxies too');

# authorize: a realm that is not proxied → reject (post-auth would send an empty Accept)
is(authorize({ 'control:Proxy-To-Realm' => 'LOCAL' })->[0], $RADIUS::RLM_MODULE_REJECT, 'authorize: Proxy-To-Realm = LOCAL is rejected');
is(authorize({ 'control:Proxy-To-Realm' => 'ACME' })->[0], $RADIUS::RLM_MODULE_REJECT, 'authorize: Proxy-To-Realm = an unknown realm is rejected');
is(authorize({ 'Reply-Message' => 'Request processed by PacketFence' })->[0], $RADIUS::RLM_MODULE_REJECT, 'authorize: a matching rule that does not proxy is rejected');
is(authorize({}, $RADIUS::RLM_MODULE_REJECT)->[0], $RADIUS::RLM_MODULE_REJECT, 'authorize: a matching rule that rejects rejects');

# authorize: no matching rule → reject (don't fall through to advancedAccess / crash)
$rule_to_return = undef;
@advanced = ();
$reply = $radius->radius_filter('packetfence.authorize', acl_download($SERVER_ACL));
is($reply->[0], $RADIUS::RLM_MODULE_REJECT, 'authorize: no matching rule rejects');
is(scalar @advanced, 0, 'authorize: no matching rule does not use the switch module');

# authorize: PF-named ACL goes to the switch module, filters not tested
$rule_to_return = { _rule => 'ProxyServerDownloadableACL' };
@advanced = (); @filter_tests = ();
$radius->radius_filter('packetfence.authorize', acl_download('guest-1a2b3c'));
is(scalar @filter_tests, 0, 'authorize: the filters are not tested for a downloadable ACL of PacketFence');
is_deeply(\@advanced, ['guest-1a2b3c'], 'authorize: the switch module answers it');

# pre-proxy: the filters are evaluated as for any request
$rule_to_return = { _rule => 'pre_proxy_rule' };
$answer_to_return = { 'Tmp-String-0' => 'x' };
$status_to_return = $RADIUS::RLM_MODULE_UPDATED;
@advanced = (); @filter_tests = ();
$reply = $radius->radius_filter('packetfence.pre-proxy', acl_download($SERVER_ACL));
is_deeply(\@filter_tests, ["packetfence.pre-proxy $SERVER_ACL"], 'pre-proxy: the filters are tested');
is($reply->[0], $RADIUS::RLM_MODULE_UPDATED, 'pre-proxy: the answer of the matching filter is used');
is(scalar @advanced, 0, 'pre-proxy: the switch module is not called');

# post-auth: the answer of the server is only sent when the request was proxied, whatever pf.conf says
{
    local $Config{radius_configuration}{filter_in_packetfence_authorize} = 'disabled';
    $reply = $radius->switch_access(acl_download($SERVER_ACL, 'PacketFence-Proxied-To' => '192.0.2.4'));
    is_deeply($reply, [ $RADIUS::RLM_MODULE_OK ], 'post-auth: the answer of the RADIUS server it was proxied to is sent as is');
}
{
    local $Config{radius_configuration}{filter_in_packetfence_authorize} = 'enabled';
    $reply = $radius->switch_access(acl_download($SERVER_ACL));
    is($reply->[0], $RADIUS::RLM_MODULE_REJECT, 'post-auth: a request answered locally is rejected, not an empty Accept');
}

# post-auth: PF-named ACL still goes to the switch module
@advanced = ();
$radius->switch_access(acl_download('guest-1a2b3c'));
is_deeply(\@advanced, ['guest-1a2b3c'], 'post-auth: the switch module answers a downloadable ACL of PacketFence');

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
