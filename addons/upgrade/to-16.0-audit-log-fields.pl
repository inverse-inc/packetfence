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
use Mojo::JSON qw(encode_json decode_json);

# Controllers that could not be loaded
our %LOAD_ERRORS;

# Load the controllers before run_as_pf, without stopping the upgrade if one fails
BEGIN {
    for my $name (qw(
        Config::Bases Config::Clouds Config::ConnectionProfiles Config::Connectors
        Config::Domains Config::MaintenanceTasks Config::Mfas Config::PkiProviders
        Config::Provisionings Config::Radiusd::FastProfiles Config::SSLCertificates
        Config::Sources Config::Switches Users WrixLocations
    )) {
        my $controller = "pf::UnifiedApi::Controller::$name";
        eval "require $controller; 1" or $LOAD_ERRORS{$controller} = $@;
    }
}

run_as_pf();

# URL LIKE pattern => controller with the fields_to_mask list for these URLs
my @CONTROLLERS = (
    '/api/v1/config/base%'                  => 'Config::Bases',
    '/api/v1/config/cloud%'                 => 'Config::Clouds',
    '/api/v1/config/connection_profile%'    => 'Config::ConnectionProfiles',
    '/api/v1/config/connector%'             => 'Config::Connectors',
    '/api/v1/config/domain/%'               => 'Config::Domains',
    '/api/v1/config/domains/%'              => 'Config::Domains',
    '/api/v1/config/domains'                => 'Config::Domains',
    '/api/v1/config/radiusd/fast_profile%'  => 'Config::Radiusd::FastProfiles',
    '/api/v1/config/maintenance_task%'      => 'Config::MaintenanceTasks',
    '/api/v1/config/mfa%'                   => 'Config::Mfas',
    '/api/v1/config/pki_provider%'          => 'Config::PkiProviders',
    '/api/v1/config/provisioning%'          => 'Config::Provisionings',
    '/api/v1/config/source%'                => 'Config::Sources',
    '/api/v1/config/ssl_certificate%'       => 'Config::SSLCertificates',
    '/api/v1/config/switch%'                => 'Config::Switches',
    '/api/v1/user%'                         => 'Users',
    '/api/v1/wrix_location%'                => 'WrixLocations',
);

my $updated = 0;
my $errors = 0;
while (my ($pattern, $name) = splice(@CONTROLLERS, 0, 2)) {
    my $controller = "pf::UnifiedApi::Controller::$name";
    if (exists $LOAD_ERRORS{$controller}) {
        print("Error loading $controller: $LOAD_ERRORS{$controller}\n");
        $errors++;
        next;
    }

    my ($status, $iter) = eval {
        pf::dal::admin_api_audit_log->search(
            -columns => [qw(id request)],
            -where   => {
                url => { -like => $pattern },
            },
            -with_class => undef,
        );
    };

    if (!defined $status || is_error($status)) {
        print("Error searching admin_api_audit_log for $pattern: " . ($@ || "status $status") . "\n");
        $errors++;
        next;
    }

    while (my $row = $iter->next) {
        my $ok = eval {
            update_row($controller, $row);
            1;
        };
        if (!$ok) {
            print("Error updating admin_api_audit_log id $row->{id}: $@\n");
            $errors++;
        }
    }
}

print("Updated $updated admin_api_audit_log row(s)\n");
if ($errors) {
    print("$errors error(s), the other rows were updated\n");
}

# Do not stop the upgrade for the audit log
exit 0;

=head2 update_row

Apply the fields_to_mask list of the controller to the request of the row

=cut

sub update_row {
    my ($controller, $row) = @_;
    my $request = eval { decode_json($row->{request}) };
    return unless ref($request) eq 'HASH';
    my $before = encode_json($request);
    if (exists $request->{items} && ref($request->{items}) ne 'ARRAY') {
        $controller->cleanup_audit_item($request);
    } else {
        $controller->cleanup_audit_record_request($request);
    }

    my $after = encode_json($request);
    return if $before eq $after;
    my ($s) = pf::dal::admin_api_audit_log->update_items(
        -set   => { request => $after },
        -where => { id => $row->{id} },
    );
    die "status $s\n" if is_error($s);
    $updated++;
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
