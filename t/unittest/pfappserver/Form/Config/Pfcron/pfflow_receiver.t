#!/usr/bin/perl

=head1 NAME

pfflow_receiver

=head1 DESCRIPTION

unit test for the listen addresses of pfappserver::Form::Config::Pfcron::pfflow_receiver
(sflow_listen, netflow_listen)

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

our @CASES;

BEGIN {
    @CASES = (
        [ '', 0, 'empty: the receiver is disabled' ],
        [ '0.0.0.0:6344', 0, 'an IPv4 address and a port' ],
        [ '0.0.0.0:6344, 172.16.100.10:6345', 0, 'a list' ],
        [ '[::]:6344', 0, 'a bracketed IPv6 address and a port' ],
        [ '6344', 1, 'a port without an address' ],
        [ 'collector.example.com:6344', 1, 'a host name' ],
        [ '0.0.0.0:0', 1, 'port 0' ],
        [ '0.0.0.0:70000', 1, 'a port out of range' ],
        [ '300.0.0.1:6344', 1, 'an invalid IPv4 address' ],
        [ '0.0.0.0:6344, bogus', 1, 'one invalid entry of a list' ],
    );
}

use Test::More tests => 1 + 2 * scalar(@CASES) + 6;
use Test::MockModule;

#This test will running last
use Test::NoWarnings;
use pfappserver::Form::Config::Pfcron::pfflow_receiver;

for my $case (@CASES) {
    my ($value, $invalid, $msg) = @$case;
    for my $field_name (qw(sflow_listen netflow_listen)) {
        my $form = pfappserver::Form::Config::Pfcron::pfflow_receiver->new(id => "pfflow_receiver");
        $form->process(params => { id => "pfflow_receiver", type => "pfflow_receiver", $field_name => $value }, posted => 1);
        my $field = $form->field($field_name);
        is(scalar($field->has_errors) ? 1 : 0, $invalid, "$field_name: $msg")
            or diag(join(", ", $field->all_errors));
    }
}

# The ports of the Fingerbank collector: free when it doesn't run (no API key)
# outside a cluster, refused when it runs, or in a cluster (pfudpproxy)
my $fingerbank = Test::MockModule->new('fingerbank::Config');
my %services = %{ $pf::config::Config{services} };
local $pf::config::Config{services} = { %services, 'fingerbank-collector' => 'enabled' };
for my $scenario (
    [ 0, 0, 0, 'no Fingerbank API key: the collector does not run' ],
    [ 1, 0, 1, 'the collector runs' ],
    [ 0, 1, 1, 'in a cluster' ],
) {
    my ($key, $cluster, $invalid, $msg) = @$scenario;
    $fingerbank->mock('is_api_key_configured', sub { $key });
    local $pf::cluster::cluster_enabled = $cluster;
    for my $field_name (qw(sflow_listen netflow_listen)) {
        my $port = $field_name eq 'sflow_listen' ? 6343 : 2055;
        my $form = pfappserver::Form::Config::Pfcron::pfflow_receiver->new(id => "pfflow_receiver");
        $form->process(params => { id => "pfflow_receiver", type => "pfflow_receiver", $field_name => "0.0.0.0:$port" }, posted => 1);
        my $field = $form->field($field_name);
        is(scalar($field->has_errors) ? 1 : 0, $invalid, "$field_name 0.0.0.0:$port: $msg")
            or diag(join(", ", $field->all_errors));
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
