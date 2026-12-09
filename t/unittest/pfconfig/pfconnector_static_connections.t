#!/usr/bin/perl

=head1 NAME

pfconnector_static_connections

=head1 DESCRIPTION

The connector of the static tunnel of a RADIUS source: an IP is matched
against the networks of the connectors, a name goes through the connector of
its DNS domain, and a host that is neither never fails the build.

=cut

use strict;
use warnings;
BEGIN {
    use lib qw(/usr/local/pf/t /usr/local/pf/lib);
    use test_paths;
}

use Test::More tests => 16;
use Test::NoWarnings;

use pfconfig::namespaces::resource::pfconnector_static_connections;

my %caches = (
    'config::Connector' => {
        site_a => { networks => ['10.10.0.0/16'] },
        site_b => { networks => ['10.20.0.0/16'] },
        local_connector => { networks => [] },
    },
    'resource::connectors_ordered' => [qw(site_a site_b local_connector)],
    'config::DnsConnectors' => {
        dns_a => { ip => '10.10.0.53', port => 53, pfconnector_port => 30001, domains => 'corp.example' },
        dns_b => { ip => '10.20.0.53', port => 53, pfconnector_port => 30002, domains => 'lab.corp.example,other.example' },
    },
    'config::DomainsConnectors' => {
        'corp.example'     => { connector => 'site_a' },
        'lab.corp.example' => { connector => 'site_b' },
        'other.example'    => { connector => 'gone' },
        'noserver.example' => { connector => 'site_a' },
    },
    'config::Authentication' => {
        authentication_config_hash => {
            by_ip   => { type => 'RADIUS', use_connector => 'enabled', pfconnector_port => 31001, host => '10.10.1.5', port => 1812 },
            by_name => { type => 'RADIUS', use_connector => 'enabled', pfconnector_port => 31002, host => 'radius.lab.corp.example', port => 1812 },
            unknown => { type => 'RADIUS', use_connector => 'enabled', pfconnector_port => 31003, host => 'radius.unresolved.example', port => 1812 },
        },
    },
    'config::Domain' => {},
);

{
    package fake_cache;
    sub new { bless {}, shift }
    sub get_cache { $caches{ $_[1] } }
}

my $resource = pfconfig::namespaces::resource::pfconnector_static_connections->new(fake_cache->new);

is($resource->find_connector('10.10.1.5'), 'site_a', 'an IP goes through the connector of its network');
is($resource->find_connector('10.20.1.5'), 'site_b', 'an IP of another network goes through its connector');
is($resource->find_connector('192.0.2.1'), 'local_connector', 'an IP of no network is local');
is($resource->find_connector('radius.corp.example'), 'site_a', 'a name goes through the connector of its DNS domain');
is($resource->find_connector('RADIUS.Lab.Corp.Example.'), 'site_b', 'the longest domain wins, case and final dot ignored');
is($resource->find_connector('corp.example'), 'site_a', 'the domain itself goes through its connector');
is($resource->find_connector('xcorp.example'), 'local_connector', 'a name that only ends like a domain is not in it');
is($resource->find_connector('radius.noserver.example'), 'local_connector', 'a domain no DNS server serves is resolved locally');
is($resource->find_connector('radius.other.example'), 'local_connector', 'a domain of a connector that does not exist is local');
is($resource->find_connector('radius.unresolved.example'), 'local_connector', 'a name of no connector domain is local, without dying');
is($resource->find_connector(''), 'local_connector', 'an empty host is local');
is($resource->find_connector(undef), 'local_connector', 'no host is local');
ok(!ref($caches{'config::Connector'}{site_a}{networks}[0]), 'the networks of the connector config are left as strings, not NetAddr::IP objects');

my $built = $resource->build;
is_deeply(
    [ sort @{ $built->{site_a} // [] } ],
    [ sort '31001:10.10.1.5:1812/udp', '30001:10.10.0.53:53', '30001:10.10.0.53:53/udp' ],
    'site_a gets the source by IP and its DNS server',
);
ok(
    (grep { $_ eq '31002:radius.lab.corp.example:1812/udp' } @{ $built->{site_b} // [] }),
    'the source by name gets its tunnel on the connector of its domain, the name dialed by the connector',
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
