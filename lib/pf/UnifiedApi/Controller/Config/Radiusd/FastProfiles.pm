package pf::UnifiedApi::Controller::Config::Radiusd::FastProfiles;

=head1 NAME

pf::UnifiedApi::Controller::Config::Radiusd::FastProfiles - 

=cut

=head1 DESCRIPTION

Configure floating devices

=cut

use strict;
use warnings;

use Mojo::Base qw(pf::UnifiedApi::Controller::Config);

has 'config_store_class' => 'pf::ConfigStore::Radiusd::FastProfile';
has 'form_class' => 'pfappserver::Form::Config::Radiusd::FastProfile';
has 'primary_key' => 'fast_profile_id';

use pf::ConfigStore::Radiusd::FastProfile;
use pfappserver::Form::Config::Radiusd::FastProfile;
 
=head2 fields_to_mask

fields_to_mask

=cut

sub fields_to_mask { qw(password pac_opaque_key) }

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
