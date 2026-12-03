#!/usr/bin/perl

=head1 NAME

BulkUpdate

=head1 DESCRIPTION

bulk_update commits only when an item changed: a commit rewrites the file,
bumps the configuration version and expires the namespace on the whole
cluster, so a client sending the same content again must not trigger one.

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 45;
use Test::Mojo;
use Utils;
use pf::ConfigStore::Roles;

my ($fh, $filename) = Utils::tempfileForConfigStore("pf::ConfigStore::Roles");

#This test will running last
use Test::NoWarnings;

my $commits = 0;
{
    no warnings 'redefine';
    my $commit = \&pf::ConfigStore::commit;
    *pf::ConfigStore::commit = sub { $commits++; goto &$commit };
}

my $t = Test::Mojo->new('pf::UnifiedApi');
my $url = '/api/v1/config/roles/bulk_update';

sub bulk_update {
    my ($items, $name) = @_;
    $commits = 0;
    $t->patch_ok($url => json => { items => $items })
      ->status_is(200);
    my @status = map { $_->{status} } @{$t->tx->res->json->{items} // []};
    is_deeply(\@status, [ (200) x @$items ], "$name: every item updated");
}

bulk_update([{ id => 'r1', notes => 'bulk notes 1' }], 'change');
is($commits, 1, 'a change is committed');

my $content = do { local (@ARGV, $/) = ($filename); <> };
bulk_update([{ id => 'r1', notes => 'bulk notes 1' }], 'same content');
is($commits, 0, 'the same content is not committed');
is(do { local (@ARGV, $/) = ($filename); <> }, $content, 'the file is not rewritten');

bulk_update([{ id => 'r1', notes => 'bulk notes 1' }, { id => 'r2', notes => 'bulk notes 2' }], 'one unchanged, one changed');
is($commits, 1, 'a change among unchanged items is committed');

# A role as returned by the API, sent back unchanged
$t->get_ok('/api/v1/config/role/r3')
  ->status_is(200);
my $r3 = $t->tx->res->json->{item};
delete $r3->{not_deletable};
# The first time writes the values that come from the defaults (acls_enabled)
bulk_update([{ %$r3 }], 'role sent back as read');
bulk_update([{ %$r3 }], 'role sent back as read again');
is($commits, 0, 'a role sent back as read again is not committed');

# A built-in role gets parent_id= from roles.conf.defaults
$t->get_ok('/api/v1/config/role/guest')
  ->status_is(200);
my $guest = $t->tx->res->json->{item};
delete $guest->{not_deletable};
bulk_update([{ %$guest }], 'built-in role sent back as read');
bulk_update([{ %$guest }], 'built-in role sent back as read again');
is($commits, 0, 'a built-in role sent back as read again is not committed');
bulk_update([{ id => 'guest', notes => $guest->{notes} }], 'built-in role without parent_id');
is($commits, 0, 'a built-in role with the same notes is not committed');

# Numbers in the request are stored as strings in the file
bulk_update([{ id => 'r3', max_nodes_per_pid => 0 }], 'number');
is($commits, 0, 'a number equal to the stored string is not committed');

$commits = 0;
$t->patch_ok($url => json => { items => [{ id => 'r1', notes => 'bulk notes 1' }, { id => 'no_such_role', notes => 'x' }] })
  ->status_is(200)
  ->json_is('/items/0/status', 200)
  ->json_is('/items/1/status', 422);
is($commits, 0, 'an unchanged item next to an unknown id is not committed');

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
