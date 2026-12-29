#!/usr/bin/perl

=head1 NAME

synced_file_path

=head1 DESCRIPTION

The paths accepted by the file synchronization methods of pf::api

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 18;
use Test::NoWarnings;

use pf::api;
use pf::file_paths qw($conf_dir $install_dir $captiveportal_profile_templates_path);

my @accepted = (
    "$conf_dir/pf.conf",
    "$conf_dir/ssl/server.pem",
    "$conf_dir/uploads/sources/id_file",
    "$install_dir/raddb/certs/server.key",
    "$captiveportal_profile_templates_path/default/logo.png",
);

for my $path (@accepted) {
    ok( eval { pf::api::assert_synced_file_path($path) }, "$path is accepted" );
}

my @refused = (
    undef,
    '',
    'pf.conf',
    '/etc/passwd',
    $conf_dir,
    "$conf_dir/",
    "$conf_dir/../lib/pf/api.pm",
    "${conf_dir}uration/pf.conf",
    "$install_dir/raddb/radiusd.conf",
    [ "$conf_dir/pf.conf" ],
);

for my $path (@refused) {
    ok( !eval { pf::api::assert_synced_file_path($path) }, ( defined $path ? "'$path'" : 'undef' ) . " is refused" );
}

for my $args ( [ '/etc', "$captiveportal_profile_templates_path/copy" ], [ "$captiveportal_profile_templates_path/default", '/tmp/copy' ] ) {
    ok( !eval { pf::api->copy_directory(@$args); 1 }, "copy_directory refuses $args->[0] to $args->[1]" );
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
