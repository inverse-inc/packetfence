#!/usr/bin/perl

=head1 NAME

schema

=head1 DESCRIPTION

unit test for pf::ui_plugins::schema, the database tables of the packages
installed on top of PacketFence: the descriptor, the files of a schema
directory and the plan, with the folder of a package "acme" written in a
temporary directory. Running the files of a package against MariaDB needs the root
user of a database: not done here.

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
use File::Path qw(make_path);
use File::Temp qw(tempdir);
use pf::ui_plugins::schema;

# a package "acme": its folder in $data/conf, its schema files in $acme
my $data = tempdir(CLEANUP => 1);
my $acme = "$data/conf/acme/db";
make_path($acme);
sub write_file {
    my ($file, $content) = @_;
    open(my $fh, '>', $file) or die "$file: $!";
    print $fh $content;
    close($fh);
}
write_file("$acme/VERSION", "1.2\n");
write_file("$acme/$_", "-- $_\n") for qw(install.sql upgrade-1.0-1.1.sql upgrade-1.1-1.2.sql teardown.sql);
# a package "kit" without tables: no db directory
make_path("$data/conf/kit");
write_file("$data/conf/kit/plugin.conf", "[bundle]\nsha256=" . ('0' x 64) . "\n");
# a file of the former flat layout is not a package
write_file("$data/conf/x.conf", "[plugin]\nversion=1.0\nschema_dir=$acme\n");

# version_int
is(pf::ui_plugins::schema::version_int('1.2'), 1 << 16 | 2 << 8, 'version 1.2');
ok(pf::ui_plugins::schema::version_int('1.10') > pf::ui_plugins::schema::version_int('1.9'), '1.10 is after 1.9');
is(pf::ui_plugins::schema::version_int($_), undef, "invalid version '$_'") for ('1', '1.2.3', 'a.b', '1.256', '', '1.01', '01.1', '1.00');

# descriptor
my $descriptor = pf::ui_plugins::schema::descriptor('acme', "$data/conf");
is_deeply($descriptor, { name => 'acme', version => '1.2', version_int => 1 << 16 | 2 << 8, schema_dir => $acme }, 'descriptor of acme');
is_deeply(pf::ui_plugins::schema::descriptor('kit', "$data/conf"), { name => 'kit', version => undef, version_int => undef, schema_dir => undef }, 'descriptor of a package without tables');
eval { pf::ui_plugins::schema::descriptor('missing', "$data/conf") };
like($@, qr/no plugin folder/, 'no folder');
eval { pf::ui_plugins::schema::descriptor('x', "$data/conf") };
like($@, qr/no plugin folder/, 'a flat file is not a folder');
eval { pf::ui_plugins::schema::descriptor('../acme', "$data/conf") };
like($@, qr/invalid name/, 'a name is a URL segment');
my $dir = tempdir(CLEANUP => 1);
make_path("$dir/bad/db");
eval { pf::ui_plugins::schema::descriptor('bad', $dir) };
like($@, qr{no \Q$dir\E/bad/db/VERSION}, 'db without VERSION');
for my $case (
    ["1\n", 'version X.Y'],
    ["", 'an empty VERSION'],
    ["1.256\n", 'a version out of range'],
    ["1.0\n1.1\n", 'one line only'],
    ["v1.0\n", 'the version alone'],
) {
    my ($content, $name) = @$case;
    write_file("$dir/bad/db/VERSION", $content);
    eval { pf::ui_plugins::schema::descriptor('bad', $dir) };
    like($@, qr/invalid version/, "VERSION: $name");
}
write_file("$dir/bad/db/VERSION", "1.0");
is(pf::ui_plugins::schema::descriptor('bad', $dir)->{version}, '1.0', 'VERSION without a newline');

# schema_files
my $files = pf::ui_plugins::schema::schema_files($acme);
is($files->{install}, "$acme/install.sql", 'install file');
is_deeply({ map { $_ => $files->{upgrade}{$_}[0] } keys %{$files->{upgrade}} }, { '1.0' => '1.1', '1.1' => '1.2' }, 'upgrade files');
is($files->{teardown}, "$acme/teardown.sql", 'teardown file');
write_file("$dir/bad/db/acme-schema-1.0.sql", "-- former name\n");
is_deeply(pf::ui_plugins::schema::schema_files("$dir/bad/db"), { install => undef, upgrade => {}, teardown => undef }, 'a schema file named after the package and its version is not read');

# plan
sub steps { [ map { [ (split(m{/}, $_->[0]))[-1], $_->[1] ] } pf::ui_plugins::schema::plan('acme', @_, $files) ] }
is_deeply(steps(undef, '1.2'), [['install.sql', '1.2']], 'fresh install: install.sql, at the version of VERSION');
is_deeply(steps('1.0', '1.2'), [['upgrade-1.0-1.1.sql', '1.1'], ['upgrade-1.1-1.2.sql', '1.2']], 'upgrade 1.0 to 1.2');
is_deeply(steps('1.1', '1.2'), [['upgrade-1.1-1.2.sql', '1.2']], 'upgrade 1.1 to 1.2');
is_deeply(steps('1.2', '1.2'), [], 'up to date');
eval { pf::ui_plugins::schema::plan('acme', undef, '1.0', pf::ui_plugins::schema::schema_files("$dir/bad/db")) };
like($@, qr/no install\.sql to install version 1\.0 of acme/, 'fresh install without install.sql');
eval { steps('1.2', '1.0') };
like($@, qr/newer than the package/, 'the database is newer than the package');
eval { steps('0.9', '1.2') };
like($@, qr/no upgrade-0\.9-/, 'a missing upgrade');
eval { steps('1.0', '1.1') };
is($@, '', 'an upgrade stops at the package version');

# installed_version and check, against the test database
use pf::dal::plugin_version;
pf::dal::plugin_version->remove_items(-where => { name => 'acme' });
is(pf::ui_plugins::schema::installed_version('acme'), undef, 'not installed');
my ($ok, $message) = pf::ui_plugins::schema::check('acme', conf_dir => "$data/conf");
ok(!$ok, 'check: not installed');
like($message, qr/not installed/, 'check: not installed message');
pf::dal::plugin_version->create({ name => 'acme', id => 1 << 16, version => '1.0' });
pf::dal::plugin_version->create({ name => 'acme', id => 1 << 16 | 1 << 8, version => '1.1' });
is(pf::ui_plugins::schema::installed_version('acme'), '1.1', 'the latest version');
($ok, $message) = pf::ui_plugins::schema::check('acme', conf_dir => "$data/conf");
ok(!$ok, 'check: behind the package');
like($message, qr/pfcmd plugin schema apply acme/, 'check: behind the package message');
pf::dal::plugin_version->create({ name => 'acme', id => 1 << 16 | 2 << 8, version => '1.2' });
($ok) = pf::ui_plugins::schema::check('acme', conf_dir => "$data/conf");
ok($ok, 'check: at the package version');
pf::dal::plugin_version->create({ name => 'acme', id => 1 << 16 | 3 << 8, version => '1.3' });
($ok, $message) = pf::ui_plugins::schema::check('acme', conf_dir => "$data/conf");
ok(!$ok, 'check: newer than the package');
like($message, qr/newer than the package/, 'check: newer than the package message');
pf::dal::plugin_version->remove_items(-where => { name => 'acme' });

# a package without tables: nothing to check, nothing to apply
($ok, $message) = pf::ui_plugins::schema::check('kit', conf_dir => "$data/conf");
ok($ok, 'check: no tables');
like($message, qr/kit has no tables/, 'check: no tables message');
is_deeply([pf::ui_plugins::schema::apply('kit', conf_dir => "$data/conf")], [], 'apply: no tables, nothing applied');
($ok, $message) = pf::ui_plugins::schema::check('x', conf_dir => "$data/conf");
ok(!$ok, 'check: no folder');
like($message, qr/no plugin folder/, 'check: no folder message');
write_file("$dir/bad/db/VERSION", "one\n");
($ok, $message) = pf::ui_plugins::schema::check('bad', conf_dir => $dir);
ok(!$ok, 'check: an invalid VERSION');
like($message, qr/invalid version "one"/, 'check: an invalid VERSION message');

# apply, with the client and the database replaced: install.sql on a fresh
# database, the upgrade files from the installed version to VERSION
{
    no warnings 'redefine';
    my ($installed, @ran);
    local $pf::file_paths::ui_plugins_var_dir = "$data/var";
    local $pf::ui_plugins::schema::ui_plugins_var_dir = "$data/var";
    local *pf::ui_plugins::schema::installed_version = sub { $installed };
    local *pf::ui_plugins::schema::connection = sub { () };
    local *pf::ui_plugins::schema::_lock = sub { undef };
    local *pf::ui_plugins::schema::run_file = sub {
        my ($file) = @_;
        push @ran, (split(m{/}, $file))[-1];
        $installed = $file =~ /upgrade-[0-9.]+-([0-9.]+)\.sql\z/ ? $1 : '1.2';
    };
    is_deeply([pf::ui_plugins::schema::apply('acme', conf_dir => "$data/conf")], ['1.2'], 'apply: a fresh install reaches VERSION');
    is_deeply(\@ran, ['install.sql'], 'apply: a fresh install runs install.sql');
    ok(-f "$data/var/acme/teardown.sql", 'apply: teardown.sql is kept for the purge');
    is(pf::ui_plugins::schema::_teardown_file('acme', "$data/conf"), "$acme/teardown.sql", 'drop: the teardown.sql of the folder');
    is(pf::ui_plugins::schema::_teardown_file('acme', $dir), "$data/var/acme/teardown.sql", 'drop: the copy kept, once the folder is gone');
    is(pf::ui_plugins::schema::_teardown_file('kit', "$data/conf"), undef, 'drop: no teardown.sql without tables');
    {
        # a plugin without tables: nothing to drop, and it is not an error
        # (the purge of its package); with tables recorded and no
        # teardown.sql, it is one
        my $saved = $installed;
        ($installed, @ran) = (undef);
        ok(eval { pf::ui_plugins::schema::drop('kit', conf_dir => "$data/conf", force => 1) }, 'drop: nothing to drop without tables') or diag($@);
        is_deeply(\@ran, [], 'drop: without tables, no file is run');
        $installed = '1.0';
        eval { pf::ui_plugins::schema::drop('kit', conf_dir => "$data/conf", force => 1) };
        like($@, qr/no teardown\.sql for kit/, 'drop: tables recorded and no teardown.sql is an error');
        ($installed, @ran) = ($saved);
    }
    ($installed, @ran) = ('1.0');
    is_deeply([pf::ui_plugins::schema::apply('acme', conf_dir => "$data/conf")], ['1.1', '1.2'], 'apply: an upgrade walks to VERSION');
    is_deeply(\@ran, ['upgrade-1.0-1.1.sql', 'upgrade-1.1-1.2.sql'], 'apply: an upgrade runs the upgrade files');
    @ran = ();
    is_deeply([pf::ui_plugins::schema::apply('acme', conf_dir => "$data/conf")], [], 'apply: up to date');
    is_deeply(\@ran, [], 'apply: up to date runs nothing');
    unlink("$acme/install.sql") or die $!;
    $installed = undef;
    eval { pf::ui_plugins::schema::apply('acme', conf_dir => "$data/conf") };
    like($@, qr/no install\.sql/, 'apply: a fresh install without install.sql');
    unlink("$acme/VERSION") or die $!;
    eval { pf::ui_plugins::schema::apply('acme', conf_dir => "$data/conf") };
    like($@, qr/no \Q$acme\E\/VERSION/, 'apply: db without VERSION');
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
