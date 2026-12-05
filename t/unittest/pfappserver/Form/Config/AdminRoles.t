#!/usr/bin/perl

=head1 NAME

AdminRoles

=cut

=head1 DESCRIPTION

unit test for AdminRoles

=cut

use strict;
use warnings;
#
BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}
our @INVALID_INPUT;

BEGIN {
    @INVALID_INPUT = (
        {
            in  => {},
            msg => "Empty input",
        },
        {
            in  => { id => 'bob' },
            msg => "Only ID",
        },
        {
            in  => { description => 'bob' },
            msg => "Only description",
        },
        {
            in  => { garbage => 'bob' },
            msg => "Garbage input",
        },
    );
}

use pfappserver::Form::Config::AdminRoles;

# Options_actions merges plugin-declared roles returned by the Go-side
# /api/v1/plugins/admin_roles endpoint. Monkey-patch the unified-API
# client to assert (a) plugin roles land in the output under a source
# optgroup; (b) the dropdown dedupes against the core set; (c) a thrown
# UA (api-frontend down) falls back cleanly to the core set alone.
my $stub_response;
my $stub_should_die;
{
    no warnings 'redefine';
    require pf::api::unifiedapiclient;
    *pf::api::unifiedapiclient::call = sub {
        die "stubbed api-frontend outage\n" if $stub_should_die;
        return $stub_response;
    };
}

use Test::More tests => 3 + 6 + scalar @INVALID_INPUT;

#This test will running last
use Test::NoWarnings;

my $form  = pfappserver::Form::Config::AdminRoles->new();
#This is the first test
ok ($form, "Create a new form");

ok (ref $form->roles eq 'ARRAY', "Roles attribute is set");


{

    for my $test (@INVALID_INPUT) {
        $form = pfappserver::Form::Config::AdminRoles->new();
        $form->process(params => $test->{in}, posted => 1);
        ok($form->has_errors(), $test->{msg});
    }
}

# options_actions() + plugin-declared roles
{
    # Happy path: one plugin declares two roles, one of which already
    # exists as a core action (dedupe wins, keeps core group).
    $stub_response   = { items => [
        { role => 'PULP_READ',   source => 'pfconnector' },
        { role => 'SYSTEM_READ', source => 'pfconnector' },
    ] };
    $stub_should_die = 0;
    my $opts = $form->options_actions;
    my %groups = map { $_->{group} => $_ } @$opts;
    ok(exists $groups{'pfconnector'}, "plugin optgroup surfaced");
    my @plugin_vals = map { $_->{value} } @{ $groups{'pfconnector'}{options} };
    ok((grep { $_ eq 'PULP_READ' } @plugin_vals), "novel role PULP_READ appears under plugin optgroup");
    ok(!(grep { $_ eq 'SYSTEM_READ' } @plugin_vals),
        "SYSTEM_READ not duplicated under plugin optgroup (deduped against core)");

    # Fail-open: UA throws (api-frontend down), core roles still render.
    $stub_should_die = 1;
    $opts = $form->options_actions;
    %groups = map { $_->{group} => $_ } @$opts;
    ok(!exists $groups{'pfconnector'}, "ua throw: no plugin optgroup");
    my $sys_group = $groups{'SYSTEM'};
    ok($sys_group, "ua throw: core SYSTEM group still present");
    ok((grep { $_->{value} eq 'SYSTEM_READ' } @{$sys_group->{options}}),
        "ua throw: SYSTEM_READ still present under core group");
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

