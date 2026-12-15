#!/usr/bin/perl

=head1 NAME

ui_plugins

=head1 DESCRIPTION

unit test for pf::ui_plugins: the names of the plugins, their folder and the
address of their service (plugin.conf).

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
use File::Temp qw(tempdir);
use pf::file_paths qw($ui_plugins_conf_dir);
use pf::ui_plugins;

for my $name (qw(acme a kit-a a1 x-), 'a' x 63) {
    is(pf::ui_plugins::valid_name($name), $name, "valid name $name");
}
for my $name ('', 'Acme', '1acme', '-acme', 'kit_a', 'a.b', 'a/b', '../acme', "acme\n", 'a' x 64, 'regular', 'brands') {
    (my $label = $name) =~ s/\n/\\n/g;
    is(pf::ui_plugins::valid_name($name), undef, "invalid name '$label'");
}
is(pf::ui_plugins::valid_name(undef), undef, 'no name');
is(pf::ui_plugins::valid_name(['acme']), undef, 'a name is not a reference');

is(pf::ui_plugins::folder('acme'), "$ui_plugins_conf_dir/acme", 'folder');
is(pf::ui_plugins::folder('../acme'), undef, 'no folder for an invalid name');
is(pf::ui_plugins::folder('regular'), undef, 'no folder for a reserved name');

my $dir = tempdir(CLEANUP => 1);
is(pf::ui_plugins::folder('acme', $dir), "$dir/acme", 'folder in another directory');

sub conf {
    my ($name, $content) = @_;
    mkdir("$dir/$name") if !-d "$dir/$name";
    open(my $fh, '>', "$dir/$name/plugin.conf") or die $!;
    print $fh $content;
    close($fh);
    return pf::ui_plugins::address($name, $dir);
}

for my $case (
    ["host=acme.example\nport=8080\n", 'acme.example', 8080, 'host and port'],
    ["# where the service listens\n\n  host = 10.0.0.1  \nport= 443\n", '10.0.0.1', 443, 'comments, blank lines, spaces'],
    ["port=1\nhost=::1", '::1', 1, 'an IPv6 address, no last newline'],
    ["host=containers-gateway.internal\nport=65535\n", 'containers-gateway.internal', 65535, 'the largest port'],
    ["host=a\r\nport=80\r\n", 'a', 80, 'CRLF'],
) {
    my ($content, $host, $port, $label) = @$case;
    my ($address, $error) = conf('acme', $content);
    is_deeply($address, { host => $host, port => $port }, $label) or diag($error);
    is($error, undef, "$label: no error");
}

for my $case (
    ['', 'no host', 'an empty file'],
    ["host=acme\nport=80\nother=1\n", 'invalid line 3', 'another key'],
    ["host=acme\nport=80\nhost=other\n", 'invalid line 3', 'a key given twice'],
    ["port=80\n", 'no host', 'no host'],
    ["host=\nport=80\n", 'no host', 'an empty host'],
    ["host=acme\n", 'no port', 'no port'],
    ["host=x y\nport=80\n", 'invalid host', 'a host with a space'],
    ["host=http://acme\nport=80\n", 'invalid host', 'a URL'],
    ["host=acme:80\nport=80\n", 'invalid host', 'a host with a port'],
    ["host=-acme\nport=80\n", 'invalid host', 'a host that starts with -'],
    ["host=acme\nport=0\n", 'invalid port', 'port 0'],
    ["host=acme\nport=65536\n", 'invalid port', 'port 65536'],
    ["host=acme\nport=80a\n", 'invalid port', 'a port that is not a number'],
    ["host=acme\nport=-1\n", 'invalid port', 'a negative port'],
    ["[plugin]\nhost=acme\nport=80\n", 'invalid line 1', 'a section'],
    ["host=acme\nport 80\n", 'invalid line 2', 'a line without ='],
) {
    my ($content, $reason, $label) = @$case;
    my ($address, $error) = conf('acme', $content);
    is($address, undef, "refused: $label");
    is($error, $reason, "refused: $label, the reason");
}

mkdir("$dir/empty") or die $!;
is_deeply([pf::ui_plugins::address('empty', $dir)], [undef, 'no plugin.conf'], 'no plugin.conf');
is_deeply([pf::ui_plugins::address('unknown', $dir)], [undef, 'no plugin.conf'], 'no folder');
is_deeply([pf::ui_plugins::address('../acme', $dir)], [undef, 'invalid name'], 'an invalid name');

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
