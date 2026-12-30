#!/usr/bin/perl

=head1 NAME

Config_AdminApiAuditLog

=head1 DESCRIPTION

unit test for Config_AdminApiAuditLog

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use pf::ConfigStore::Firewall_SSO;
use pf::ConfigStore::Source;
use pf::ConfigStore::Switch;
use pf::ConfigStore::SwitchGroup;
use Test::More tests => 99;
use Test::Mojo;
use JSON::MaybeXS;
use Utils;
use pf::dal::admin_api_audit_log;

my ($fh, $filename) = Utils::tempfileForConfigStore("pf::ConfigStore::Firewall_SSO");
my ($fh1, $filename1) = Utils::tempfileForConfigStore("pf::ConfigStore::Source");
my ($fh2, $filename2) = Utils::tempfileForConfigStore("pf::ConfigStore::Switch");
my ($fh3, $filename3) = Utils::tempfileForConfigStore("pf::ConfigStore::SwitchGroup");

#This test will running last
use Test::NoWarnings;
my $t = Test::Mojo->new('pf::UnifiedApi');
my $test_id = "test_id_$$";
my $test_username = "USERNAME_$$";
my $collection_base_url = '/api/v1/config/firewalls';
my $base_url = '/api/v1/config/firewall';
my $password = "password_$$";

test_password_masked_on_create(
    '/api/v1/config/firewalls',
     {
        id       => $test_id,
        password => $password,
        username => "bob",
        type     => "JSONRPC"
     },
     $test_username,
    'password',
    $password
);

test_password_masked_on_create(
    '/api/v1/config/sources',
     {
        id       => $test_id,
        password => $password,
        username => "bob",
        type     => "AD",
        host => '127.0.0.1',
        description => 'bob',
        encryption => 'none',
        basedn => 'bob',
        scope => 'base',
        usernameattribute => 'sAMAccountName',
     },
     "${test_username}_$$",
    'password',
    $password
);

my @switch_masked_fields = qw(
    radiusSecret cliPwd cliEnablePwd wsPwd
    SNMPCommunityRead SNMPCommunityWrite SNMPCommunityTrap
    SNMPAuthPasswordRead SNMPPrivPasswordRead
    SNMPAuthPasswordWrite SNMPPrivPasswordWrite
    SNMPAuthPasswordTrap SNMPPrivPasswordTrap
);

sub switch_payload {
    my ($tag) = @_;
    return { map { $_ => "${_}_${tag}_$$" } @switch_masked_fields };
}

{
    my $switch_id = "172.16." . ($$ % 250) . ".1";
    my $payload = switch_payload('create');
    test_fields_masked(
        post_ok => '/api/v1/config/switches',
        { %$payload, id => $switch_id, type => 'Cisco::Cisco_IOS_15_5', description => 'audit' },
        "switch_create_$$",
        $payload,
    );

    $payload = switch_payload('update');
    test_fields_masked(
        patch_ok => "/api/v1/config/switch/$switch_id",
        $payload,
        "switch_update_$$",
        $payload,
    );
}

{
    my $payload = switch_payload('group');
    test_fields_masked(
        post_ok => '/api/v1/config/switch_groups',
        { %$payload, id => "group_$$", type => 'Hostapd_template', description => 'audit' },
        "switch_group_create_$$",
        $payload,
    );
}

{
    my $payload = { psk => "psk_$$", password => "password_$$" };
    test_fields_masked(
        post_ok => '/api/v1/users',
        { %$payload, pid => "audit_user_$$" },
        "user_create_$$",
        $payload,
    );
}

sub test_password_masked_on_create {
    my ($path, $payload, $user, $pass_field, $password) = @_;
    test_fields_masked(post_ok => $path, $payload, $user, { $pass_field => $password });
}

sub test_fields_masked {
    my ($method, $path, $payload, $user, $fields) = @_;
    $t->$method(
        $path => { 'X-PacketFence-Username' => $user } =>
          json =>  $payload
    )->status_is($method eq 'post_ok' ? 201 : 200)->or(sub { diag($t->tx->res->body) });

    my ($status, $iter) = pf::dal::admin_api_audit_log->search(
        -where => {
            user_name => $user,
        },
        -limit => 1,
        order_by => '-created_at',
    );

    my $log = $iter->next;
    if (!defined ($log)) {
        BAIL_OUT("Cannot find log");
    }

    my $request = decode_json($log->{request});
    for my $f (sort keys %$fields) {
        ok(exists $request->{$f}, "$path: $f is in the audit log request");
        isnt($request->{$f}, $fields->{$f}, "$path: $f is masked");
    }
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
