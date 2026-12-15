package pf::ui_plugins;

=head1 NAME

pf::ui_plugins - the folders of the admin UI plugins, for pfcmd plugin list

=head1 SYNOPSIS

    use pf::ui_plugins;

    # where api-frontend reaches the plugin
    my ($address, $error) = pf::ui_plugins::address('acme');

=head1 DESCRIPTION

A plugin is one folder and one HTTP service. The folder is
/usr/local/pf/conf/plugins.d/<name>:

    plugin.conf     host=<host> and port=<port>: where api-frontend reaches the service
    manifest.json   the manifest of the plugin
    bundle.js       the admin UI code, optional
    ca.pem          the CA of the certificate of the service, optional

Nothing is registered in the database: api-frontend (go/uiplugins) reads the
folder, this module only reads it for pfcmd plugin list. A plugin is a
service of its own: it uses nothing of this module.

See the Developers Guide, "Admin UI plugins".

=cut

use strict;
use warnings;
use Socket qw(inet_pton AF_INET AF_INET6);
use File::Spec::Functions qw(catdir catfile);
use pf::constants qw($TRUE $FALSE);
use pf::file_paths qw($ui_plugins_conf_dir);

# keep in sync with nameRe and hostRe in go/uiplugins/registration.go
our $NAME_RE = qr/^[a-z][a-z0-9-]{0,62}\z/;
# keep in sync with reservedNames in go/uiplugins/registration.go: the icon
# namespaces of the admin UI (vue-awesome), the icons of a plugin are
# registered as "<name>/<icon>" and would replace core icons
our %RESERVED_NAMES = map { $_ => 1 } qw(regular brands);
our $HOST_RE = qr/^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\z/;

=head2 valid_name

    my $name = pf::ui_plugins::valid_name($value);

The name when it is the name of a plugin (^[a-z][a-z0-9-]{0,62}$, a URL
segment, not regular nor brands), untainted; undef otherwise.

=cut

sub valid_name {
    my ($name) = @_;
    return undef if !defined $name || ref($name) || $name !~ $NAME_RE || $RESERVED_NAMES{$name};
    ($name) = $name =~ /\A(.*)\z/s;
    return $name;
}

sub _valid_host {
    my ($host) = @_;
    return $TRUE if inet_pton(AF_INET, $host) || inet_pton(AF_INET6, $host);
    return length($host) <= 253 && $host =~ $HOST_RE;
}

=head2 folder

    my $dir = pf::ui_plugins::folder('acme');

The folder of a plugin (conf/plugins.d/<name>), undef for an invalid name.
It may not exist.

=cut

sub folder {
    my ($name, $dir) = @_;
    $name = valid_name($name) // return undef;
    return catdir($dir // $ui_plugins_conf_dir, $name);
}

=head2 address

    my ($address, $error) = pf::ui_plugins::address('acme');

Where api-frontend reaches the service of a plugin: { host => ..., port => ... }
from the plugin.conf of its folder. Lines are key=value, blank lines and the
ones that start with # are skipped. Another key, or a key given twice, is
refused, as go/uiplugins does. The host is a
hostname or an IP address, the port 1 to 65535. Undef and the reason when the
file is missing or invalid.

=cut

sub address {
    my ($name, $dir) = @_;
    my $folder = folder($name, $dir) // return (undef, 'invalid name');
    my $file = catfile($folder, 'plugin.conf');
    return (undef, 'no plugin.conf') if !-f $file;
    open(my $fh, '<', $file) or return (undef, 'unreadable plugin.conf');
    my %values;
    while (my $line = <$fh>) {
        $line =~ s/^\s+|\s+\z//g;
        next if $line eq '' || $line =~ /^#/;
        # the reasons hold nothing read from the file
        my ($key, $value) = $line =~ /^([^=\s]+)\s*=\s*(.*)\z/ or return (undef, "invalid line $.");
        return (undef, "invalid line $.") if ($key ne 'host' && $key ne 'port') || exists $values{$key};
        $values{$key} = $value;
    }
    close($fh);
    my ($host, $port) = @values{qw(host port)};
    return (undef, 'no host') if !defined $host || $host eq '';
    return (undef, 'invalid host') if !_valid_host($host);
    return (undef, 'no port') if !defined $port || $port eq '';
    return (undef, 'invalid port') if $port !~ /^[0-9]{1,5}\z/ || $port < 1 || $port > 65535;
    # checked: untainted
    ($host) = $host =~ /\A(.*)\z/s;
    ($port) = $port =~ /\A([0-9]+)\z/;
    return ({ host => $host, port => $port + 0 }, undef);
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
