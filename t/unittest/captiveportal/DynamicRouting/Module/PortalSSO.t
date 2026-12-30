#!/usr/bin/perl

=head1 NAME

PortalSSO

=head1 DESCRIPTION

unit test for the SponsorSSO and StatusSSO root modules and the pages they are for: where the token
can be sent, who gets one, and which browser, user and page it can be used for

=cut

use strict;
use warnings;
BEGIN {
    use lib qw(/usr/local/pf/t /usr/local/pf/html/captive-portal/lib);
    use setup_test_config;
}

use Test::More tests => 63;
use Test::MockModule;
use Test::NoWarnings;
use pf::config qw(%Config);
use pf::config::util;
use pf::authentication;
use pf::Authentication::constants;
use captiveportal::PacketFence::DynamicRouting::Module::RootSSO;
use captiveportal::PacketFence::DynamicRouting::Module::SponsorSSO;
use captiveportal::PacketFence::DynamicRouting::Module::StatusSSO;
use captiveportal::PacketFence::DynamicRouting::Module::Authentication;
use captiveportal::Base::Controller;

my $ROOT = 'captiveportal::PacketFence::DynamicRouting::Module::RootSSO';
my $SPONSOR = 'captiveportal::PacketFence::DynamicRouting::Module::SponsorSSO';
my $STATUS = 'captiveportal::PacketFence::DynamicRouting::Module::StatusSSO';

# see RootSSO.t
my $config_util = Test::MockModule->new('pf::config::util');
$config_util->mock('portal_hosts', sub { ('192.168.1.1', '10.0.0.13', 'pf.pfdemo.org') });
my $authentication = Test::MockModule->new('pf::authentication');
$authentication->mock('getAuthenticationSourcesByType', sub { [ { activation_domain => 'Guest.example.org:8443' }, {} ] });

# Callbacks
sub sponsor { $SPONSOR->is_valid_callback($_[0]) }
sub status { $STATUS->is_valid_callback($_[0]) }
my $link = '/activate/email/sponsor/abc123';
ok(sponsor("https://pf.pfdemo.org$link"), 'sponsor activation link');
ok(status('https://pf.pfdemo.org/status/login'), 'self-service login');
ok(!sponsor('https://pf.pfdemo.org/status/login'), 'the self-service login is not a callback of the sponsor SSO');
ok(!status("https://pf.pfdemo.org$link"), 'the sponsor activation link is not a callback of the self-service SSO');
ok(sponsor("https://guest.example.org$link"), 'activation domain of a sponsor source');
ok(!status('https://guest.example.org/status/login'), 'only for the sponsor SSO');
ok(!sponsor('https://pf.pfdemo.org/activate/email/guest/abc123'), 'guest activation link');
ok(!sponsor("https://pf.pfdemo.org$link/other"), 'path only starting like the activation link');
ok(!status('http://pf.pfdemo.org/status/login'), 'http is refused');
ok(!status('https://evil.example.com/status/login'), 'foreign host');
ok(!status('https://pf.pfdemo.org@evil.example.com/status/login'), 'valid host given as userinfo');
ok(!status('https://pf.pfdemo.org/admin/'), 'admin URL');
ok(!status('https://pf.pfdemo.org/status/login/other'), 'path only starting like /status/login');
ok(!status("https://pf.pfdemo.org/status/login%0a"), 'encoded newline after the path');
ok(!status('https://pf.pfdemo.org/status/login?a=b'), 'query');
ok(!status('https://pf.pfdemo.org/status/login#a'), 'fragment');
ok(!$ROOT->is_valid_callback('https://pf.pfdemo.org/status/login'), 'not a callback of the admin SSO');
{
    local $Config{status_login}{sso_allowed_callback_hosts} = 'portal.example.org';
    ok(status('https://portal.example.org/status/login'), 'host of status_login.sso_allowed_callback_hosts');
    ok(!sponsor("https://portal.example.org$link"), 'which is not allowed for the sponsor SSO');
    ok(!$ROOT->is_valid_callback('https://portal.example.org/admin/'), 'nor for the admin SSO');
}
{
    local $Config{admin_login}{sso_allowed_callback_hosts} = 'admin.example.org';
    ok(!status('https://admin.example.org/status/login'), 'the hosts of the admin SSO are not allowed');
}

# Sources
# Without the constructor, which needs the settings of each type
sub source {
    my ($type) = @_;
    my $class = "pf::Authentication::Source::${type}Source";
    return bless { id => "test_$type", map { $_ => $class->meta->find_attribute_by_name($_)->default } qw(type class) }, $class;
}
for my $type (qw(LDAP AD SQL SAML Google OpenID)) {
    ok($STATUS->is_trusted_source(source($type)), "$type source is trusted");
}
for my $type (qw(Null Email SMS SponsorEmail Kickbox Potd Paypal Blackhole)) {
    ok(!$STATUS->is_trusted_source(source($type)), "$type source is not trusted");
}
ok(!$STATUS->is_trusted_source(undef), 'no source is not trusted');

# Tokens
{
    package test_cache;
    sub new { bless { data => {} }, shift }
    sub set { $_[0]{data}{$_[1]} = {%{$_[2]}} }
    sub get { $_[0]{data}{$_[1]} }
    sub remove { delete $_[0]{data}{$_[1]} }

    package test_app;
    sub session { $_[0]{session} }
    sub flash { $_[0]{flash} }
    sub isRootSSO { 1 }
    sub isPortalSSO { $_[0]{portal} }
    sub isSponsorSSO { $_[0]{sponsor} }

    package test_sponsor;
    our @ISA = ($SPONSOR);
    sub app { $_[0]{app} }
    sub cache { $_[0]{cache} }
    sub username { 'sponsor' }
    sub new_node_info { $_[0]{info} }

    package test_auth;
    our @ISA = ('captiveportal::PacketFence::DynamicRouting::Module::Authentication');
    sub app { $_[0]{app} }
    sub new_node_info { $_[0]{info} }
    sub actions { {} }
    sub session { $_[0]{session} //= {} }

    package test_log;
    sub AUTOLOAD { }

    package test_context;
    sub user_session { $_[0]{user_session} }
    sub log { bless {}, 'test_log' }
    sub error { push @{$_[0]{error}}, $_[1] if @_ > 1; $_[0]{error} }
    sub renew_browser_session_id { $_[0]{renewed}++ }

    package test_controller;
    our @ISA = ('captiveportal::Base::Controller');
    sub ssoCache { $_[0]{cache}{$_[1]} }
}

my $cache = test_cache->new;
sub token {
    my ($source, $state) = @_;
    my $module = bless {
        cache => $cache,
        info  => { pid => 'sponsor', mark_as_sponsor => 1 },
        app   => bless({ session => { source => $source, sso_state => $state } }, 'test_app'),
    }, 'test_sponsor';
    return $module->execute_actions ? $module->{root_session_token} : undef;
}
sub context { bless { user_session => {@_}, error => [] }, 'test_context' }
my $controller = bless { cache => { sponsor => $cache, status => test_cache->new } }, 'test_controller';

ok(!defined(token(source('Null'), 'state')), 'no token with an untrusted source');

my $token = token(source('SAML'), 'state1');
ok(defined($token), 'a user without an access level gets a token');
my $c = context(sso_state => 'state1', extra => 'old');
ok(!$controller->loginFromSsoToken(context(sso_state => 'state1'), 'status', $token), 'a sponsor token is refused on the self-service page');
ok($controller->loginFromSsoToken($c, 'sponsor', $token), 'the token logs in the browser that requested it');
is($c->user_session->{username}, 'sponsor', 'as the user of the token');
is($c->user_session->{source_id}, 'test_SAML', 'with its source');
is($c->{renewed}, 1, 'the browser session ID is renewed');
ok(!exists $c->user_session->{extra}, 'the data of the previous login is removed');
ok(!$controller->loginFromSsoToken(context(sso_state => 'state1'), 'sponsor', $token), 'a token can only be used once');

$c = context(sso_state => 'state2');
ok(!$controller->loginFromSsoToken($c, 'sponsor', token(source('SAML'), 'state1')), 'the token of another browser is refused');
ok(!defined($c->user_session->{username}), 'and nobody is logged in');
ok(!$controller->loginFromSsoToken(context(), 'sponsor', token(source('SAML'), undef)), 'a token without a state is refused');

# The rights of the single sign-on only apply to its user
is_deeply($controller->ssoLoginInfo(context(username => 'a', sso_login => { pid => 'a', mark_as_sponsor => 1 })), { pid => 'a', mark_as_sponsor => 1 }, 'rights of the logged in user');
$c = context(username => 'b', sso_login => { pid => 'a', mark_as_sponsor => 1 });
ok(!defined($controller->ssoLoginInfo($c)) && !exists $c->user_session->{sso_login}, 'rights of another user are dropped');

# A login only counts for the pages accepting it
sub logged_in { my ($page, %session) = @_; $controller->loggedInFor(context(%session), $page) }
sub sso { my ($page) = @_; (username => 'a', sso_login => { pid => 'a', page => $page }) }
ok(!logged_in('sponsor'), 'not logged in');
ok(logged_in('sponsor', sso('sponsor')), 'sponsor single sign-on on the sponsor page');
ok(!logged_in('sponsor', sso('status')), 'self-service single sign-on on the sponsor page');
ok(logged_in('sponsor', username => 'a'), 'username/password login without single sign-on');
{
    local $Config{sponsor_login} = { sso_status => 'enabled', allow_username_password => 'enabled' };
    ok(logged_in('sponsor', username => 'a'), 'username/password login when it is allowed');
    $Config{sponsor_login}{allow_username_password} = 'disabled';
    ok(!logged_in('sponsor', username => 'a'), 'username/password login when it is not');
    ok(!$controller->ssoPasswordLoginAllowed('sponsor'), 'no password form on the sponsor page');
    ok($controller->ssoPasswordLoginAllowed('status'), 'which does not change the self-service page');
}

# The sponsor rights are only evaluated for the sponsor SSO
{
    my @done;
    no warnings 'redefine';
    local *captiveportal::PacketFence::DynamicRouting::Module::Authentication::execute_sponsor_actions = sub { push @done, 1 };
    for my $sponsor (0, 1) {
        @done = ();
        (bless { app => bless({ portal => 1, sponsor => $sponsor, session => {}, flash => {} }, 'test_app'), info => {} }, 'test_auth')->execute_actions;
        is(scalar(@done), $sponsor, $sponsor ? 'evaluated for the sponsor SSO' : 'not evaluated for the self-service SSO');
    }
}

# An admin access level is only enough for the admin SSO
sub allowed { my ($portal) = @_; (bless { app => bless({ portal => $portal }, 'test_app'), info => { access_level => 'ALL' } }, 'test_auth')->actions_allow_registration }
ok(allowed(0), 'an access level is enough for the admin SSO');
ok(!allowed(1), 'an access level is not enough for the portal SSO');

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

