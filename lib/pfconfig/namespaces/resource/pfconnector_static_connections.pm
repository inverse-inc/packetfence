package pfconfig::namespaces::resource::pfconnector_static_connections;

=head1 NAME

pfconfig::namespaces::resource::pfconnector_static_connections -

=head1 DESCRIPTION

pfconfig::namespaces::resource::pfconnector_static_connections

=cut

use strict;
use warnings;
use base 'pfconfig::namespaces::resource';
use NetAddr::IP;
use Net::IP;
use pf::util qw(listify isenabled);
use pf::connector::dns_domain ();

# Port offset added when using a connector for NTLM auth
use constant CONNECTOR_PORT_OFFSET => 100;

sub init {
    my ($self) = @_;
    $self->{_authentication_config} =
      $self->{cache}->get_cache('config::Authentication');
    $self->{_connector_config} =
      $self->{cache}->get_cache('config::Connector');
    $self->{_connectors_ordered} =
      $self->{cache}->get_cache('resource::connectors_ordered');
    $self->{_dns_connectors_config} =
      $self->{cache}->get_cache('config::DnsConnectors');
    $self->{_domain_config} =
      $self->{cache}->get_cache('config::Domain');
    $self->{_domains_connectors_config} =
      $self->{cache}->get_cache('config::DomainsConnectors');
}

# find_connector gives the connector a static tunnel to a host goes through.
# An IPv4 address is matched against the networks of the connectors. A name
# can't be resolved here (a pfconfig build must not wait on DNS, and the
# answer would be kept until the next build): it goes through the connector
# of its DNS domain (see pf::connector::dns_domain). Anything else is the
# local connector, and nothing here may die: a bad host would fail the whole
# build.
sub find_connector {
    my ( $self, $host ) = @_;
    return 'local_connector' unless defined $host && length $host;
    if ( !Net::IP::ip_is_ipv4($host) ) {
        return $self->connector_of_name($host) // 'local_connector';
    }
    my $ip = NetAddr::IP->new($host) or return 'local_connector';
    my $config = $self->{_connector_config};
    for my $connector_id ( @{ $self->{_connectors_ordered} // [] } ) {
        # a copy: the loop variable must not alias the cached config
        for my $network ( @{ $config->{$connector_id}{networks} // [] } ) {
            my $net = NetAddr::IP->new($network) or next;
            if ( $net->contains($ip) ) {
                return $connector_id;
            }
        }
    }

    return 'local_connector';
}

sub connector_of_name {
    my ( $self, $name ) = @_;
    return pf::connector::dns_domain::connector_of_name(
        $name,
        $self->{_domains_connectors_config},
        $self->{_dns_connectors_config},
        $self->{_connector_config},
    );
}

sub build {
    my ($self) = @_;
    my %hash;

    while ( my ( $id, $data ) =
        each %{ $self->{_authentication_config}{authentication_config_hash} } )
    {
        next unless $data->{'use_connector'};
        my $type = $data->{'type'};
        my $port = $data->{'pfconnector_port'};
        next unless $port && ( $type eq 'RADIUS' );
        my $proto = $type eq 'RADIUS' ? '/udp' : '';
        for my $h ( @{ listify( $data->{host} ) } ) {
            my $connector = $self->find_connector($h);
            my $r         = "${port}:$h:$data->{port}$proto";
            push @{ $hash{$connector} }, $r;
        }
    }

    for my $id ( keys %{ $self->{_dns_connectors_config} } ) {
        my $data = $self->{_dns_connectors_config}{$id};
        my $port = $data->{'pfconnector_port'};
        next unless defined $port;
        my $connector = $self->find_connector( $data->{ip} );
        # No local bind host: bind 0.0.0.0 so the pfconnector server listens on
        # all interfaces (matches the RADIUS/NTLM branches). In k8s the front-end
        # IP is provided by the pfconnector Service, and binding a specific
        # Service/cluster IP on the pod fails with "cannot assign requested address".
        my $r         = "${port}:$data->{ip}:$data->{port}/udp";
        push @{ $hash{$connector} }, $r;
        $r         = "${port}:$data->{ip}:$data->{port}";
        push @{ $hash{$connector} }, $r;
    }
    for my $id ( keys %{ $self->{_domain_config} } ) {
        my $data = $self->{_domain_config}{$id};
        next unless isenabled($data->{'use_connector'});
        my $port = $data->{'ntlm_auth_port'};
        next unless defined $port;
        $port += CONNECTOR_PORT_OFFSET;
        my $connector = $self->find_connector( $data->{ad_server} );
        my $r         = "${port}:127.0.0.1:$data->{ntlm_auth_port}/tcp";
        push @{ $hash{$connector} }, $r;
    }
    # NOTE: ntlm-join-remote (port 23000 on the connector-remote) is no longer
    # exposed via a static tunnel here. Connector-backed domain joins now set up an
    # on-demand dynreverse tunnel at join time (see connector_join_endpoint() in
    # pf::UnifiedApi::Controller::Config::Domains), which also patches the k8s
    # pfconnector Service on the fly. A static tunnel required the connector to
    # reconnect after the domain was committed before the port existed, which
    # deadlocked first-time joins.
    return \%hash;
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
