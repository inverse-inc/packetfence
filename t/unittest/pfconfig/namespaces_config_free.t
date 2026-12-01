#!/usr/bin/perl

=head1 NAME

namespaces_config_free

=head1 DESCRIPTION

pfconfig::namespaces::config::build and pfconfig::namespaces::config::Pf::build
must not keep the parsed conf file in memory: Config::IniFiles caches every
section in _section_cache and each cached section points back to the object,
so without breaking that cycle every rebuild leaks the whole file.

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 6;
use Test::NoWarnings;
use Scalar::Util qw(weaken);
use pf::IniFiles;
use pfconfig::manager;

# Keep a weak reference to every tied pf::IniFiles object
my @tied;
{
    no warnings 'redefine';
    my $tiehash = \&pf::IniFiles::TIEHASH;
    *pf::IniFiles::TIEHASH = sub {
        my $object = $tiehash->(@_);
        push @tied, $object;
        weaken($tied[-1]);
        return $object;
    };
}

sub alive { scalar grep { defined } @tied }

my $manager = pfconfig::manager->new;

my $roles = $manager->get_namespace('config::Roles');
@tied = ();
$roles->build;
is(scalar @tied, 1, 'config::Roles ties roles.conf once');
is(alive(), 0, 'config::Roles frees roles.conf once built');

my $pf = $manager->get_namespace('config::Pf');
@tied = ();
$pf->build;
ok(exists $pf->{_file_cfg}{general}, 'config::Pf keeps _file_cfg for pfcmd checkup');
$pf->build;
is(scalar @tied, 2, 'config::Pf ties pf.conf once per build');
# _file_cfg holds the sections of the last build only
is(alive(), 1, 'config::Pf frees the previous pf.conf on rebuild');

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
