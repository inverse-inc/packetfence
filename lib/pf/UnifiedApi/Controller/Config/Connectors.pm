package pf::UnifiedApi::Controller::Config::Connectors;

=head1 NAME

pf::UnifiedApi::Controller::Config::Connectors - 

=cut

=head1 DESCRIPTION

pf::UnifiedApi::Controller::Config::Connectors

=cut

use strict;
use warnings;

use Mojo::Base qw(pf::UnifiedApi::Controller::Config);

has 'config_store_class' => 'pf::ConfigStore::Connector';
has 'form_class' => 'pfappserver::Form::Config::Connector';
has 'primary_key' => 'connector_id';

use pf::ConfigStore::Connector;
use pfappserver::Form::Config::Connector;
use Mojo::UserAgent;
use pf::config qw(%Config);
use pf::factory::connector;
use pf::log;

=head2 post_create / post_update

Bind the static tunnels added by the change (a new DNS server's tunnel
port, a RADIUS source now routed through this connector...) on the live
tunnel, as they are otherwise only bound when the connector next connects,
and close the ones it no longer has. Only the differences are applied.
The networks of a connector also decide which switches are its RADIUS
clients: the connector-remote reloads them.

=cut

sub post_create {
    my ($self, $id) = @_;
    $self->reprovision_static($id);
    $self->refresh_radius_nas($id);
}

sub post_update {
    my ($self, $id) = @_;
    $self->reprovision_static($id);
    $self->refresh_radius_nas($id);
}

=head2 reprovision_static

Have the pfconnector server holding the tunnel of the connector bind and
close its static tunnels (pf::connector::reprovision_static).

=cut

sub reprovision_static {
    my ($self, $id) = @_;
    my $connector = pf::factory::connector->new($id);
    $connector->reprovision_static() if $connector;
    return;
}

=head2 refresh_radius_nas

Make the connector-remote reload its RADIUS clients
(pf::connector::refresh_radius_nas).

=cut

sub refresh_radius_nas {
    my ($self, $id) = @_;
    my $connector = pf::factory::connector->new($id);
    $connector->refresh_radius_nas() if $connector;
    return;
}

sub status {
    my ($self) = @_;
    my $logger = get_logger();

    my $config_store = $self->config_store_class->new;
    my $connectors = $config_store->readAllIds;

    my $status_map = {};
    my $url = $Config{services_url}{'pfconnector-server'};
    if ($url) {
        my $ua = Mojo::UserAgent->new;
        $ua->connect_timeout(5);
        $ua->request_timeout(5);
        my $tx = $ua->get("$url/api/v1/pfconnector/connector-status");
        if (!$tx->error) {
            my $data = $tx->res->json;
            if (ref($data) eq 'HASH') {
                $status_map = $data->{connector_status} // {};
            } else {
                $logger->warn("Unexpected response from pfconnector-server connector-status: not a JSON object");
            }
        } else {
            $logger->warn("Failed to fetch connector status from pfconnector-server: " . $tx->error->{message});
        }
    } else {
        $logger->warn("Missing services_url for pfconnector-server, cannot fetch connector status");
    }

    my @items;
    foreach my $connector_id (sort @$connectors) {
        my $status;
        if (exists $status_map->{$connector_id}) {
            $status = $status_map->{$connector_id} ? 'up' : 'down';
        } else {
            $status = 'unknown';
        }
        push @items, { id => $connector_id, status => $status };
    }

    return $self->render(json => { items => \@items });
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

