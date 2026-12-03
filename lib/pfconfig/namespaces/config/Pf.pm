package pfconfig::namespaces::config::Pf;

=head1 NAME

pfconfig::namespaces::config::Pf

=cut

=head1 DESCRIPTION

pfconfig::namespaces::config::Pf

This module creates the configuration hash associated to pf.conf

=cut

use strict;
use warnings;

use JSON::MaybeXS;
use pfconfig::namespaces::config;
use pf::IniFiles;
use File::Slurp qw(read_file);
use pf::log;
use pf::file_paths qw(
    $pf_default_file
    $pf_config_file
    $log_dir
    $server_pem
);
use pf::util;
use pf::constants::config qw($DEFAULT_SMTP_PORT $DEFAULT_SMTP_PORT_SSL $DEFAULT_SMTP_PORT_TLS %ALERTING_PORTS);
use pf::constants qw($TRUE $FALSE);
use List::MoreUtils qw(uniq any);
use DateTime::TimeZone;
use Crypt::OpenSSL::X509;

use base 'pfconfig::namespaces::config';

# need to override it since it imports data from pf.conf.defaults
sub build {
    my ($self) = @_;

    my %tmp_cfg;

    my $pf_conf_defaults = pf::IniFiles->new( -file => $pf_default_file, -envsubst => 1 );

    tie %tmp_cfg, 'pf::IniFiles', ( -file => $self->{file}, -import => $pf_conf_defaults, -envsubst => 1 );

    # for pfcmd checkup
    $self->{_file_cfg} = {%tmp_cfg};

    @{ $self->{ordered_sections} } = keys %tmp_cfg;

    my $json = encode_json( \%tmp_cfg );
    my $cfg  = decode_json($json);

    # Break the Config::IniFiles section cache cycle so the object is freed
    # on the next build, see pfconfig::namespaces::config::build
    if (my $ini = tied(%tmp_cfg)) {
        delete $ini->{_section_cache};
    }

    $self->unarray_parameters($cfg);

    $self->{cfg} = $cfg;

    my $child_resource = $self->build_child();
    $self->{cfg} = $child_resource;
    return $child_resource;
}

sub init {
    my ($self, $host_id, $cluster_name) = @_;
    # This namespace supports optionnaly specifying the cluster name so that consummers can get the CLUSTER configuration of each cluster
    # If the cluster_name isn't specified, it falls back to a lookups in the clusters hostname map
    if($cluster_name) {
        $self->{cluster_name} = $cluster_name;
    }
    else {
        $self->{cluster_name} = ($host_id ? $self->{cache}->get_cache("resource::clusters_hostname_map")->{$host_id} : undef) // "DEFAULT";
    }

    $self->{file}            = $pf_config_file;
    $self->{default_config}  = $self->{cache}->get_cache('config::PfDefault');
    $self->{doc_config}      = $self->{cache}->get_cache('config::Documentation');

    $self->{cluster_config}  = $self->{cluster_name} ? $self->{cache}->get_cache("config::Cluster(".$self->{cluster_name}.")") : {};

    $self->{child_resources} = [ 'resource::CaptivePortal', 'resource::Database', 'resource::fqdn', 'config::Pfdetect', 'resource::trapping_range', 'resource::stats_levels', 'resource::passthroughs', 'resource::isolation_passthroughs', 'resource::network_config', 'config::Roles' ];
    if(defined($host_id)){
        push @{$self->{child_resources}}, "interfaces($host_id)";
    }
    else{
        push @{$self->{child_resources}}, "interfaces";
    }
    $self->{host_id} = $host_id;
}

sub build_child {
    my ($self) = @_;
    my $logger = get_logger;

    my %Config         = %{ $self->{cfg} };
    my %Doc_Config     = %{ $self->{doc_config} };
    my %Default_Config = %{ $self->{default_config} };
    my %ConfigCluster  = %{ $self->{cluster_config} };

    # for cluster overlaying
    if(defined($self->{host_id}) && exists($ConfigCluster{$self->{host_id}})){
        $logger->debug("Doing the cluster overlaying for host $self->{host_id}");
        # The interfaces of pf.conf are the ones of the server where it was configured.
        # An interface that isn't defined for this host in cluster.conf doesn't exist on it
        # (e.g. a member of another zone in a multi-zone cluster), keeping it would make this host use
        # the IP address of another server.
        # Only when clustering is enabled: a standalone server's cluster.conf still has an empty
        # CLUSTER section, without interface sections, and the CLUSTER overlay must then keep them all.
        my @interfaces = $ConfigCluster{CLUSTER}{management_ip} ? grep { /^interface / } keys %Config : ();
        foreach my $key (@interfaces) {
            next if exists $ConfigCluster{$self->{host_id}}{$key};
            # A normal case in a multi-zone cluster (a zone without this interface): pfcmd checkup warns about the others
            $logger->info("Ignoring $key on $self->{host_id}: it isn't defined for this server in cluster.conf");
            delete $Config{$key};
            $self->{ordered_sections} = [ grep { $_ ne $key } @{$self->{ordered_sections} // []} ];
        }
        while(my ($key, $config) = (each %{$ConfigCluster{$self->{host_id}}})){
            if($key =~ /^interface /){
                unless(any {$_ eq $key} @{$self->{ordered_sections}}) {
                    push @{$self->{ordered_sections}}, $key;
                }
                $logger->debug("Reconfiguring interface $key with cluster information");
                while(my ($param, $value) = each(%$config)) {
                    $Config{$key}{$param} = $value;
                }
            }
        }
    }
    elsif(defined($self->{host_id})){
        $logger->debug("A host was defined (".$self->{host_id}.") for the config::Pf namespace but no cluster configuration was found. This is not a big issue but it's worth noting.")
    }

    my @time_values = grep { my $t = $Doc_Config{$_}{type}; defined $t && $t eq 'time' } keys %Doc_Config;

    # normalize time
    foreach my $val (@time_values) {
        my ( $group, $item ) = split( /\./, $val );
        $Config{$group}{$item} = normalize_time( $Config{$group}{$item} ) if ( $Config{$group}{$item} );
    }

    foreach my $val ("fencing.passthroughs", "fencing.isolation_passthroughs", "captive_portal.other_domain_names", "radius_configuration.username_attributes") {
        my ( $group, $item ) = split( /\./, $val );
        $Config{$group}{$item} = [ split( /\s*,\s*/, $Config{$group}{$item}  // '' ) ];
    }

    # We're looking for the merged_list configurations and we merge the default value with
    # the user defined value
    while( my( $key, $value ) = each %Doc_Config ){
        my $type = $value->{type} // "text";
        if ($type eq "merged_list" || $type eq "merged_list_array" ) {
            my ($category, $attribute) = split /\./, $key;
            my $additionnal = $Config{$category}{$attribute} || '';
            $Config{$category}{$attribute} = [ split( /\s*,\s*/, $Default_Config{$category}{$attribute} // ''), split( /\s*,\s*/, $additionnal ) ];
            $Config{$category}{$attribute} = [ uniq @{$Config{$category}{$attribute}} ];
        }

        if ($type eq "array"){
            my ($category, $attribute) = split /\./, $key;
            $Config{$category}{$attribute} = [ split( /\s*,\s*/, $Config{$category}{$attribute} // '') ];
        }

        if($type eq "fingerbank_device_transition") {
            my ($category, $attribute) = split /\./, $key;
            my @transitions;
            my $data = $Config{$category}{$attribute} || '';
            my @pairs = split(/\s*,\s*/, $data);
            foreach my $pair (@pairs) {
                my @info = split('->', $pair);
                push @transitions, { from => $info[0], to => $info[1] };
            }

            $Config{$category}{$attribute} = \@transitions;
        }
    }

    $Config{network}{dhcp_filter_by_message_types}
        = [ split( /\s*,\s*/, $Config{network}{dhcp_filter_by_message_types} || '' ) ];

    if (($Config{alerting}{smtp_port} // 0) == 0) {
        $Config{alerting}{smtp_port} = $ALERTING_PORTS{$Config{alerting}{smtp_encryption}} // $DEFAULT_SMTP_PORT;
    }

    if ($Config{general}{timezone}) {
        set_timezone($Config{general}{timezone});
    }
    else {
        my $tz = DateTime::TimeZone->new(name => 'local')->name();
        $logger->info("No timezone defined, using $tz");
        $Config{general}{timezone} = $tz;
    }
    my $webservices = $Config{'webservices'};
    # The webservices should default to the unified API password if it's not defined in the configuration
    $webservices->{user} = $self->{cache}->get_cache('resource::unified_api_system_user')->{user} unless($webservices->{user});
    $webservices->{pass} = $self->{cache}->get_cache('resource::unified_api_system_user')->{pass} unless($webservices->{pass});

    $webservices->{jsonrpcclient_args} = {
        username => $webservices->{'user'},
        password => $webservices->{'pass'},
        proto    => $webservices->{'proto'},
        host     => $webservices->{'host'},
        port     => $webservices->{'port'},
    };


    if (isenabled($Config{'captive_portal'}{'secure_redirect'}) && isSelfSigned()) {
        $Config{'captive_portal'}{'secure_redirect'} = 'disabled';
        get_logger->info("secure redirect has been disabled since the portal certificate is a self-signed");
    }

    # The load balancers of the environment are always trusted, whatever is
    # saved in pf.conf
    $Config{'captive_portal'}{'loadbalancers_ip'} = merge_loadbalancers_ip(
        $Config{'captive_portal'}{'loadbalancers_ip'},
        $ENV{PF_CAPTIVE_PORTAL_LOADBALANCERS_IP},
    );

    unless($Config{admin_login}{sso_base_url}) {
        if(isenabled($Config{'captive_portal'}{'secure_redirect'})) {
            $Config{admin_login}{sso_base_url} = "https://";
        }
        else {
            $Config{admin_login}{sso_base_url} = "http://";
        }
        $Config{admin_login}{sso_base_url} .= $Config{general}{hostname}.".".$Config{general}{domain};
    }

    return \%Config;
}

sub set_timezone {
    my ($tz) = @_;
    my $lt = readlink("/etc/localtime"); 
    $lt =~ s/(\.\.)?\/usr\/share\/zoneinfo\///g;
    if($lt ne $tz) {
        my $msg = "WARNING: The timezone is being changed from $lt to $tz on the system. It is advised to reboot the server so that all services start with the correct timezone.\n";
        print STDERR $msg;
        get_logger->warn($msg);
        my $status;
        safe_pf_run(qw(sudo timedatectl set-timezone), $tz, { status_ref => \$status });
        die "Unable to set timezone on the system \n" unless (defined($status) && $status == 0);
    }
}

sub isSelfSigned {
    my $BUNDLE;
    if (!open ($BUNDLE, '<', $server_pem)) {
        return $FALSE;
    }

    my $pemcert = "";

    my $has_self_signed = 0;
    my $cert_count = 0;
    while (my $row = <$BUNDLE>) {
        $pemcert .= $row;
        if($row =~ /^\-+END(\s\w+)?\sCERTIFICATE\-+$/) {
            my $cert = Crypt::OpenSSL::X509->new_from_string($pemcert);
            # extensions_by_oid keeps memory on each call (Crypt::OpenSSL::X509 1.914),
            # both die on a certificate without extensions
            my $exts = eval { $cert->extensions_by_name() } || {};
            my $ca = $FALSE;
            my $ext = $$exts{basicConstraints};
            $ca = $TRUE if defined $ext && $ext->to_string() =~ /CA:TRUE/i;
            if ($cert->is_selfsigned && !$ca) {
                $has_self_signed = 1;
            }
            $pemcert = "";
            $cert_count ++;
        }
    }
    close $BUNDLE;
    return $has_self_signed && $cert_count == 1;
}

=head2 merge_loadbalancers_ip

The configured load balancers (captive_portal.loadbalancers_ip) with the ones
of the environment (PF_CAPTIVE_PORTAL_LOADBALANCERS_IP) added, as a comma
separated list without duplicates

=cut

sub merge_loadbalancers_ip {
    my ($configured, $environment) = @_;
    my @entries = grep { length } map { s/^\s+|\s+$//gr } map { split(/,/, $_ // '') } ($configured, $environment);
    return join(',', uniq @entries);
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

# vim: set shiftwidth=4:
# vim: set expandtab:
# vim: set backspace=indent,eol,start:
