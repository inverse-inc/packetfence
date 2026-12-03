#!/usr/bin/perl

=head1 NAME

last_dot1x_username

=head1 DESCRIPTION

switch_access and radius_filter pass the User-Name of the request to the
switch module as the last_dot1x_username option, as authorize does (#9866)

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

use Test::More tests => 3;
use pf::radius;
use pf::radius::constants;
use pf::SwitchFactory;
use pf::Switch::Cisco::Cisco_IOS_15_5;
use pf::dal::node;
use Test::NoWarnings;

my @options;
{
    no warnings qw(redefine once);
    *pf::SwitchFactory::instantiate = sub {
        return pf::Switch::Cisco::Cisco_IOS_15_5->new({ id => '192.0.2.24', ip => '192.0.2.24' });
    };
    *pf::dal::node::find_or_create = sub {
        return (200, bless {}, 'pf::dal::node');
    };
    # A downloadable ACL of PacketFence is answered by the switch module with the options
    *pf::radius::advancedAccess = sub {
        my ($self, $args, $options) = @_;
        push @options, $options;
        return [ $RADIUS::RLM_MODULE_OK ];
    };
}

my $USER_NAME = 'guest-1a2b3c';

sub acl_download {
    return {
        'NAS-IP-Address' => '192.0.2.24',
        'User-Name'      => $USER_NAME,
        'Cisco-AVPair'   => [ 'aaa:service=ip_admission', 'aaa:event=acl-download' ],
    };
}

my $radius = pf::radius->new;

@options = ();
$radius->switch_access(acl_download());
is($options[0]{last_dot1x_username}, $USER_NAME, 'switch_access: last_dot1x_username is the User-Name');

@options = ();
$radius->radius_filter('packetfence.authorize', acl_download());
is($options[0]{last_dot1x_username}, $USER_NAME, 'radius_filter: last_dot1x_username is the User-Name');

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
