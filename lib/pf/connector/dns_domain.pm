package pf::connector::dns_domain;

=head1 NAME

pf::connector::dns_domain - the connector a host name is reached through

=head1 DESCRIPTION

pfdns-connector forwards the lookups of a domain of domains_connectors.conf,
served by a DNS server of dns_connectors.conf, through the connector of that
domain. A name under such a domain is only reachable through that connector,
which dials the name itself, so no DNS lookup is needed to pick it.

Shared by the pfconfig resource that builds the static tunnels
(pfconfig::namespaces::resource::pfconnector_static_connections) and the API
hook that reprovisions them on a save
(pf::UnifiedApi::Controller::Config::Sources), so both pick the same
connector. It only reads the hashes it is given.

=cut

use strict;
use warnings;
use pf::util qw(listify);

use Exporter qw(import);
our @EXPORT_OK = qw(connector_of_name);

=head2 connector_of_name($name, $domains_connectors, $dns_connectors, $connectors)

The connector of the longest domain of C<$domains_connectors> that is the name
or one of its parents (case and final dot ignored; C<xcorp.example> is not
under C<corp.example>), when a DNS server of C<$dns_connectors> serves that
domain and the connector exists in C<$connectors>. Undef otherwise: the name
is resolved with the local DNS, i.e. reached through the local connector.

=cut

sub connector_of_name {
    my ( $name, $domains_connectors, $dns_connectors, $connectors ) = @_;
    return undef unless defined $name && length $name;
    $name = _normalize($name);
    my %served;
    for my $dns ( values %{ $dns_connectors // {} } ) {
        for my $domain ( map { split /\s*,\s*/ } grep { defined } @{ listify( $dns->{domains} ) } ) {
            $served{ _normalize($domain) } = 1 if length $domain;
        }
    }
    my ( $best, $best_suffix );
    for my $domain ( keys %{ $domains_connectors // {} } ) {
        my $suffix = _normalize($domain);
        next unless length $suffix && $served{$suffix};
        next unless $name eq $suffix || $name =~ /\.\Q$suffix\E\z/;
        ( $best, $best_suffix ) = ( $domain, $suffix )
          if !defined $best || length($suffix) > length($best_suffix);
    }
    return undef unless defined $best;
    my $connector = $domains_connectors->{$best}{connector};
    return undef unless defined $connector && exists $connectors->{$connector};
    return $connector;
}

sub _normalize {
    my ($name) = @_;
    $name = lc $name;
    $name =~ s/\.\z//;
    return $name;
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
