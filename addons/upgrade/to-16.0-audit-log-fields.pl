#!/usr/bin/perl

=head1 NAME

addons/upgrade/to-16.0-audit-log-fields.pl

=cut

=head1 DESCRIPTION

Apply the current fields_to_mask lists of the API controllers to the
requests already stored in admin_api_audit_log.

=cut

use strict;
use warnings;
use lib qw(/usr/local/pf/lib /usr/local/pf/lib_perl/lib/perl5 /usr/local/pf/html/pfappserver/lib);
use pf::util;
use pf::error qw(is_error);
use pf::dal::admin_api_audit_log;
use pf::UnifiedApi::Controller::Config::Bases;
use pf::UnifiedApi::Controller::Config::Clouds;
use pf::UnifiedApi::Controller::Config::ConnectionProfiles;
use pf::UnifiedApi::Controller::Config::Connectors;
use pf::UnifiedApi::Controller::Config::Domains;
use pf::UnifiedApi::Controller::Config::MaintenanceTasks;
use pf::UnifiedApi::Controller::Config::Mfas;
use pf::UnifiedApi::Controller::Config::PkiProviders;
use pf::UnifiedApi::Controller::Config::Provisionings;
use pf::UnifiedApi::Controller::Config::Radiusd::FastProfiles;
use pf::UnifiedApi::Controller::Config::SSLCertificates;
use pf::UnifiedApi::Controller::Config::Sources;
use pf::UnifiedApi::Controller::Config::Switches;
use pf::UnifiedApi::Controller::Users;
use pf::UnifiedApi::Controller::WrixLocations;
use Mojo::JSON qw(encode_json decode_json);
run_as_pf();

# URL prefix => controller with the fields_to_mask list for these URLs
my @CONTROLLERS = (
    '/api/v1/config/base'                 => 'Config::Bases',
    '/api/v1/config/cloud'                => 'Config::Clouds',
    '/api/v1/config/connection_profile'   => 'Config::ConnectionProfiles',
    '/api/v1/config/connector'            => 'Config::Connectors',
    '/api/v1/config/domain'               => 'Config::Domains',
    '/api/v1/config/radiusd/fast_profile' => 'Config::Radiusd::FastProfiles',
    '/api/v1/config/maintenance_task'     => 'Config::MaintenanceTasks',
    '/api/v1/config/mfa'                  => 'Config::Mfas',
    '/api/v1/config/pki_provider'         => 'Config::PkiProviders',
    '/api/v1/config/provisioning'         => 'Config::Provisionings',
    '/api/v1/config/source'               => 'Config::Sources',
    '/api/v1/config/ssl_certificate'      => 'Config::SSLCertificates',
    '/api/v1/config/switch'               => 'Config::Switches',
    '/api/v1/user'                        => 'Users',
    '/api/v1/wrix_location'               => 'WrixLocations',
);

my $updated = 0;
my $errors = 0;
while (my ($prefix, $name) = splice(@CONTROLLERS, 0, 2)) {
    my $controller = "pf::UnifiedApi::Controller::$name";
    my ($status, $iter) = pf::dal::admin_api_audit_log->search(
        -columns => [qw(id request)],
        -where   => {
            url => { -like => "$prefix%" },
        },
        -with_class => undef,
    );

    if (is_error($status)) {
        print("Error searching admin_api_audit_log for $prefix\n");
        $errors++;
        next;
    }

    while (my $row = $iter->next) {
        my $request = eval { decode_json($row->{request}) };
        next unless ref($request) eq 'HASH';
        my $before = encode_json($request);
        $controller->cleanup_audit_record_request($request);
        my $after = encode_json($request);
        next if $before eq $after;
        my ($s) = pf::dal::admin_api_audit_log->update_items(
            -set   => { request => $after },
            -where => { id => $row->{id} },
        );
        if (is_error($s)) {
            print("Error updating admin_api_audit_log id $row->{id}\n");
            $errors++;
            next;
        }
        $updated++;
    }
}

print("Updated $updated admin_api_audit_log row(s)\n");
exit($errors ? 1 : 0);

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
