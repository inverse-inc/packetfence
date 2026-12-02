#!/usr/bin/perl

=head1 NAME

iptables_pfcron

=head1 DESCRIPTION

unit test for pf::iptables::pfflow_listen_ports: the UDP ports pfcron opens for
PacketFence's flow receiver (sflow_listen, netflow_listen of the pfflow_receiver task)

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 7;
use Test::NoWarnings;

use pf::iptables;

is_deeply([pf::iptables::pfflow_listen_ports(undef)], [], 'no pfflow_receiver task: no port');
is_deeply([pf::iptables::pfflow_listen_ports({ status => 'disabled', sflow_listen => ['0.0.0.0:6344'] })], [],
    'pfflow_receiver disabled: no port');
is_deeply([pf::iptables::pfflow_listen_ports({ status => 'enabled', sflow_listen => [], netflow_listen => [] })], [],
    'no listen address: no port');
is_deeply(
    [pf::iptables::pfflow_listen_ports({ status => 'enabled', sflow_listen => ['0.0.0.0:6344', '[::]:6344'], netflow_listen => ['172.16.100.10:2056'] })],
    [2056, 6344],
    'the ports of both settings, once each, IPv6 included'
);
is_deeply(
    [pf::iptables::pfflow_listen_ports({ status => 'enabled', sflow_listen => '0.0.0.0:6344, 10.0.0.1:6345' })],
    [6344, 6345],
    'a comma-separated string (not split by pfconfig)'
);
is_deeply(
    [pf::iptables::pfflow_listen_ports({ status => 'enabled', sflow_listen => ['0.0.0.0:0', 'bogus', '0.0.0.0:70000'] })],
    [],
    'invalid ports are ignored'
);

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
