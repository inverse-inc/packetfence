#!/usr/bin/perl

=head1 NAME

FieldsToMask

=head1 DESCRIPTION

Check that the Password fields of the forms used by the auditable API
controllers are in the fields_to_mask list of the controller.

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

use pf::UnifiedApi;
use pf::UnifiedApi::OpenAPI::Generator::Config;
use Test::More;

#This test will running last
use Test::NoWarnings;

our %MASKED_FIELD_TYPES = map { $_ => 1 } qw(Password ObfuscatedText PathUpload);

# Fields that are not of a masked type but must be masked
our %EXTRA_FIELDS = (
    'Config::Bases'                 => [qw(token)],
    'Config::ConnectionProfiles'    => [qw(default_psk_key)],
    'Config::Connectors'            => [qw(secret)],
    'Config::Domains'               => [qw(machine_account_password)],
    'Config::FingerbankSettings'    => [qw(api_key)],
    'Config::MaintenanceTasks'      => [qw(kakfa_pass)],
    'Config::Provisionings'         => [qw(access_token applicationSecret api_token passcode private_key service_account)],
    'Config::Radiusd::FastProfiles' => [qw(pac_opaque_key)],
    'Config::SSLCertificates'       => [qw(key private_key_password)],
    'Config::Sources'               => [qw(api_key auth_token client_secret identity_token secret secret_key)],
    'Config::SwitchGroups'          => [qw(SNMPCommunityRead SNMPCommunityWrite SNMPCommunityTrap)],
    'Config::Switches'              => [qw(SNMPCommunityRead SNMPCommunityWrite SNMPCommunityTrap)],
    'Users'                         => [qw(password psk)],
    'WrixLocations'                 => [qw(WEP_Key)],
);

my $app = pf::UnifiedApi->new;
my %controllers;
walk($app->routes, \%controllers);

my @tests;
for my $name (sort keys %controllers) {
    my $class = "pf::UnifiedApi::Controller::$name";
    eval "require $class" or die "Cannot load $class: $@";
    my %fields = map { $_ => 1 } @{ $EXTRA_FIELDS{$name} // [] };
    if ($class->can('form_class') || $class->can('type_lookup')) {
        my $controller = $class->new(app => $app);
        for my $form (pf::UnifiedApi::OpenAPI::Generator::Config::buildForms($controller)) {
            find_fields($_, \%fields) for $form->fields;
        }
    }

    push @tests, map { [$name, $class, $_] } sort keys %fields;
}

plan tests => scalar @tests + 1;

for my $test (@tests) {
    my ($name, $class, $field) = @$test;
    if ($field =~ /\./) {
        fail("$name: $field is in a sub field, only top level fields are masked");
        next;
    }

    my $request = { $field => 'value', items => [ { $field => 'value' } ] };
    $class->cleanup_audit_record_request($request);
    ok(
        $request->{$field} ne 'value' && $request->{items}[0]{$field} ne 'value',
        "$name: $field is masked",
    );
}

=head2 find_fields

Add the full name of the fields of a masked type

=cut

sub find_fields {
    my ($field, $fields) = @_;
    if ($MASKED_FIELD_TYPES{$field->type}) {
        $fields->{$field->full_name} = 1;
    }

    if ($field->can('fields')) {
        find_fields($_, $fields) for $field->fields;
    }
}

=head2 walk

Find the controllers with an auditable route

=cut

sub walk {
    my ($route, $controllers) = @_;
    my $to = $route->to;
    my $controller = $to->{controller};
    my $parent = $route->parent;
    while (!defined ($controller) && defined $parent) {
        $controller = $parent->to->{controller};
        $parent = $parent->parent;
    }

    if ($controller && $to->{auditable}) {
        $controllers->{$controller} = 1;
    }

    walk($_, $controllers) for @{$route->children};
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
