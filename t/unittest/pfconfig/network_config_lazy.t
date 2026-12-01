#!/usr/bin/perl

=head1 NAME

network_config_lazy

=head1 DESCRIPTION

pfconfig::namespaces::resource::network_config reads its data in build, not in
its constructor: pfconfig::manager creates the namespace on every expire, light
ones included, only to read its child resources, and a light expire must not
parse pf.conf.

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 6;
use Test::NoWarnings;
use pfconfig::manager;
use pfconfig::namespaces::config::Pf;
use pfconfig::namespaces::resource::network_config;

my $pf_builds = 0;
my @touched;
{
    no warnings 'redefine';
    my $build = \&pfconfig::namespaces::config::Pf::build;
    *pfconfig::namespaces::config::Pf::build = sub { $pf_builds++; goto &$build };
    # A light expire only touches the control files: record them instead
    *pfconfig::manager::touch_cache = sub { push @touched, $_[1] };
}

my $manager = pfconfig::manager->new;
# Build what the namespace reads first: a cache miss builds config::Pf too
$manager->get_cache($_) for qw(config::Pf interfaces config::Network resource::clusters_hostname_map config::Cluster);
$pf_builds = 0;

my $namespace = $manager->get_namespace('resource::network_config');
is($pf_builds, 0, 'creating the namespace does not build config::Pf');

my $networks = $namespace->build;
is($pf_builds, 1, 'building the namespace builds config::Pf once');
is_deeply([sort keys %$networks], [sort keys %{$manager->get_cache('config::Network')}], 'every network is built');

$pf_builds = 0;
$manager->expire('config::Cluster', 1);
ok((grep { /^resource::network_config\b/ } @touched), 'a light expire of config::Cluster reaches resource::network_config');
is($pf_builds, 0, 'a light expire of config::Cluster does not build config::Pf');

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
