#!/usr/bin/perl

=head1 NAME

addons/upgrade/to-16.0-switch-audit-log-fields.pl

=cut

=head1 DESCRIPTION

Apply the current switch and switch group fields_to_mask list to the
requests already stored in admin_api_audit_log.

=cut

use strict;
use warnings;
use lib qw(/usr/local/pf/lib /usr/local/pf/lib_perl/lib/perl5 /usr/local/pf/html/pfappserver/lib);
use pf::util;
use pf::error qw(is_error);
use pf::dal::admin_api_audit_log;
use pf::UnifiedApi::Controller::Config::Switches;
use Mojo::JSON qw(encode_json decode_json);
run_as_pf();

my $controller = 'pf::UnifiedApi::Controller::Config::Switches';

my ($status, $iter) = pf::dal::admin_api_audit_log->search(
    -columns => [qw(id request)],
    -where   => {
        url => { -like => '/api/v1/config/switch%' },
    },
    -with_class => undef,
);

if (is_error($status)) {
    print("Error searching admin_api_audit_log\n");
    exit 1;
}

my $updated = 0;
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
        next;
    }
    $updated++;
}

print("Updated $updated admin_api_audit_log row(s)\n");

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
