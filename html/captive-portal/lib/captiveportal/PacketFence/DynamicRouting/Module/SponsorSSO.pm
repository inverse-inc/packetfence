package captiveportal::PacketFence::DynamicRouting::Module::SponsorSSO;

=head1 NAME

DynamicRouting::Module::SponsorSSO

=head1 DESCRIPTION

Root module used to authenticate a sponsor who validates a guest request from the activation
link (/activate/email/sponsor/<code>). The token also carries the sponsor rights of the user
(mark_as_sponsor, access_durations).

Settings come from the [sponsor_login] section.

=cut

use Moose;
extends 'captiveportal::DynamicRouting::Module::PortalSSO';

use pf::CHI;
use pf::authentication;

sub cache { return pf::CHI->new(namespace => 'portalsponsor'); }

sub sso_config_section { return 'sponsor_login' }

sub sso_name { return 'sponsor SSO' }

sub sso_target { return 'sponsor activation' }

sub callback_path_regex { return qr{^/activate/email/sponsor/[^/]+\z} }

=head2 allowed_callback_hosts

Also the activation domains of the sponsor sources, since the sponsor activation link is on them

=cut

around 'allowed_callback_hosts' => sub {
    my ($orig, $self) = @_;
    my @hosts = $self->$orig();
    for my $source (@{ pf::authentication::getAuthenticationSourcesByType('SponsorEmail') // [] }) {
        my $domain = $source->{activation_domain} // '';
        $domain =~ s/:\d+$//;
        push @hosts, lc($domain) if length($domain);
    }
    return @hosts;
};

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

