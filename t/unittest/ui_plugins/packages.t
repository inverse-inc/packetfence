#!/usr/bin/perl

=head1 NAME

packages

=head1 DESCRIPTION

unit test for pf::ui_plugins::packages: the plugins found in conf/plugins.d,
the state of their UI code, the package manager commands.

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
use Digest::SHA qw(sha256_hex);
use pf::ui_plugins;
use pf::ui_plugins::packages;

my $dir = tempdir(CLEANUP => 1);
sub write_file {
    my ($file, $content) = @_;
    make_path(dirname("$dir/$file"));
    open(my $fh, '>', "$dir/$file") or die $!;
    print $fh $content;
    close($fh);
}
my $code = 'export default { hostApi: 1, mount () {} }';
# one folder per plugin: plugin.conf, bundle.js, db/
write_file('ok/plugin.conf', "[bundle]\nsha256=" . sha256_hex($code) . "\n");
write_file('ok/bundle.js', $code);
write_file('ok/db/VERSION', "1.0\n");
write_file('ok/db/install.sql', "-- install\n");
write_file('changed/plugin.conf', "[bundle]\nsha256=" . sha256_hex($code) . "\n");
write_file('changed/bundle.js', $code . 'alert(1)');
write_file('nojs/plugin.conf', "[bundle]\nsha256=" . sha256_hex($code) . "\n");
write_file('nobundle/plugin.conf', "");
# no plugin.conf: a plugin without admin UI code
write_file('kit/db/VERSION', "2.1\n");
write_file('kit/bundle.js', $code);
make_path("$dir/empty");
# not plugins: a folder that is not a plugin name, files of the former flat layout
write_file('Not_A_Name/plugin.conf', "[bundle]\nsha256=" . sha256_hex($code) . "\n");
write_file('x.conf', "[plugin]\nversion=1.0\n[bundle]\nsha256=" . sha256_hex($code) . "\n");
write_file('x.js', $code);
write_file('readme.txt', "");

is_deeply([pf::ui_plugins::packages::names($dir)], [qw(changed empty kit nobundle nojs ok)], 'the plugins of the directory');
is_deeply([pf::ui_plugins::packages::names("$dir/missing")], [], 'no plugins directory');
is(pf::ui_plugins::packages::bundle_status('ok', $dir), 'ok', 'bundle ok');
is(pf::ui_plugins::packages::bundle_status('changed', $dir), 'mismatch', 'bundle changed');
is(pf::ui_plugins::packages::bundle_status('nojs', $dir), 'missing', 'bundle missing');
is(pf::ui_plugins::packages::bundle_status('nobundle', $dir), 'none', 'no bundle');
is(pf::ui_plugins::packages::bundle_status('kit', $dir), 'none', 'no plugin.conf: the code is not declared');
is(pf::ui_plugins::packages::bundle_status('empty', $dir), 'none', 'an empty folder');
is(pf::ui_plugins::packages::bundle_status('x', $dir), 'none', 'a flat file is not read');

# list (the tables and the registrations are not read here)
{
    no warnings 'redefine';
    local *pf::ui_plugins::schema::installed_version = sub { $_[0] eq 'ok' ? '1.0' : undef };
    local *pf::ui_plugins::list = sub { { ok => { name => 'ok', host => 'ok.example', port => 8080 } } };
    my %listed = map { $_->{name} => $_ } @{ pf::ui_plugins::packages::list(conf_dir => $dir) };
    is_deeply([sort keys %listed], [qw(changed empty kit nobundle nojs ok)], 'list: the folders only');
    is_deeply($listed{ok}, { name => 'ok', package => 'packetfence-plugin-ok', version => '1.0', schema => '1.0', registration => 'ok.example:8080', bundle => 'ok' }, 'list: a plugin with tables and UI code');
    is_deeply($listed{empty}, { name => 'empty', package => 'packetfence-plugin-empty', version => undef, schema => undef, registration => undef, bundle => 'none' }, 'list: a plugin without db has no schema version');
    is($listed{kit}{version}, '2.1', 'list: db/VERSION without plugin.conf');
    write_file('kit/db/VERSION', "two\n");
    %listed = map { $_->{name} => $_ } @{ pf::ui_plugins::packages::list(conf_dir => $dir) };
    like($listed{kit}{error}, qr/invalid version "two"/, 'list: an invalid db/VERSION is reported');
}

is(pf::ui_plugins::packages::package_argument('acme'), 'packetfence-plugin-acme', 'a name is a package');
is(pf::ui_plugins::packages::package_argument('packetfence-plugin-acme'), 'packetfence-plugin-acme', 'a package name');
write_file('packetfence-plugin-acme_1.0-1_all.deb', '');
is(pf::ui_plugins::packages::package_argument("$dir/packetfence-plugin-acme_1.0-1_all.deb"), "$dir/packetfence-plugin-acme_1.0-1_all.deb", 'a package file');
eval { pf::ui_plugins::packages::package_argument('../acme') };
like($@, qr/not a plugin name/, 'not a name');
eval { pf::ui_plugins::packages::package_argument('acme; rm -rf /') };
like($@, qr/not a plugin name/, 'not a name, not a command');

is_deeply([pf::ui_plugins::packages::install_command('acme', package_manager => 'apt-get')], [qw(apt-get install -y packetfence-plugin-acme)], 'install with apt-get');
is_deeply([pf::ui_plugins::packages::install_command('acme', package_manager => 'dnf')], [qw(dnf install -y packetfence-plugin-acme)], 'install with dnf');
is_deeply([pf::ui_plugins::packages::uninstall_command('acme', package_manager => 'apt-get')], [qw(apt-get remove -y packetfence-plugin-acme)], 'remove with apt-get');
is_deeply([pf::ui_plugins::packages::uninstall_command('acme', package_manager => 'apt-get', purge => 1)], [qw(apt-get purge -y packetfence-plugin-acme)], 'purge with apt-get');
is_deeply([pf::ui_plugins::packages::uninstall_command('acme', package_manager => 'dnf', purge => 1)], [qw(dnf remove -y packetfence-plugin-acme)], 'remove with dnf (purge is a flag)');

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
