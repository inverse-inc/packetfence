#!/usr/bin/perl

=head1 NAME

FingerbankSelect

=head1 DESCRIPTION

unit test for FingerbankSelect

=cut

use strict;
use warnings;
#
use lib '/usr/local/pf/lib';

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 14;
use pfappserver::Base::Form;
use pfappserver::Form::Field::FingerbankSelect;

{
    package Form::Test;
    use HTML::FormHandler::Moose;
    extends 'pfappserver::Base::Form';
    has_field devices => (
        type => '+pfappserver::Form::Field::FingerbankSelect',
        multiple => 1,
        fingerbank_model => "fingerbank::Model::Device",
        no_options => 1,
    );
    has_field device => (
        type => '+pfappserver::Form::Field::FingerbankSelect',
        fingerbank_model => "fingerbank::Model::Device",
        no_options => 1,
    );
}

#This test will running last
use Test::NoWarnings;

my $unknown = '999999999';

sub process {
    my ($params) = @_;
    my $form = Form::Test->new;
    my $ok = eval { $form->process(params => $params, posted => 1); 1 };
    return ($form, $ok, $@);
}

for my $devices (["1", "5"], ["5"], "5", ["1", "5", "33450"]) {
    my $name = ref $devices ? "[@$devices]" : $devices;
    my ($form, $ok, $error) = process({ devices => $devices });
    ok($ok, "multiple $name does not die") or diag($error);
    ok($ok && !$form->has_errors, "multiple $name is valid") or diag(join(", ", $form->errors));
}

{
    my ($form, $ok, $error) = process({ devices => ["1", $unknown] });
    ok($ok, "multiple with an unknown device does not die") or diag($error);
    my @errors = $ok ? $form->field('devices')->all_errors : ();
    ok((grep { $_ eq "'$unknown' is not found" } @errors), "the unknown device is reported") or diag(join(", ", @errors));
    ok(!(grep { /ARRAY\(/ } @errors), "the error shows the id, not the list") or diag(join(", ", @errors));
}

{
    my ($form) = process({ device => "5" });
    ok(!$form->has_errors, "single 5 is valid") or diag(join(", ", $form->errors));
}

{
    my ($form) = process({ device => $unknown });
    my @errors = $form->field('device')->all_errors;
    ok((grep { $_ eq "'$unknown' is not found" } @errors), "single unknown device is reported") or diag(join(", ", @errors));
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
