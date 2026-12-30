package captiveportal::PacketFence::DynamicRouting::Module::StatusSSO;

=head1 NAME

DynamicRouting::Module::StatusSSO

=head1 DESCRIPTION

Root module used to log a user in to the self-service portal (/status/login).

Settings come from the [status_login] section.

=cut

use Moose;
extends 'captiveportal::DynamicRouting::Module::PortalSSO';

use pf::CHI;

sub cache { return pf::CHI->new(namespace => 'portalstatus'); }

sub sso_config_section { return 'status_login' }

sub sso_name { return 'self-service SSO' }

sub sso_target { return 'self-service login' }

sub callback_path_regex { return qr{^/status/login\z} }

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

__PACKAGE__->meta->make_immutable unless $ENV{"PF_SKIP_MAKE_IMMUTABLE"};

1;

