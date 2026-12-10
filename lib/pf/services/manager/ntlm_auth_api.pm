package pf::services::manager::ntlm_auth_api;

=head1 NAME

pf::services::manager::ntlm_auth_api

=cut

=head1 DESCRIPTION

pf::services::manager::ntlm_auth_api

=cut

use strict;
use warnings;
use Sys::Hostname;
use pf::db;

use Moo;
use pf::config qw(
    %ConfigDomain
    %Config
);
use pf::file_paths qw(
    $generated_conf_dir
    $install_dir
    $conf_dir
    $var_dir
    $captiveportal_templates_path
);
use pf::util qw(isenabled isdisabled safe_pf_run);
use pf::constants qw($TRUE $FALSE);
use pf::constants::user;
use File::Basename qw(basename dirname);
use File::Temp;

extends 'pf::services::manager';

has '+name' => (default => sub {'ntlm-auth-api'});

sub generateConfig {
    my $self = shift;

    safe_pf_run(qw(sudo rm -rf), "$generated_conf_dir/" . $self->name() . ".d/");
    safe_pf_run(qw(sudo mkdir -p),  "$generated_conf_dir/" . $self->name() . ".d/");

    my $db_config = pf::db::db_config();

    my $db_host = $db_config->{'host'};
    my $db_port = $db_config->{'port'};
    my $db_user = $db_config->{'user'};
    my $db_pass = $db_config->{'pass'};
    my $db = $db_config->{'db'};
    my $db_unix_socket = $db_config->{'unix_socket'};
    my $redis_cache_host = $Config{services}{redis_cache_host};
    my $redis_cache_port = $Config{services}{redis_cache_port};

    if (!defined($db_host) || !defined($db_port) || !defined($db_user) || !defined($db_pass) || !defined($db) || !defined($db_unix_socket) || $db_host eq "" || $db_port eq "" || $db_user eq "" || $db_pass eq "" || $db eq "" || $db_unix_socket eq "") {
        print("Warning: Some of the database settings are missing while generating db.ini, ntlm-auth-api might not able to start properly\n")
    }

    # Written from Perl, never through `sudo echo`: sudo logs its command line,
    # which would put the DB password in auth.log/journald (#9900).
    my $db_ini = "$generated_conf_dir/" . $self->name . '.d/' . "db.ini";
    write_conf_file(
        $db_ini,
        join('',
            "[DB]\n",
            "DB_HOST=$db_host\n",
            "DB_PORT=$db_port\n",
            "DB_USER=$db_user\n",
            "DB_PASS=$db_pass\n",
            "DB=$db\n",
            "DB_UNIX_SOCKET=$db_unix_socket\n",
            "[CACHE]\n",
            "CACHE_HOST=$redis_cache_host\n",
            "CACHE_PORT=$redis_cache_port\n",
        ),
        0640,
    );

    my $host_id = hostname();
    for my $identifier (local_domains(\%ConfigDomain)) {
        my %conf = %{$ConfigDomain{$identifier}};
        if (exists($conf{ntlm_auth_host}) && exists($conf{ntlm_auth_port}) && exists($conf{machine_account_password})) {
            my $ntlm_auth_host = $conf{ntlm_auth_host};
            my $ntlm_auth_port = $conf{ntlm_auth_port};

            $identifier =~ s/$host_id //i;
            my $env_file = "$generated_conf_dir/" . $self->name . '.d/' . "$identifier.env";
            write_conf_file($env_file, "HOST=$ntlm_auth_host\nLISTEN=$ntlm_auth_port\nIDENTIFIER=$identifier\n", 0644);
        }
    }
}

=head2 write_conf_file

Write $content to $file with $mode: the content goes to a 0600 temporary
file in the same directory, which gets its final mode and the pf owner before
being renamed over $file. So $file is never partially written nor readable by
anyone else, not even for a moment, and a failed write leaves it untouched.
generateConfig still recreates the whole directory beforehand, so the files
are missing while it runs.

=cut

sub write_conf_file {
    my ($file, $content, $mode) = @_;
    my $dir = dirname($file);
    my $temp = File::Temp->new(DIR => $dir, TEMPLATE => '.' . basename($file) . '.XXXXXX')
      or die "cannot create a temporary file in $dir: $!";
    print {$temp} $content or die "cannot write to $temp: $!";
    close($temp) or die "cannot write to $temp: $!";
    chmod($mode, $temp->filename) or die "cannot set the mode of $temp: $!";
    # Only effective when running as root: otherwise the file already belongs to us.
    if ($> == 0) {
        chown($pf::constants::user::PF_UID, $pf::constants::user::PF_GID, $temp->filename)
          or die "cannot set the owner of $temp: $!";
    }
    rename($temp->filename, $file) or die "cannot rename $temp to $file: $!";
    $temp->unlink_on_destroy(0);
    return;
}

sub isManaged {
    my ($self) = @_;
    if ($self->SUPER::isManaged && (my @domains = local_domains(\%ConfigDomain))) {
        return $TRUE;
    }
    return $FALSE;
}

=head2 local_domains

The sorted identifiers of the domains served by a local ntlm-auth-api container:
the enabled ones that don't use a connector. A domain without a status is enabled.

=cut

sub local_domains {
    my ($domains) = @_;
    my @identifiers = grep {
        my $conf = $domains->{$_};
        !(defined($conf->{status}) && isdisabled($conf->{status}))
          && !(exists($conf->{use_connector}) && isenabled($conf->{use_connector}))
    } keys(%$domains);
    return sort @identifiers;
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

