package pf::web::client_ip;

=head1 NAME

pf::web::client_ip - IP address of the client of the captive portal

=head1 DESCRIPTION

The captive portal is reached through haproxy-portal (and optionally load
balancers in front of PacketFence), which add the client IP address to the
X-Forwarded-For header. The header is only used when the request comes from
one of these trusted proxies, and the client IP address is the right-most
address of the header that is not a trusted proxy.

=cut

use strict;
use warnings;
use Readonly;
use NetAddr::IP;
use pf::config qw(%CAPTIVE_PORTAL $management_network);
use pf::cluster qw($cluster_enabled);
use pf::log;

Readonly our $CONTAINERS_GATEWAY_IP => '100.64.0.1';

=head2 trusted_proxies

The proxies whose X-Forwarded-For header is used: the load balancers
(captive_portal.loadbalancers_ip, IP addresses or networks in CIDR notation),
the local host (loopback and the containers gateway), the management IP and
VIP, and the IPs of the cluster members (their haproxy-portal can forward the
requests to this server).

Returns the set built by build_trusted, to compute once per request.

=cut

sub trusted_proxies {
    my @entries = keys %{ $CAPTIVE_PORTAL{'loadbalancers_ip'} // {} };
    push @entries, '127.0.0.1', '::1', $CONTAINERS_GATEWAY_IP;
    if ($management_network) {
        for my $tag (qw(ip vip)) {
            my $ip = $management_network->tag($tag);
            push @entries, $ip if $ip;
        }
    }

    if ($cluster_enabled) {
        for my $server (pf::cluster::enabled_servers()) {
            for my $section (grep { /^interface / } keys %$server) {
                my $ip = $server->{$section}{ip};
                push @entries, $ip if $ip;
            }
        }
    }

    return build_trusted(@entries);
}

=head2 build_trusted

A set of trusted proxies from IP addresses and networks (CIDR notation):

    { ips => { $ip => 1, ... }, networks => [ NetAddr::IP, ... ] }

The networks are parsed here, once. An entry that is neither an IP address nor
a network is logged and ignored.

=cut

sub build_trusted {
    my (@entries) = @_;
    my %trusted = (ips => {}, networks => []);
    for my $entry (@entries) {
        next unless defined($entry);
        $entry =~ s/^\s+|\s+$//g;
        next unless length($entry);
        if (_is_ip($entry)) {
            $trusted{ips}{$entry} = 1;
            next;
        }
        my $network = $entry =~ m{/} ? _parse($entry) : undef;
        if ($network) {
            push @{ $trusted{networks} }, $network;
        } else {
            get_logger->warn("Ignoring '$entry' in the trusted proxies of the captive portal: not an IP address or a network");
        }
    }

    return \%trusted;
}

=head2 valid_entries

The entries of a list that are an IP address or a network (CIDR notation),
trimmed. The others are logged and left out: haproxy refuses to start with
one of them in an ACL.

=cut

sub valid_entries {
    my (@entries) = @_;
    my @valid;
    for my $entry (@entries) {
        next unless defined($entry);
        $entry =~ s/^\s+|\s+$//g;
        next unless length($entry);
        if (_parse($entry)) {
            push @valid, $entry;
        } else {
            get_logger->warn("Ignoring '$entry' in the load balancers of the captive portal: not an IP address or a network");
        }
    }

    return @valid;
}

# An IP address or a network (CIDR notation) as a NetAddr::IP, undef when it
# is neither. Only a value with the syntax of an IP address is given to
# NetAddr::IP.
sub _parse {
    my ($entry) = @_;
    my ($address) = $entry =~ m{\A([^/]+)(?:/\d{1,3})?\z};
    return undef unless defined($address) && _is_ip($address);
    return NetAddr::IP->new($entry);
}

# The syntax of an IPv4 or IPv6 address. Values of the X-Forwarded-For header
# are only compared with the networks when they have it: NetAddr::IP would
# resolve anything else as a host name.
sub _is_ip {
    my ($value) = @_;
    return 1 if $value =~ /\A\d{1,3}(?:\.\d{1,3}){3}\z/;
    return 1 if $value =~ /\A[0-9A-Fa-f:.]+\z/ && $value =~ /:/;
    return 0;
}

=head2 is_trusted_proxy

Whether an IP address is one of the trusted proxies, or in one of their
networks

=cut

sub is_trusted_proxy {
    my ($ip, $trusted) = @_;
    return 0 unless defined($ip) && length($ip);
    $trusted //= trusted_proxies();
    return 1 if exists $trusted->{ips}{$ip};
    return 0 unless @{ $trusted->{networks} } && _is_ip($ip);
    my $address = NetAddr::IP->new($ip) or return 0;
    for my $network (@{ $trusted->{networks} }) {
        return 1 if $network->version == $address->version && $network->contains($address);
    }

    return 0;
}

=head2 client_ip

The IP address of the client from the address of the peer and the
X-Forwarded-For header (a comma separated list, possibly several header lines
joined with a comma): the peer when it isn't a trusted proxy, else the
right-most address of the header that isn't a trusted proxy, else the peer.

    my $ip = client_ip($remote_address, $x_forwarded_for);

=cut

sub client_ip {
    my ($peer, $forwarded_for, $trusted) = @_;
    $trusted //= trusted_proxies();
    if (!is_trusted_proxy($peer, $trusted)) {
        return $peer;
    }

    my @hops = grep { length } map { s/^\s+|\s+$//gr } split(/,/, $forwarded_for // '');
    for my $hop (reverse @hops) {
        return $hop if !is_trusted_proxy($hop, $trusted);
    }

    return $peer;
}

=head2 is_internal_preview

Whether the request comes from the portal preview of the admin interface:
haproxy-admin sets X-Forwarded-For-Packetfence to 127.0.0.1, and
haproxy-portal removes that header from the requests of the clients.

=cut

sub is_internal_preview {
    my ($peer, $forwarded_for_packetfence, $trusted) = @_;
    return 0 unless defined($forwarded_for_packetfence) && $forwarded_for_packetfence eq '127.0.0.1';
    return is_trusted_proxy($peer, $trusted);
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
