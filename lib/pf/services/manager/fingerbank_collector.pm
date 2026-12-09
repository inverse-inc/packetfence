package pf::services::manager::fingerbank_collector;

=head1 NAME

pf::services::manager::fingerbank_collector

=cut

=head1 DESCRIPTION

pf::services::manager::fingerbank_collector
fingerbank-collector daemon manager module for PacketFence.

=cut

use strict;
use warnings;
use Moo;
use fingerbank::Config;
use pf::file_paths qw(
    $server_cert
    $server_key
);
use pf::constants;
use pf::util;
use pf::cluster;

extends 'pf::services::manager';

has '+name'     => ( default => sub { 'fingerbank-collector' } );

sub isManaged {
    my ($self) = @_;
    return fingerbank::Config::is_api_key_configured() && $self->SUPER::isManaged();
}

sub generateConfig {
    # Perform HTTPS setup

    safe_pf_run("systemctl", "set-environment", "COLLECTOR_HTTP_CERT=$server_cert");
    safe_pf_run("systemctl", "set-environment", "COLLECTOR_HTTP_KEY=$server_key");

    # In a cluster the flows reach the collector through pfudpproxy on the
    # servers of the cluster: let the collector accept from them the address of
    # the exporter (the switch) of the NetFlow and IPFIX datagrams they relay.
    my $sources = join(',', flow_proxy_sources($pf::cluster::cluster_enabled, \%pf::cluster::all_cluster_sections));
    if ($sources ne '') {
        safe_pf_run("systemctl", "set-environment", "COLLECTOR_FLOW_PROXY_SOURCES=$sources");
    }
    else {
        safe_pf_run("systemctl", "unset-environment", "COLLECTOR_FLOW_PROXY_SOURCES");
    }

    return $TRUE;
}

=head2 flow_proxy_sources

The addresses pfudpproxy can relay flows from: the management IP of every
server of every zone of the cluster and the management virtual IP of every
zone, sorted and without duplicates. pfudpproxy runs on the server holding a
virtual IP and sends from the address the kernel picks toward the collector,
which is the management IP of that server or the virtual IP itself. Empty
outside a cluster, where nothing relays the flows.

$sections is %pf::cluster::all_cluster_sections: for each zone, its servers
then its CLUSTER section, each with a management_ip.

=cut

sub flow_proxy_sources {
    my ($cluster_enabled, $sections) = @_;
    return () if !$cluster_enabled;

    my %sources;
    for my $zone (keys %{$sections // {}}) {
        for my $section (@{$sections->{$zone} // []}) {
            my $ip = ref($section) eq 'HASH' ? $section->{management_ip} : undef;
            $sources{$ip} = 1 if defined $ip && valid_ip($ip);
        }
    }

    return sort keys %sources;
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

