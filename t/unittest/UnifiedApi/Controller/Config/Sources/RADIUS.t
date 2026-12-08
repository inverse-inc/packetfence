#!/usr/bin/perl

=head1 NAME

RADIUS

=head1 DESCRIPTION

unit test for RADIUS

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);

    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 35;
use Test::Mojo;
use Utils;
use Test::MockModule;

#This test will running last
use Test::NoWarnings;
use pf::ConfigStore::Source;

my ( $fh, $filename ) = Utils::tempfileForConfigStore("pf::ConfigStore::Source");

my $t = Test::Mojo->new('pf::UnifiedApi');

my $collection_base_url = '/api/v1/config/sources';

my %options = (
    type        => 'RADIUS',
    port        => 1812,
    host        => '1.2.3.4',
    timeout     => 1000,
    description => 'Blag balh',
    secret      => 'bob',
);

$t->post_ok(
    $collection_base_url => json => {
        id               => 'RADIUS_CONNECT_THROUGH_TEST2',
        pfconnector_port => 30000,
        %options,
    }
)->status_is(422)->json_is(
    {
        status => 422,
        errors => [
            {
                field   => 'pfconnector_port',
                message => 'Port should be unique',
            }
        ],
        message => 'Unable to validate',
    }
);
$t->post_ok(
    $collection_base_url => json => {
        id               => 'RADIUS_CONNECT_THROUGH_TEST2',
        pfconnector_port => 30001,
        %options,
    }
)->status_is(422)->json_is(
    {
        status => 422,
        errors => [
            {
                field   => 'pfconnector_port',
                message => 'Port should be unique',
            }
        ],
        message => 'Unable to validate',
    }
);

$t->post_ok(
    $collection_base_url => json => {
        id               => 'RADIUS_CONNECT_THROUGH_TEST2',
        pfconnector_port => 30002,
        %options,
    }
)->status_is(201);

$t->post_ok(
    $collection_base_url => json => {
        id               => 'RADIUS_CONNECT_THROUGH_TEST3',
        pfconnector_port => 29999,
        %options,
    }
)->status_is(422)->json_is(
    {
        status => 422,
        errors => [
            {
                field   => 'pfconnector_port',
                message => 'Value must be between 30000 and 30999',
            }
        ],
        message => 'Unable to validate',
    }
);

# Saving a RADIUS source with its own port must not conflict with itself
$t->patch_ok(
    "/api/v1/config/source/RADIUS_CONNECT_THROUGH_TEST" => json => {
        pfconnector_port => 30000,
    }
)->status_is(200);

# Port of a DNS server with the same id as the RADIUS source
$t->post_ok(
    $collection_base_url => json => {
        id               => 'TEST',
        pfconnector_port => 30001,
        %options,
    }
)->status_is(422)->json_is(
    {
        status => 422,
        errors => [
            {
                field   => 'pfconnector_port',
                message => 'Port should be unique',
            }
        ],
        message => 'Unable to validate',
    }
);

# Saving a RADIUS source reached through a connector reprovisions the static
# tunnels of that connector (test_networks has 12.36.24.0/24). The host may be
# a hostname: it is resolved through pfdns-connector like at authentication
# time, and a host that cannot be resolved must not fail the save.
my %resolved = (
    'radius.connector.example' => '12.36.24.10',
);
my (@reprovisioned, @resolve_calls);
my $factory_mock = Test::MockModule->new('pf::factory::connector');
$factory_mock->mock('resolve', sub {
    my ($class, $host) = @_;
    push @resolve_calls, $host;
    die "resolver exploded\n" if $host eq 'radius.dies.example';
    return $host =~ /^\d+\.\d+\.\d+\.\d+$/ ? $host : $resolved{$host};
});
my $connector_mock = Test::MockModule->new('pf::connector');
$connector_mock->mock('reprovision_static', sub { push @reprovisioned, $_[0]->id; return });

my %connector_options = (%options, use_connector => '1');

@reprovisioned = ();
$t->post_ok(
    $collection_base_url => json => {
        id   => 'RADIUS_CONNECTOR_HOSTNAME',
        %connector_options,
        host => 'radius.connector.example',
    }
)->status_is(201);
is_deeply(\@reprovisioned, ['test_networks'], 'a hostname resolved into a connector network reprovisions that connector');

@reprovisioned = ();
$t->post_ok(
    $collection_base_url => json => {
        id   => 'RADIUS_CONNECTOR_UNRESOLVED',
        %connector_options,
        host => 'radius.unresolved.example',
    }
)->status_is(201);
is_deeply(\@reprovisioned, [], 'a hostname that cannot be resolved does not fail the save');

@reprovisioned = ();
$t->patch_ok(
    "/api/v1/config/source/RADIUS_CONNECTOR_UNRESOLVED" => json => {
        description => 'still unresolved',
    }
)->status_is(200);
is_deeply(\@reprovisioned, [], 'updating a source whose hostname cannot be resolved does not fail the save');

# A lookup that dies is logged and skipped, the save still succeeds
@reprovisioned = ();
$t->post_ok(
    $collection_base_url => json => {
        id   => 'RADIUS_CONNECTOR_DIES',
        %connector_options,
        host => 'radius.dies.example',
    }
)->status_is(201);
is_deeply(\@reprovisioned, [], 'a lookup that dies does not fail the save');

# Without a remote connector there is nothing to reprovision: no DNS lookup
# (Test::MockModule->new returns the same object for an already mocked package,
# so unmock explicitly rather than relying on scope)
$factory_mock->mock('has_remote_connectors', sub { 0 });
@resolve_calls = ();
$t->post_ok(
    $collection_base_url => json => {
        id   => 'RADIUS_CONNECTOR_NO_REMOTE',
        %connector_options,
        host => 'radius.connector.example',
    }
)->status_is(201);
is_deeply(\@resolve_calls, [], 'no remote connector: the host is not resolved');
$factory_mock->unmock('has_remote_connectors');

@reprovisioned = ();
$t->delete_ok("/api/v1/config/source/RADIUS_CONNECTOR_HOSTNAME")->status_is(200);
is_deeply(\@reprovisioned, ['test_networks'], 'removing the source closes the tunnel on its connector');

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

