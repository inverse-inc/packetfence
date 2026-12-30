#!/usr/bin/perl

=head1 NAME

SelfRegSSO

=head1 DESCRIPTION

unit test for captiveportal::PacketFence::DynamicRouting::Module::SelfRegSSO: where the token
can be sent, who gets one, and which browser and user it can be used for

=cut

use strict;
use warnings;
BEGIN {
    use lib qw(/usr/local/pf/t /usr/local/pf/html/captive-portal/lib);
    use setup_test_config;
}

use Test::More tests => 47;
use Test::MockModule;
use Test::NoWarnings;
use pf::config qw(%Config);
use pf::config::util;
use pf::authentication;
use pf::Authentication::constants;
use captiveportal::PacketFence::DynamicRouting::Module::RootSSO;
use captiveportal::PacketFence::DynamicRouting::Module::SelfRegSSO;
use captiveportal::PacketFence::DynamicRouting::Module::Authentication;
use captiveportal::Base::Controller;

my $ROOT = 'captiveportal::PacketFence::DynamicRouting::Module::RootSSO';
my $SELF = 'captiveportal::PacketFence::DynamicRouting::Module::SelfRegSSO';

# see RootSSO.t
my $config_util = Test::MockModule->new('pf::config::util');
$config_util->mock('portal_hosts', sub { ('192.168.1.1', '10.0.0.13', 'pf.pfdemo.org') });
my $authentication = Test::MockModule->new('pf::authentication');
$authentication->mock('getAuthenticationSourcesByType', sub { [ { activation_domain => 'Guest.example.org:8443' }, {} ] });

# Callbacks
sub valid { $SELF->is_valid_callback($_[0]) }
ok(valid('https://pf.pfdemo.org/activate/email/sponsor/abc123'), 'sponsor activation link');
ok(valid('https://pf.pfdemo.org/status/login'), 'self-service login');
ok(valid('https://guest.example.org/activate/email/sponsor/abc123'), 'activation domain of a sponsor source');
ok(!valid('http://pf.pfdemo.org/status/login'), 'http is refused');
ok(!valid('https://evil.example.com/status/login'), 'foreign host');
ok(!valid('https://pf.pfdemo.org@evil.example.com/status/login'), 'valid host given as userinfo');
ok(!valid('https://pf.pfdemo.org/admin/'), 'admin URL');
ok(!valid('https://pf.pfdemo.org/status/login/other'), 'path only starting like /status/login');
ok(!valid("https://pf.pfdemo.org/status/login%0a"), 'encoded newline after the path');
ok(!valid('https://pf.pfdemo.org/activate/email/guest/abc123'), 'guest activation link');
ok(!valid('https://pf.pfdemo.org/status/login?a=b'), 'query');
ok(!valid('https://pf.pfdemo.org/status/login#a'), 'fragment');
ok(!$ROOT->is_valid_callback('https://pf.pfdemo.org/status/login'), 'not a callback of the admin SSO');
{
    local $Config{self_reg_login}{sso_allowed_callback_hosts} = 'portal.example.org';
    ok(valid('https://portal.example.org/status/login'), 'host of self_reg_login.sso_allowed_callback_hosts');
    ok(!$ROOT->is_valid_callback('https://portal.example.org/admin/'), 'which is not allowed for the admin SSO');
}
{
    local $Config{admin_login}{sso_allowed_callback_hosts} = 'admin.example.org';
    ok(!valid('https://admin.example.org/status/login'), 'the hosts of the admin SSO are not allowed');
}

# Sources
# Without the constructor, which needs the settings of each type
sub source {
    my ($type) = @_;
    my $class = "pf::Authentication::Source::${type}Source";
    return bless { id => "test_$type", map { $_ => $class->meta->find_attribute_by_name($_)->default } qw(type class) }, $class;
}
for my $type (qw(LDAP AD SQL SAML Google OpenID)) {
    ok($SELF->is_trusted_source(source($type)), "$type source is trusted");
}
for my $type (qw(Null Email SMS SponsorEmail Kickbox Potd Paypal Blackhole)) {
    ok(!$SELF->is_trusted_source(source($type)), "$type source is not trusted");
}
ok(!$SELF->is_trusted_source(undef), 'no source is not trusted');

# Tokens
{
    package test_cache;
    sub new { bless { data => {} }, shift }
    sub set { $_[0]{data}{$_[1]} = {%{$_[2]}} }
    sub get { $_[0]{data}{$_[1]} }
    sub remove { delete $_[0]{data}{$_[1]} }

    package test_app;
    sub session { $_[0]{session} }
    sub isRootSSO { 1 }
    sub isSelfRegSSO { $_[0]{self_reg} }

    package test_self_reg;
    our @ISA = ($SELF);
    sub app { $_[0]{app} }
    sub cache { $_[0]{cache} }
    sub username { 'sponsor' }
    sub new_node_info { $_[0]{info} }

    package test_auth;
    our @ISA = ('captiveportal::PacketFence::DynamicRouting::Module::Authentication');
    sub app { $_[0]{app} }
    sub new_node_info { $_[0]{info} }
    sub actions { {} }

    package test_log;
    sub AUTOLOAD { }

    package test_context;
    sub user_session { $_[0]{user_session} }
    sub log { bless {}, 'test_log' }
    sub error { push @{$_[0]{error}}, $_[1] if @_ > 1; $_[0]{error} }
    sub renew_browser_session_id { $_[0]{renewed}++ }

    package test_controller;
    our @ISA = ('captiveportal::Base::Controller');
    sub ssoCache { $_[0]{cache} }
}

my $cache = test_cache->new;
sub token {
    my ($source, $state) = @_;
    my $module = bless {
        cache => $cache,
        info  => { pid => 'sponsor', mark_as_sponsor => 1 },
        app   => bless({ session => { source => $source, sso_state => $state } }, 'test_app'),
    }, 'test_self_reg';
    return $module->execute_actions ? $module->{root_session_token} : undef;
}
sub context { bless { user_session => {@_}, error => [] }, 'test_context' }
my $controller = bless { cache => $cache }, 'test_controller';

ok(!defined(token(source('Null'), 'state')), 'no token with an untrusted source');

my $token = token(source('SAML'), 'state1');
ok(defined($token), 'a user without an access level gets a token');
my $c = context(sso_state => 'state1', extra => 'old');
ok($controller->loginFromSsoToken($c, $token), 'the token logs in the browser that requested it');
is($c->user_session->{username}, 'sponsor', 'as the user of the token');
is($c->user_session->{source_id}, 'test_SAML', 'with its source');
is($c->{renewed}, 1, 'the browser session ID is renewed');
ok(!exists $c->user_session->{extra}, 'the data of the previous login is removed');
ok(!$controller->loginFromSsoToken(context(sso_state => 'state1'), $token), 'a token can only be used once');

$c = context(sso_state => 'state2');
ok(!$controller->loginFromSsoToken($c, token(source('SAML'), 'state1')), 'the token of another browser is refused');
ok(!defined($c->user_session->{username}), 'and nobody is logged in');
ok(!$controller->loginFromSsoToken(context(), token(source('SAML'), undef)), 'a token without a state is refused');

# The rights of the single sign-on only apply to its user
is_deeply($controller->ssoLoginInfo(context(username => 'a', sso_login => { pid => 'a', mark_as_sponsor => 1 })), { pid => 'a', mark_as_sponsor => 1 }, 'rights of the logged in user');
$c = context(username => 'b', sso_login => { pid => 'a', mark_as_sponsor => 1 });
ok(!defined($controller->ssoLoginInfo($c)) && !exists $c->user_session->{sso_login}, 'rights of another user are dropped');

# An admin access level is only enough for the admin SSO
sub allowed { my ($self_reg) = @_; (bless { app => bless({ self_reg => $self_reg }, 'test_app'), info => { access_level => 'ALL' } }, 'test_auth')->actions_allow_registration }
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

