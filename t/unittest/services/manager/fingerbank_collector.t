#!/usr/bin/perl

=head1 NAME

fingerbank_collector

=head1 DESCRIPTION

unit test for pf::services::manager::fingerbank_collector

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 6;
use Test::NoWarnings;

use_ok('pf::services::manager::fingerbank_collector');

my $sources = \&pf::services::manager::fingerbank_collector::flow_proxy_sources;

my $sections = {
    DEFAULT => [
        { host => 'pf1', management_ip => '192.0.2.11' },
        { host => 'pf2', management_ip => '192.0.2.12' },
        { management_ip => '192.0.2.10' },
    ],
    DC2 => [
        { host => 'pf4', management_ip => '198.51.100.11' },
        { host => 'pf5', management_ip => '' },
        { host => 'pf6' },
        undef,
        { management_ip => '198.51.100.10' },
        { management_ip => '192.0.2.10' },
        { host => 'pf7', management_ip => 'not-an-ip' },
    ],
};

is_deeply(
    [ $sources->(1, $sections) ],
    [ '192.0.2.10', '192.0.2.11', '192.0.2.12', '198.51.100.10', '198.51.100.11' ],
    "The management IP of every server and the virtual IP of every zone, once each, without the invalid ones",
);

is_deeply([ $sources->(0, $sections) ], [], "Nothing outside a cluster");
is_deeply([ $sources->(1, {}) ], [], "Nothing for a cluster without sections");
is_deeply([ $sources->(1, undef) ], [], "Nothing when the sections are missing");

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
