#!/usr/bin/perl

=head1 NAME

client_ip

=head1 DESCRIPTION

IP address of the client of the captive portal, and the haproxy-portal rules
for the forwarding headers

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 39;
use Test::NoWarnings;

use pf::web::client_ip;
use pf::services::manager::haproxy_portal;
use pfconfig::namespaces::config::Pf;

my $trusted = pf::web::client_ip::build_trusted(qw(127.0.0.1 ::1 100.64.0.1 192.0.2.10 192.0.2.11 198.51.100.0/24 2001:db8:1::/48));
sub client_ip { pf::web::client_ip::client_ip(@_[0, 1], $trusted) }

is(client_ip('100.64.0.1', '10.0.0.5'), '10.0.0.5', 'local proxy: the forwarded address');
is(client_ip('127.0.0.1', '10.0.0.5'), '10.0.0.5', 'loopback proxy: the forwarded address');
is(client_ip('100.64.0.1', '10.0.0.99, 10.0.0.5'), '10.0.0.5', 'the right-most forwarded address');
is(client_ip('100.64.0.1', '10.0.0.99,10.0.0.5'), '10.0.0.5', 'the right-most forwarded address (no space)');
is(client_ip('100.64.0.1', '10.0.0.5, 192.0.2.10'), '10.0.0.5', 'the load balancer address is skipped');
is(client_ip('100.64.0.1', '10.0.0.5, 192.0.2.11, 192.0.2.10'), '10.0.0.5', 'the load balancers addresses are skipped');
is(client_ip('100.64.0.1', undef), '100.64.0.1', 'local proxy without header: the peer');
is(client_ip('100.64.0.1', '127.0.0.1'), '100.64.0.1', 'local proxy with trusted addresses only: the peer');
is(client_ip('10.0.0.7', '10.0.0.5'), '10.0.0.7', 'other peer: the header is ignored');
is(client_ip('10.0.0.7', '127.0.0.1'), '10.0.0.7', 'other peer: a loopback header is ignored');
is(client_ip('::1', '2001:db8::5'), '2001:db8::5', 'IPv6 loopback proxy');

# Networks of load balancers
is(client_ip('198.51.100.5', '10.0.0.5'), '10.0.0.5', 'peer in a network of load balancers: the forwarded address');
is(client_ip('198.51.100.5', '10.0.0.5, 198.51.100.9'), '10.0.0.5', 'the addresses of the network are skipped');
is(client_ip('198.51.101.5', '10.0.0.5'), '198.51.101.5', 'peer outside the network: the header is ignored');
is(client_ip('2001:db8:1::7', '2001:db8::5, 2001:db8:1::9'), '2001:db8::5', 'IPv6 network of load balancers');
is(client_ip('2001:db8:2::7', '2001:db8::5'), '2001:db8:2::7', 'IPv6 peer outside the network');
is(client_ip('198.51.100.5', '198.51.100.9'), '198.51.100.5', 'only addresses of the network: the peer');
{
    # a value of the header that isn't an IP address is never resolved as a host name
    no warnings qw(redefine once);
    my $resolved = 0;
    my $new = NetAddr::IP->can('new');
    local *NetAddr::IP::new = sub { $resolved++ if $_[1] !~ /\A[0-9A-Fa-f:.\/]+\z/; $new->(@_) };
    is(client_ip('198.51.100.5', 'localhost'), 'localhost', 'a host name in the header is not a trusted proxy');
    is($resolved, 0, 'and it is not given to NetAddr::IP');
}

{
    my $built = pf::web::client_ip::build_trusted('192.0.2.10', ' 198.51.100.0/24 ', '', undef, 'lb.example.org', 'lb.example.org/24', '192.0.2.0/99');
    is_deeply([sort keys %{ $built->{ips} }], ['192.0.2.10'], 'build_trusted: the IP addresses');
    is(scalar @{ $built->{networks} }, 1, 'build_trusted: the networks, invalid entries ignored');
}

ok(pf::web::client_ip::is_internal_preview('100.64.0.1', '127.0.0.1', $trusted), 'preview from the local proxy');
ok(!pf::web::client_ip::is_internal_preview('10.0.0.7', '127.0.0.1', $trusted), 'no preview from another peer');
ok(!pf::web::client_ip::is_internal_preview('100.64.0.1', '127.0.0.10', $trusted), 'no preview for another address');
ok(!pf::web::client_ip::is_internal_preview('100.64.0.1', '10.0.0.5, 127.0.0.1', $trusted), 'no preview for a list');
ok(!pf::web::client_ip::is_internal_preview('100.64.0.1', undef, $trusted), 'no preview without the header');

my $default_trusted = pf::web::client_ip::trusted_proxies();
ok(
    (scalar grep { $default_trusted->{ips}{$_} } qw(127.0.0.1 ::1 100.64.0.1)) == 3,
    'the local addresses are trusted proxies'
);

is(
    pf::services::manager::haproxy_portal::forwarded_headers_rules(''),
    "        http-request del-header X-Forwarded-For-Packetfence\n        http-request del-header X-Forwarded-For",
    'without load balancers, both headers are removed'
);

is(
    pf::services::manager::haproxy_portal::forwarded_headers_rules('192.0.2.10, 192.0.2.11'),
    "        http-request del-header X-Forwarded-For-Packetfence\n        http-request del-header X-Forwarded-For unless { src 192.0.2.10 192.0.2.11 }",
    'with load balancers, their X-Forwarded-For header is kept'
);

is(
    pf::services::manager::haproxy_portal::forwarded_headers_rules('192.0.2.10,198.51.100.0/24, 2001:db8:1::/48'),
    "        http-request del-header X-Forwarded-For-Packetfence\n        http-request del-header X-Forwarded-For unless { src 192.0.2.10 198.51.100.0/24 2001:db8:1::/48 }",
    'with networks of load balancers'
);

# The load balancers of the environment are added to the configured ones
{
    my $merge = \&pfconfig::namespaces::config::Pf::merge_loadbalancers_ip;
    is($merge->('192.0.2.10', '10.2.0.0/16'), '192.0.2.10,10.2.0.0/16', 'environment added to the configured load balancers');
    is($merge->('192.0.2.10, 10.2.0.0/16', '10.2.0.0/16'), '192.0.2.10,10.2.0.0/16', 'no duplicate');
    is($merge->('', '10.2.0.0/16, 10.3.0.0/16'), '10.2.0.0/16,10.3.0.0/16', 'environment only');
    is($merge->(undef, undef), '', 'nothing configured');
    is($merge->('192.0.2.10', undef), '192.0.2.10', 'configuration only');
}

# haproxy refuses to start with an entry that isn't an IP address or a network
is(
    pf::services::manager::haproxy_portal::forwarded_headers_rules('192.0.2.10, 10.2.0.0/33, 192.0.2.300, lb.example.org, 2001:db8:1::/129, 198.51.100.0/24'),
    "        http-request del-header X-Forwarded-For-Packetfence\n        http-request del-header X-Forwarded-For unless { src 192.0.2.10 198.51.100.0/24 }",
    'malformed load balancers are left out of the rule'
);

is(
    pf::services::manager::haproxy_portal::forwarded_headers_rules('10.2.0.0/33, lb.example.org'),
    "        http-request del-header X-Forwarded-For-Packetfence\n        http-request del-header X-Forwarded-For",
    'only malformed load balancers: both headers are removed'
);

is(
    pf::services::manager::haproxy_portal::forwarded_headers_rules(undef),
    "        http-request del-header X-Forwarded-For-Packetfence\n        http-request del-header X-Forwarded-For",
    'undefined load balancers'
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
