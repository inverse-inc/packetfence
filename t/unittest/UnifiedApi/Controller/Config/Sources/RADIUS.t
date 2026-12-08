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

use Test::More tests => 36;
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
# tunnels of that connector, the one the pfconfig resource gives it: by network
# for an IP (test_networks has 12.36.24.0/24), by DNS domain for a name
# (pf::connector::dns_domain), with no DNS lookup. A host of no connector, or a
# lookup that dies, must not fail the save.
my %domain_connector = (
    'radius.connector.example' => 'test_networks',
);
my (@reprovisioned, @resolve_calls);
my $dns_domain_mock = Test::MockModule->new('pf::connector::dns_domain');
$dns_domain_mock->mock('connector_of_name', sub {
    my ($name) = @_;
    die "domain lookup exploded\n" if $name eq 'radius.dies.example';
    return $domain_connector{$name};
});
my $factory_mock = Test::MockModule->new('pf::factory::connector');
$factory_mock->mock('resolve', sub { push @resolve_calls, $_[1]; return undef });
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
is_deeply(\@reprovisioned, ['test_networks'], 'a hostname under a connector domain reprovisions that connector');

@reprovisioned = ();
$t->post_ok(
    $collection_base_url => json => {
        id   => 'RADIUS_CONNECTOR_IP',
        %connector_options,
        host => '12.36.24.10',
    }
)->status_is(201);
is_deeply(\@reprovisioned, ['test_networks'], 'an IP in a connector network reprovisions that connector');

@reprovisioned = ();
$t->post_ok(
    $collection_base_url => json => {
        id   => 'RADIUS_CONNECTOR_UNRESOLVED',
        %connector_options,
        host => 'radius.unresolved.example',
    }
)->status_is(201);
is_deeply(\@reprovisioned, [], 'a hostname of no connector domain reprovisions nothing and does not fail the save');

@reprovisioned = ();
$t->patch_ok(
    "/api/v1/config/source/RADIUS_CONNECTOR_UNRESOLVED" => json => {
        description => 'still unresolved',
    }
)->status_is(200);
is_deeply(\@reprovisioned, [], 'updating a source with a hostname of no connector domain does not fail the save');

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

@reprovisioned = ();
$t->delete_ok("/api/v1/config/source/RADIUS_CONNECTOR_HOSTNAME")->status_is(200);
is_deeply(\@reprovisioned, ['test_networks'], 'removing the source closes the tunnel on its connector');

is_deeply(\@resolve_calls, [], 'no save resolved a host through DNS');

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

