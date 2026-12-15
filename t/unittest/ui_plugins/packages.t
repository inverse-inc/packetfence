#!/usr/bin/perl

=head1 NAME

packages

=head1 DESCRIPTION

unit test for pf::ui_plugins::packages: the plugins found in conf/plugins.d
and what pfcmd plugin list reports of their folder.

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More;
use File::Basename qw(dirname);
use File::Path qw(make_path);
use File::Temp qw(tempdir);
use pf::ui_plugins::packages;
use pf::cmd::pf::plugin::list;

my $dir = tempdir(CLEANUP => 1);
sub write_file {
    my ($file, $content) = @_;
    make_path(dirname("$dir/$file"));
    open(my $fh, '>', "$dir/$file") or die $!;
    print $fh $content;
    close($fh);
}

# one folder per plugin: plugin.conf, manifest.json, bundle.js, ca.pem
write_file('ok/plugin.conf', "host=containers-gateway.internal\nport=8443\n");
write_file('ok/manifest.json', '{"id":"ok","name":"Ok"}');
write_file('ok/bundle.js', 'export default {}');
write_file('ok/ca.pem', "-----BEGIN CERTIFICATE-----\n");
write_file('noui/plugin.conf', "host=127.0.0.1\nport=8080\n");
write_file('noui/manifest.json', '{"id":"noui"}');
write_file('badconf/plugin.conf', "host=x y\nport=80\n");
write_file('badconf/manifest.json', '{"id":"other"}');
write_file('notjson/plugin.conf', "host=a\n");
write_file('notjson/manifest.json', '{"id":');
write_file('array/manifest.json', '["array"]');
write_file('noid/manifest.json', '{"name":"noid"}');
write_file('big/manifest.json', '{"id":"big","pad":"' . ('x' x (1024 * 1024)) . '"}');
make_path("$dir/empty");
# not plugins: folders that are not a plugin name, files
write_file('Not_A_Name/plugin.conf', "host=a\nport=1\n");
write_file('kit_a/plugin.conf', "host=a\nport=1\n");
write_file('regular/plugin.conf', "host=a\nport=1\n");
write_file('x.conf', "host=a\nport=1\n");
write_file('readme', "");

my @names = qw(array badconf big empty noid notjson noui ok);
is_deeply([pf::ui_plugins::packages::names($dir)], \@names, 'the plugins of the directory');
is_deeply([pf::ui_plugins::packages::names("$dir/missing")], [], 'no plugins directory');

is(pf::ui_plugins::packages::manifest_status('ok', $dir), 'ok', 'manifest ok');
is(pf::ui_plugins::packages::manifest_status('empty', $dir), 'missing', 'no manifest');
is(pf::ui_plugins::packages::manifest_status('notjson', $dir), 'invalid JSON', 'a manifest that is not JSON');
is(pf::ui_plugins::packages::manifest_status('array', $dir), 'invalid JSON', 'a manifest that is not an object');
is(pf::ui_plugins::packages::manifest_status('noid', $dir), 'invalid JSON', 'a manifest without id');
is(pf::ui_plugins::packages::manifest_status('badconf', $dir), 'invalid JSON', 'a manifest with the id of another plugin');
is(pf::ui_plugins::packages::manifest_status('big', $dir), 'invalid JSON', 'a manifest over 1 MiB');

my $list = pf::ui_plugins::packages::list(conf_dir => $dir);
my %listed = map { $_->{name} => $_ } @$list;
is_deeply([map { $_->{name} } @$list], \@names, 'list: the folders only, sorted');
is_deeply($listed{ok}, { name => 'ok', address => 'containers-gateway.internal:8443', manifest => 'ok', ui => 'bundle.js', ca => 'ca.pem' }, 'list: a plugin with UI code and a CA');
is_deeply($listed{noui}, { name => 'noui', address => '127.0.0.1:8080', manifest => 'ok', ui => undef, ca => undef }, 'list: a plugin without UI code nor CA');
is_deeply($listed{badconf}, { name => 'badconf', address => 'invalid: invalid host', manifest => 'invalid JSON', ui => undef, ca => undef }, 'list: an invalid plugin.conf');
is($listed{notjson}{address}, 'invalid: no port', 'list: a plugin.conf without port');
is_deeply($listed{empty}, { name => 'empty', address => 'invalid: no plugin.conf', manifest => 'missing', ui => undef, ca => undef }, 'list: an empty folder');

# what pfcmd plugin list prints
{
    local $pf::ui_plugins::packages::ui_plugins_conf_dir = $dir;
    local $pf::cmd::CALLER_UID = 0;
    open(my $out, '>', \my $printed) or die $!;
    my $old = select($out);
    my $status = pf::cmd::pf::plugin::list->new({ args => [] })->run;
    select($old);
    is($status, 0, 'pfcmd plugin list');
    my @lines = split(/\n/, $printed);
    is(scalar @lines, 1 + @names, 'pfcmd plugin list: a header and one line per plugin');
    like($lines[0], qr/^NAME\s+ADDRESS\s+MANIFEST\s+UI\s+CA\s*$/, 'pfcmd plugin list: the header');
    my ($ok) = grep { /^ok / } @lines;
    like($ok, qr/^ok\s+containers-gateway\.internal:8443\s+ok\s+bundle\.js\s+ca\.pem\s*$/, 'pfcmd plugin list: a plugin');
    my ($empty) = grep { /^empty / } @lines;
    like($empty, qr/^empty\s+invalid: no plugin\.conf\s+missing\s+-\s+-\s*$/, 'pfcmd plugin list: an empty folder');
}

done_testing();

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
