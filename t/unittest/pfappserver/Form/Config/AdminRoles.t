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

use pf::constants::admin_roles qw(@ADMIN_ACTIONS);

our @VALID_ACTIONS;
our @INVALID_ACTIONS;

BEGIN {
    # core actions, and the actions an admin UI plugin ships
    @VALID_ACTIONS = (
        ['SYSTEM_READ'],
        ['PLUGIN_WIDGETS_READ'],
        ['PLUGIN_KIT_A_RUNTESTS'],
        # the ids kit--a, kit_ and a-_b
        ['PLUGIN_KIT__A_READ'],
        ['PLUGIN_KIT__READ'],
        ['PLUGIN_A__B_READ'],
        ['SYSTEM_READ', 'PLUGIN_A1_B2', 'PLUGIN_' . ('A' x 63) . '_' . ('B' x 32)],
    );
    @INVALID_ACTIONS = (
        ['ALL'],
        ['ALL_PF_ONLY'],
        ['NONE'],
        ['plugin_widgets_read'],
        ['PLUGIN_WIDGETS READ'],
        ['PLUGIN_WIDGETS_READ,SYSTEM_READ'],
        ["PLUGIN_WIDGETS_READ\nactions=ALL"],
        ['PLUGIN-WIDGETS-READ'],
        ['SYSTEM_READ', 'ALL'],
        ['PLUGIN_' . ('A' x 130)],
        # neither a core action nor the action of a plugin
        ['WIDGETS_READ'],
        ['WIDGETS'],
        ['PLUGIN'],
        ['PLUGIN_'],
        ['PLUGIN_WIDGETS'],
        ['PLUGIN_WIDGETS_'],
        ['PLUGIN__READ'],
        ['PLUGIN_1KIT_READ'],
        ['PLUGIN_KIT_READ_'],
        ['XPLUGIN_WIDGETS_READ'],
        # asked by api-aaa on a path of the API, held by no role
        ['REPORTS_DELETE'],
        ['CONFIGURATION_MAIN_DELETE'],
        ['PFCRON_DELETE'],
        ['PFTEST_READ'],
        ['ADMIN_API_AUDIT_LOG_UPDATE'],
        ['SYSTEM_READ', 'REPORTS_CREATE'],
    );
}

use Test::More tests => 5 + scalar @INVALID_INPUT + scalar @VALID_ACTIONS + scalar @INVALID_ACTIONS;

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

{
    my @invalid = grep { !pfappserver::Form::Config::AdminRoles::check_action($_) } @ADMIN_ACTIONS;
    is_deeply(\@invalid, [], "Every core action is a valid action");

    for my $actions (@VALID_ACTIONS) {
        $form = pfappserver::Form::Config::AdminRoles->new();
        $form->process(params => { id => 'bob', description => 'bob', actions => $actions }, posted => 1);
        ok(!$form->has_errors(), "Valid actions @$actions")
            or diag(join(", ", map { $_->name . ": " . join(" ", @{ $_->errors }) } $form->error_fields));
    }

    for my $actions (@INVALID_ACTIONS) {
        $form = pfappserver::Form::Config::AdminRoles->new();
        $form->process(params => { id => 'bob', description => 'bob', actions => $actions }, posted => 1);
        (my $shown = "@$actions") =~ s/\n/\\n/g;
        ok((grep { $_->full_name =~ /^actions\.\d+$/ } $form->error_fields), "Invalid actions " . substr($shown, 0, 40));
    }

    # the options offered are the core actions
    my %offered = map { $_->{value} => 1 } map { @{ $_->{options} } } @{ $form->field('actions.0')->options };
    is_deeply([ sort keys %offered ], [ sort @ADMIN_ACTIONS ], "The options are the core actions");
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

