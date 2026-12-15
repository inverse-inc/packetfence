package pf::ui_plugins::packages;

=head1 NAME

pf::ui_plugins::packages - the plugins installed on top of PacketFence

=head1 SYNOPSIS

    use pf::ui_plugins::packages;

    my $plugins = pf::ui_plugins::packages::list();

=head1 DESCRIPTION

A plugin is installed as one folder, conf/plugins.d/<name>:

    plugin.conf     host=<host> and port=<port> of its service
    manifest.json   its manifest
    bundle.js       the admin UI code, optional
    ca.pem          the CA of the certificate of its service, optional

list reports what is there. api-frontend does the full validation
(go/uiplugins).

See the Developers Guide, "Admin UI plugins".

=cut

use strict;
use warnings;
use File::Spec::Functions qw(catfile);
use JSON::MaybeXS qw(decode_json);
use pf::file_paths qw($ui_plugins_conf_dir);
use pf::ui_plugins;

# keep in sync with the limit of go/uiplugins
our $MANIFEST_MAX_SIZE = 1024 * 1024;

=head2 names

The names of the plugins with a folder in conf/plugins.d. Anything else there
(a file, a folder that is not a plugin name) is ignored.

=cut

sub names {
    my ($dir) = @_;
    $dir //= $ui_plugins_conf_dir;
    opendir(my $dh, $dir) or return ();
    # valid_name untaints them (pfcmd runs in taint mode): they are printed
    # and used in file names
    my @names = sort grep { defined $_ && -d catfile($dir, $_) } map { pf::ui_plugins::valid_name($_) } readdir($dh);
    closedir($dh);
    return @names;
}

=head2 manifest_status

"missing" (no manifest.json), "ok", or "invalid JSON": larger than 1 MiB, not
a JSON object, or its id is not the name of the folder.

=cut

sub manifest_status {
    my ($name, $dir) = @_;
    my $file = catfile($dir // $ui_plugins_conf_dir, $name, 'manifest.json');
    return 'missing' if !-f $file;
    return 'invalid JSON' if (-s $file) > $MANIFEST_MAX_SIZE;
    open(my $fh, '<:raw', $file) or return 'invalid JSON';
    local $/ = undef;
    my $content = <$fh>;
    close($fh);
    my $manifest = eval { decode_json($content // '') };
    return 'invalid JSON' if ref($manifest) ne 'HASH';
    my $id = $manifest->{id};
    return 'invalid JSON' if !defined $id || ref($id) || $id ne $name;
    return 'ok';
}

=head2 list

    my $plugins = list();

One entry per plugin folder: { name, address ("host:port" of its plugin.conf,
or "invalid: <reason>"), manifest (manifest_status), ui ("bundle.js" or
undef), ca ("ca.pem" or undef) }.

=cut

sub list {
    my (%options) = @_;
    my $dir = $options{conf_dir} // $ui_plugins_conf_dir;
    my @plugins;
    for my $name (names($dir)) {
        my ($address, $error) = pf::ui_plugins::address($name, $dir);
        push @plugins, {
            name     => $name,
            address  => $address ? "$address->{host}:$address->{port}" : "invalid: $error",
            manifest => manifest_status($name, $dir),
            ui       => (-f catfile($dir, $name, 'bundle.js') ? 'bundle.js' : undef),
            ca       => (-f catfile($dir, $name, 'ca.pem') ? 'ca.pem' : undef),
        };
    }
    return \@plugins;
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
