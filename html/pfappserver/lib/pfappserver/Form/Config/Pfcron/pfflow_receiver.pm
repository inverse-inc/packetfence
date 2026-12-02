package pfappserver::Form::Config::Pfcron::pfflow_receiver;

=head1 NAME

pfappserver::Form::Config::Pfcron::pfflow_receiver - Web form for pfflow_receiver pfcron task

=head1 DESCRIPTION

Web form for pfflow_receiver pfcron task

=cut

use HTML::FormHandler::Moose;

use pfappserver::Form::Config::Pfcron qw(default_field_method);
use pf::config qw(%Config);
use pf::util qw(isenabled);
use pf::cluster;
use fingerbank::Config;

# the ports of the Fingerbank collector (see collector_ports_reserved)
our %COLLECTOR_PORTS = map { $_ => 1 } (6343, 2055, 4739);

extends 'pfappserver::Form::Config::Pfcron';
with 'pfappserver::Base::Form::Role::Help';

has_field 'sflow_listen' => (
    type => 'Text',
    default_method  => \&default_field_method,
    tags => {
        after_element   => \&help,
        help            => "Receive sFlow on these ip:port addresses (comma-separated). In a cluster, 0.0.0.0 stands for the addresses of the member, not the virtual IPs. Must not be a port of the Fingerbank collector (6343) when the collector runs on this server, or in a cluster.",
    },
);

has_field 'netflow_listen' => (
    type => 'Text',
    default_method  => \&default_field_method,
    tags => {
        after_element   => \&help,
        help            => "Receive NetFlow v5, v9 and IPFIX on these ip:port addresses (comma-separated). Must not be a port of the Fingerbank collector (2055, 4739) when the collector runs on this server, or in a cluster.",
    },
);

=head2 validate_listen

Each listen address is an IPv4 or bracketed IPv6 address and a port

=cut

sub validate_listen {
    my ($self, $field) = @_;
    my $value = $field->value;
    return unless defined $value && length $value;
    for my $addr (split(/\s*,\s*/, $value)) {
        next unless length $addr;
        my ($ip, $port);
        if ($addr =~ /^\[([0-9A-Fa-f:.]+)\]:(\d+)$/) {
            ($ip, $port) = ($1, $2);
        } elsif ($addr =~ /^(\d{1,3}(?:\.\d{1,3}){3}):(\d+)$/) {
            ($ip, $port) = ($1, $2);
            if (grep { $_ > 255 } split(/\./, $ip)) {
                $field->add_error("'$addr': invalid IPv4 address");
                next;
            }
        } else {
            # no square brackets in the message: the errors are localized (Locale::Maketext syntax)
            $field->add_error("'$addr': expected an IPv4 address and a port (ip:port, e.g. 0.0.0.0:6344), or a bracketed IPv6 address and a port");
            next;
        }
        if ($port < 1 || $port > 65535) {
            $field->add_error("'$addr': invalid port");
            next;
        }
        if ($COLLECTOR_PORTS{$port} && (my $why = collector_ports_reserved())) {
            $field->add_error("'$addr': port $port is used by the Fingerbank collector ($why)");
        }
    }
}

=head2 collector_ports_reserved

Why the ports of the Fingerbank collector (6343, 2055, 4739) can't be used by
the receiver, if they can't: the collector runs (enabled, with a Fingerbank API
key) or, in a cluster, pfudpproxy listens on them for the collector

=cut

sub collector_ports_reserved {
    return "in a cluster, pfudpproxy forwards it to the collector" if $pf::cluster::cluster_enabled;
    return "it runs on this server"
      if isenabled($Config{services}{'fingerbank-collector'}) && fingerbank::Config::is_api_key_configured();
    return;
}

sub validate_sflow_listen { validate_listen(@_) }
sub validate_netflow_listen { validate_listen(@_) }

has_field 'output' => (
    type => 'Select',
    default_method  => \&default_field_method,
    options => [
        { value => 'auto', label => 'Automatic (Kafka in a cluster, direct otherwise)' },
        { value => 'direct', label => 'Direct (to the pfflow task of this server)' },
        { value => 'kafka', label => 'Kafka (to the read topic of the pfflow task)' },
    ],
    tags => {
        after_element   => \&help,
        help            => "Where the flows go",
    },
);

has_field 'health_port' => (
    type => 'PosInteger',
    default_method  => \&default_field_method,
    tags => {
        after_element   => \&help,
        help            => "TCP port pfudpproxy checks, in a cluster, to know the receiver runs on a member",
    },
);

=head2 default_type

default value of type

=cut

sub default_type {
    return "pfflow_receiver";
}

has_block  definition =>
  (
    render_list => [qw(type status interval sflow_listen netflow_listen output health_port)],
  );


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

__PACKAGE__->meta->make_immutable unless $ENV{"PF_SKIP_MAKE_IMMUTABLE"};

1;
