package captiveportal::Base::Controller;

=head1 NAME

captiveportal::Base::Controller add documentation

=cut

=head1 DESCRIPTION

captiveportal::Base::Controller

=cut

use Moose;
use Moose::Util qw(apply_all_roles);
use namespace::autoclean;
use pf::authentication;
use pf::config qw(%Config);
use pf::enforcement qw(reevaluate_access);
use pf::ip4log;
use pf::node
  qw(node_attributes node_modify node_register node_view is_max_reg_nodes_reached);
use pf::util;
use pf::security_event qw(security_event_count);
use pf::web::constants;
use pf::web;
use pf::CHI;
use URI::Escape qw(uri_escape);
use Bytes::Random::Secure;
BEGIN { extends 'Catalyst::Controller'; }

# The portal pages with a single sign-on: their pf.conf section and the cache namespace where
# their root module (SponsorSSO, StatusSSO) stores its tokens
our %SSO_PAGES = (
    sponsor => { section => 'sponsor_login', cache => 'portalsponsor' },
    status  => { section => 'status_login',  cache => 'portalstatus' },
);

=head2 ssoConfig

The single sign-on settings of a page (sponsor or status)

=cut

sub ssoConfig {
    my ($self, $page) = @_;
    return $Config{$SSO_PAGES{$page}{section}};
}

=head2 ssoLoginEnabled

Whether the single sign-on of this page is enabled

=cut

sub ssoLoginEnabled {
    my ($self, $page) = @_;
    return isenabled($self->ssoConfig($page)->{sso_status}) ? 1 : 0;
}

=head2 ssoPasswordLoginAllowed

Whether a username/password login is offered on this page

=cut

sub ssoPasswordLoginAllowed {
    my ($self, $page) = @_;
    return 1 unless $self->ssoLoginEnabled($page);
    return isenabled($self->ssoConfig($page)->{allow_username_password}) ? 1 : 0;
}

=head2 ssoCache

The cache where the root module of this page stores its tokens

=cut

sub ssoCache {
    my ($self, $page) = @_;
    return pf::CHI->new(namespace => $SSO_PAGES{$page}{cache});
}

=head2 ssoState

A random value kept in the user session, given to the SSO and expected back with the token.
It ties the token to the browser that started the login, so a link with the token of someone
else is refused.

=cut

sub ssoState {
    my ($self, $c) = @_;
    return $c->user_session->{sso_state} //= unpack("H*", Bytes::Random::Secure->new(Bits => 64, NonBlocking => 1)->bytes(16));
}

=head2 ssoLoginInfo

What the single sign-on returned (mark_as_sponsor, access_durations) for the user who is logged in,
undef if that user didn't log in through the single sign-on

=cut

sub ssoLoginInfo {
    my ($self, $c) = @_;
    my $info = $c->user_session->{sso_login};
    return undef unless ref($info) eq 'HASH';
    my $username = $c->user_session->{username};
    return $info if defined($username) && defined($info->{pid}) && $username eq $info->{pid};
    delete $c->user_session->{sso_login};
    return undef;
}

=head2 loggedInFor

Whether the user is logged in with a login this page accepts. The pages share the user session
but not their login policy: a single sign-on only counts for the page it was done for, and
a username/password login only if the page allows it.

=cut

sub loggedInFor {
    my ($self, $c, $page) = @_;
    return 0 unless defined $c->user_session->{username};
    my $info = $self->ssoLoginInfo($c);
    return ($info->{page} // '') eq $page ? 1 : 0 if $info;
    return $self->ssoPasswordLoginAllowed($page);
}

=head2 stashSsoLogin

Stash what the login template of a page needs to offer the single sign-on: sso_login_url (SSO login path
with this page as callback and the state of the browser session), sso_login_text and
allow_username_password. Also turns the ?error= of a cancelled SSO into txt_auth_error.

=cut

sub stashSsoLogin {
    my ($self, $c, $page, $callback_path) = @_;
    if ( !$c->stash->{txt_auth_error} && ( my $error = $c->request->param("error") ) ) {
        $c->stash->{txt_auth_error} = $error eq "canceled" ? "The single sign-on login was canceled." : "The single sign-on login failed.";
    }
    if ( $self->ssoLoginEnabled($page) ) {
        my $sso = $self->ssoConfig($page);
        my $callback = $c->request->uri->clone;
        $callback->scheme("https");
        $callback->path($callback_path) if defined $callback_path;
        $callback->query(undef);
        $callback->fragment(undef);
        $c->stash(
            sso_login_url  => $sso->{sso_base_url} . $sso->{sso_login_path} . "?callback=" . uri_escape($callback->as_string) . "&state=" . $self->ssoState($c),
            sso_login_text => $sso->{sso_login_text} || "Single Sign On",
        );
    }
    $c->stash( allow_username_password => $self->ssoPasswordLoginAllowed($page) );
}

=head2 loginFromSsoToken

Authenticate the user from the single-use token handed back by the root module of this page.
Populates the user session like Authenticate::authenticationLogin and keeps the token info
under sso_login. Sets a Catalyst error when the token is invalid or was requested by another browser.

=cut

sub loginFromSsoToken {
    my ($self, $c, $page, $token) = @_;
    my $cache = $self->ssoCache($page);
    my $info = $cache->get($token);
    $cache->remove($token) if defined $info;
    unless ( ref($info) eq 'HASH' && defined $info->{pid} && defined $info->{source_id} ) {
        $c->log->warn("Invalid or expired $page SSO token");
        $c->error("Your single sign-on session is invalid or has expired. Please try again.");
        return 0;
    }
    my $state = $c->user_session->{sso_state};
    unless ( defined($state) && defined($info->{sso_state}) && $state eq $info->{sso_state} ) {
        $c->log->warn("The $page SSO token of $info->{pid} refused: it wasn't requested by this browser session");
        $c->error("Your single sign-on session is invalid or has expired. Please try again.");
        return 0;
    }
    $c->log->info("User $info->{pid} authenticated through single sign-on with source $info->{source_id}");
    $c->user_session->{username}     = $info->{pid};
    $c->user_session->{source_id}    = $info->{source_id};
    $c->user_session->{source_match} = $info->{source_id};
    $c->user_session->{sso_login}    = { %$info, page => $page };
    delete @{$c->user_session}{qw(extra sso_state)};
    # A new browser session ID for the logged in user session, as after a username/password login
    $c->renew_browser_session_id;
    return 1;
}

sub showError {
    my ( $self, $c, $error, @args ) = @_;
    my $text_message;
    if ( @args ) {
        $text_message = i18n_format($error, @args);
    } else {
        $text_message = i18n($error);
    }
    utf8::decode($text_message);
    $c->stash(
        template    => 'error.html',
        message => $text_message,
    );
    $c->detach;
}

=head2 reached_retry_limit

Test if the retry limit has been reached for a session key
If the max is undef or 0 then check is disabled

=cut

sub reached_retry_limit {
    my ( $self, $c, $retry_key, $max ) = @_;
    return 0 unless $max;
    my $cache = $c->user_cache;
    my $retries = $cache->get($retry_key) || 1;
    $retries++;
    $cache->set($retry_key,$retries,$c->profile->{_block_interval});
    return $retries > $max;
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
