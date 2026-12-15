#!/usr/bin/perl -T

=head1 NAME

taint

=head1 DESCRIPTION

unit test for pf::ui_plugins and pf::ui_plugins::packages in taint mode, as
pfcmd runs them: the names of the folders and what is read from their files
are untainted once checked, before they are printed or used in file names.

=cut

use strict;
use warnings;
# no setup_test_config: these functions read no configuration, and
# PERL5LIB is ignored in taint mode
use lib qw(/usr/local/pf/lib /usr/local/pf/lib_perl/lib/perl5);

use Test::More;
use File::Temp qw(tempdir);
use Scalar::Util qw(tainted);
use pf::ui_plugins;
use pf::ui_plugins::packages;

my $dir = tempdir(CLEANUP => 1);

# a value as it comes from outside (the command line, a file): tainted
sub from_outside {
    my ($value) = @_;
    open(my $fh, '>', "$dir/value") or die $!;
    print $fh $value;
    close($fh);
    open($fh, '<', "$dir/value") or die $!;
    my $read = <$fh>;
    close($fh);
    return $read;
}

ok(${^TAINT}, 'taint mode');
ok(tainted(from_outside('acme')), 'a value from outside is tainted');

my $name = pf::ui_plugins::valid_name(from_outside('acme'));
is($name, 'acme', 'valid_name returns the name');
ok(!tainted($name), 'valid_name: untainted');
is(pf::ui_plugins::valid_name(from_outside('../acme')), undef, 'valid_name: refused');
my $folder = pf::ui_plugins::folder(from_outside('acme'), "$dir/plugins.d");
ok(!tainted($folder), 'folder: untainted');

# what pfcmd plugin list prints comes from the names of the folders and from
# their files: untainted once checked (a tainted width in the format of
# printf is fatal in taint mode)
mkdir("$dir/plugins.d") or die $!;
mkdir("$dir/plugins.d/$_") or die $! for qw(acme other bad);
sub write_file {
    my ($file, $content) = @_;
    open(my $fh, '>', "$dir/plugins.d/$file") or die $!;
    print $fh $content;
    close($fh);
}
write_file('acme/plugin.conf', "host=acme.example\nport=8443\n");
write_file('acme/manifest.json', '{"id":"acme"}');
write_file('acme/bundle.js', '');
write_file('acme/ca.pem', '');
write_file('bad/plugin.conf', "host=x y\nport=1\n");
write_file('bad/manifest.json', '{');

my @names = pf::ui_plugins::packages::names("$dir/plugins.d");
is_deeply(\@names, [qw(acme bad other)], 'names');
ok(!grep({ tainted($_) } @names), 'names: untainted');

my ($address, $error) = pf::ui_plugins::address('acme', "$dir/plugins.d");
is_deeply($address, { host => 'acme.example', port => 8443 }, 'the address of plugin.conf');
ok(!tainted($address->{host}) && !tainted($address->{port}), 'the address of plugin.conf: untainted');
($address, $error) = pf::ui_plugins::address('bad', "$dir/plugins.d");
is($error, 'invalid host', 'an invalid plugin.conf');
ok(!tainted($error), 'the reason: untainted');

my $list = pf::ui_plugins::packages::list(conf_dir => "$dir/plugins.d");
is(scalar @$list, 3, 'list');
my @values = map { my $p = $_; map { $p->{$_} // '-' } qw(name address manifest ui ca) } @$list;
ok(!grep({ tainted($_) } @values), 'the listed values: untainted');
my $printed = eval { sprintf('%-' . length(join('', @values)) . 's', 'x') };
is($@, '', 'the listed values can size a format');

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
