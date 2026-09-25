package captiveportal::PacketFence::DynamicRouting::Module::RootSSO;

=head1 NAME

DynamicRouting::Module::RootSSO

=head1 DESCRIPTION

Root module used to authenticate a user for another application (the admin
interface). Once the chained modules complete, the resulting node info is stored
under a random token and the browser is redirected to the callback URL with it.

A subclass (see SelfRegSSO) can override where the tokens are stored (cache), the
configuration section, the callbacks that are accepted and who gets a token.

=cut

use Moose;
extends 'captiveportal::DynamicRouting::Module::Chained';
with 'captiveportal::Role::Routed';

has '+route_map' => (default => sub {
    tie my %map, 'Tie::IxHash', (
        '/logout' => \&logout,
    );
    return \%map;

});

use pf::log;
use pf::util;
use pf::CHI;
use pf::constants qw($TRUE $FALSE);
use pf::config qw(%Config $fqdn $management_network);
use pf::cluster;
use pf::config::util ();
use Bytes::Random::Secure;
use Sys::Hostname ();
use URI;

=head2 cache

The cache namespace the tokens are stored in, the one read by the application they are for

=cut

sub cache { return pf::CHI->new(namespace => 'portaladmin'); }

=head2 sso_config_section

The pf.conf section with the SSO settings of this root module

=cut

sub sso_config_section { return 'admin_login' }

=head2 sso_name

The name of this SSO in the logs

=cut

sub sso_name { return 'admin SSO' }

=head2 sso_target

What the callback URL has to be, in the logs

=cut

sub sso_target { return 'admin' }

=head2 is_valid_callback_path

Whether the token can be sent to this URI, regardless of its host: an admin URL

=cut

sub is_valid_callback_path {
    my ($self, $uri) = @_;
    return ($uri->path // '') =~ m{^/admin(?:/|$)} ? $TRUE : $FALSE;
}

has '+parent' => (required => 0);

=head2 around done

Once this is done, we release the user on the network

=cut

around 'done' => sub {
    my ($orig, $self) = @_;
    if($self->execute_actions()){
        $self->release();
    }
    else {
        my $callback = $self->app->session->{callback};
        $self->app->reset_session();
        if (defined($callback)) {
            $self->app->redirect($callback."?error=denied");
        }
        else {
            $self->redirect_root();
        }
    }
};

=head2 logout

Logout of the captive portal

=cut

sub logout {
    my ($self) = @_;
    my $callback = $self->app->session->{callback};
    $self->app->reset_session;
    # No callback when it was missing or refused by is_valid_callback
    return $self->redirect_root() unless defined($callback);
    $self->app->redirect($callback."?error=canceled");
}

=head2 release

Reevaluate the access of the user and show the release page

=cut

sub release {
    my ($self) = @_;
    my $callback = $self->app->session->{callback};
    # Start over on the next SSO so the user is authenticated (and the rules evaluated) again
    $self->app->reset_session();
    unless (defined($callback)) {
        get_logger->error("SSO completed without a valid callback, not sending the token");
        return $self->redirect_root();
    }
    return $self->app->redirect($callback."?token=".$self->{root_session_token});
}

=head2 execute_child

Execute the flow for this module

=cut

sub execute_child {
    my ($self) = @_;
    my $callback = $self->app->request->param('callback');
    if ($callback) {
        if ($self->is_valid_callback($callback)) {
            $self->app->session->{callback} = $callback;
        }
        else {
            get_logger->warn("Ignoring " . $self->sso_name . " callback '$callback': it isn't an HTTPS " . $self->sso_target . " URL of this server. Add its host to " . $self->sso_config_section . ".sso_allowed_callback_hosts if needed.");
        }
    }

    $self->SUPER::execute_child();
}

=head2 allowed_callback_hosts

The hosts the SSO token can be sent to: the addresses of this server
(those of pf::config::util::portal_hosts: the fqdn and the IPs, VIPs and IPv6
addresses of the management and internal interfaces, with those of the cluster
members), the management
IPv6 address, the host names, the cluster VIP and members names, the SSO base
URL host and sso_allowed_callback_hosts (of the configuration section of this module)

=cut

sub allowed_callback_hosts {
    my ($self) = @_;
    my $section = $Config{$self->sso_config_section} // {};
    my @hosts = (pf::config::util::portal_hosts(), $fqdn, $Config{general}{hostname}, Sys::Hostname::hostname());
    if ($management_network) {
        push @hosts, $management_network->tag('ipv6_address');
    }
    if ($pf::cluster::cluster_enabled) {
        push @hosts, pf::cluster::management_cluster_ip();
        push @hosts, map { ($_->{host}, $_->{management_ip}) } pf::cluster::config_enabled_servers();
    }
    if (my $sso_base_url = $section->{sso_base_url}) {
        my $uri = eval { URI->new($sso_base_url) };
        push @hosts, $uri->host if $uri && $uri->can('host');
    }
    push @hosts, split(/\s*,\s*/, $section->{sso_allowed_callback_hosts} // '');
    return map { lc($_) } grep { defined($_) && $_ ne '' } @hosts;
}

=head2 is_valid_callback

Whether the callback is an HTTPS URL of this server for this SSO, the token is only sent there

=cut

sub is_valid_callback {
    my ($self, $callback) = @_;
    my $uri = eval { URI->new($callback) };
    # The token is never sent in clear
    return $FALSE unless $uri && $uri->scheme && $uri->scheme eq 'https';
    return $FALSE if defined($uri->userinfo);
    return $FALSE unless $self->is_valid_callback_path($uri);
    my $host = lc($uri->host // '');
    return $FALSE if $host eq '';
    return (grep { $_ eq $host } $self->allowed_callback_hosts()) ? $TRUE : $FALSE;
}

=head2 can_issue_token

Whether the authenticated user gets a token: only with an admin access level

=cut

sub can_issue_token {
    my ($self) = @_;
    my $access_level = $self->new_node_info->{access_level};
    if (!defined($access_level) || $access_level eq '' || $access_level eq 'NONE') {
        get_logger->warn("Admin SSO denied for " . ($self->username // 'unknown user') . ": no administration rule matched");
        return $FALSE;
    }
    return $TRUE;
}

=head2 execute_actions

Store the new node info under a random token, for the owner of the callback to fetch

=cut

sub execute_actions {
    my ($self) = @_;
    return $FALSE unless $self->can_issue_token;
    my $rand = Bytes::Random::Secure->new(
            Bits        => 64,
            NonBlocking => 1,
        );
    my $token = unpack("H*", $rand->bytes(32));
    $self->cache->set($token, $self->new_node_info);
    $self->{root_session_token} = $token;
    return $TRUE;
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

__PACKAGE__->meta->make_immutable unless $ENV{"PF_SKIP_MAKE_IMMUTABLE"};

1;

