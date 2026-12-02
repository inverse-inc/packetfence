#!/usr/bin/perl

=head1 NAME

config_free

=head1 DESCRIPTION

pfconfig::config->new must not keep the parsed pfconfig.conf in memory:
Config::IniFiles caches every section in _section_cache and each cached
section points back to the object, so without breaking that cycle every
pfconfig::config->new (and so every pfconfig::manager->new) leaks the file
and its defaults.

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 9;
use Test::NoWarnings;
use Scalar::Util qw(weaken);
use pf::IniFiles;
use pfconfig::config;
use pfconfig::manager;

# Keep a weak reference to every pf::IniFiles object, tied or not
my @objects;
{
    no warnings 'redefine';
    my $new = \&pf::IniFiles::new;
    *pf::IniFiles::new = sub {
        my $object = $new->(@_);
        push @objects, $object;
        weaken($objects[-1]);
        return $object;
    };
}

sub alive { scalar grep { defined } @objects }

my $expected_general = do {
    my %cfg;
    tie %cfg, 'pf::IniFiles', (
        -file => $pfconfig::constants::CONFIG_FILE_PATH,
        -import => pf::IniFiles->new( -file => $pfconfig::constants::CONFIG_DEFAULTS_FILE_PATH, -envsubst => 1),
        -envsubst => 1,
    );
    my $general = { %{ $cfg{general} } };
    delete tied(%cfg)->{_section_cache};
    $general;
};

@objects = ();
{
    my $config = pfconfig::config->new;
    is(scalar @objects, 2, 'pfconfig::config->new parses pfconfig.conf and its defaults');
    is_deeply($config->section('general'), $expected_general, 'section general holds the file and its defaults');
    is($config->get_proto, $expected_general->{proto} || 'unix', 'get_proto reads the general section');
    is($config->section('no such section'), undef, 'a missing section is undef');
}
is(alive(), 0, 'pfconfig::config frees pfconfig.conf and its defaults');

@objects = ();
pfconfig::config->new->section('general') for 1 .. 3;
is(scalar @objects, 6, 'pfconfig::config->new parses the files on each call');
is(alive(), 0, 'pfconfig::config->new keeps nothing across calls');

@objects = ();
{
    my $manager = pfconfig::manager->new;
}
is(alive(), 0, 'pfconfig::manager->new frees pfconfig.conf and its defaults');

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
