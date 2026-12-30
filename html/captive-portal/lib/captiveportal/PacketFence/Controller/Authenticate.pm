package captiveportal::PacketFence::Controller::Authenticate;

use Moose;
use namespace::autoclean;
use pf::constants;
use pf::constants::eap_type qw($EAP_TLS);
use pf::constants::Connection::Profile qw($DEFAULT_PROFILE);
use pf::constants::realm;
use pf::config qw(%Profiles_Config);;
use pf::web qw(i18n i18n_format);
use pf::node;
use pf::util;
use pf::config::util;
use pf::locationlog;
use pf::authentication;
use pf::Authentication::constants;
use HTML::Entities;
use List::MoreUtils qw(any uniq all);
use pf::config;
use pf::auth_log;
use pf::person;
use Email::Valid;

BEGIN { extends 'captiveportal::Base::Controller'; }

=head1 NAME

captiveportal::PacketFence::Controller::Authenticate - Catalyst Controller

=head1 DESCRIPTION

Catalyst Controller.

=cut

=head1 METHODS

=head2 begin

=cut

=head2 setupMatchParams

setup the parameters to match against the rules in the sources to apply actions

=cut

sub setupMatchParams : Private {
    my ( $self, $c ) = @_;
    my $portalSession = $c->portalSession;
    my $pid = $c->stash->{info}->{pid};
    my $mac = $portalSession->clientMac;
    my $params = { username => $pid, mac => $mac };

    # TODO : add current_time and computer_name
    my $locationlog_entry = locationlog_view_open_mac($mac);
    if ($locationlog_entry) {
        $params->{connection_type} = $locationlog_entry->{'connection_type'};
        $params->{SSID}            = $locationlog_entry->{'ssid'};
        $params->{realm}           = $locationlog_entry->{'realm'};
    }
    $c->stash->{matchParams} = $params;
}

sub verifyAup : Private {
    my ( $self, $c ) = @_;
    my $request = $c->request;
    my $aup_status = $request->param("aup_signed");
    if ( !defined $aup_status ) {
        $c->error("The AUP was not signed"); 
    }
}

sub authenticationLogin : Private {
    my ( $self, $c ) = @_;
    my $logger  = $c->log;
    my $request = $c->request;
    my $profile = $c->profile;
    my $portalSession = $c->portalSession;
    my $mac           = $portalSession->clientMac;
    my ( $return, $message, $source_id, $extra );
    my $fallback_profile;
    my $status_login = $request->{'match'} eq "status/login";
    $logger->debug("authentication attempt");

    if ($status_login) {
        my $person_info = pf::person::person_view($request->param("username"));
        if($person_info) {
            if($person_info->{potd} eq "yes") {
                $c->error("This username cannot be used on the self-service portal.");
                $c->detach();
            }
            my $source = pf::authentication::getAuthenticationSource($person_info->{source});
            if (defined($source) && $source->{'class'} eq 'external') {
                # Source is external, we have to use local source to authenticate
                $c->stash( use_local_source => 1 );
            }
            my $portal = $person_info->{portal};
            # Use the connection profile the person registered on. Otherwise try the
            # profile of the device first (the default profile may not have the
            # source of the person), then the default profile
            if (defined $portal && length($portal) && exists $Profiles_Config{$portal}) {
                $profile = pf::Connection::ProfileFactory->instantiate( $mac, { portal => $portal });
            } elsif ($profile->getName ne $DEFAULT_PROFILE) {
                $fallback_profile = pf::Connection::ProfileFactory->instantiate( $mac, { portal => $DEFAULT_PROFILE });
            }
        }
    }
    $c->stash( profile => $profile );


    my $username = _clean_username($request->param("username"));
    my ($stripped_username, $realm) = strip_username($username);
    my $password = $request->param("password");

    my $sources = $self->getSources($c, $username, $realm);

    # validate login and password
    ( $return, $message, $source_id, $extra ) =
      pf::authentication::authenticate( {
              'username' => $username, 
              'password' => $password, 
              'rule_class' => $Rules::AUTH,
              'context' => $pf::constants::realm::PORTAL_CONTEXT,
          }, @{$sources} );
    if ( !(defined($return) && $return == 1) && $fallback_profile ) {
        # Only the sources of the default profile that weren't tried with the profile of the device
        my %tried = map { ($_->id => 1) } @{$sources};
        $c->stash( profile => $fallback_profile );
        my @fallback_sources = grep { !$tried{$_->id} } @{$self->getSources($c, $username, $realm)};
        if (@fallback_sources) {
            $logger->debug("Authentication failed with the sources of connection profile " . $profile->getName . ", trying the remaining ones of $DEFAULT_PROFILE");
            my @fallback_result = pf::authentication::authenticate( {
                  'username' => $username,
                  'password' => $password,
                  'rule_class' => $Rules::AUTH,
                  'context' => $pf::constants::realm::PORTAL_CONTEXT,
              }, @fallback_sources );
            $sources = [ @{$sources}, @fallback_sources ];
            if ( defined($fallback_result[0]) && $fallback_result[0] == 1 ) {
                ( $return, $message, $source_id, $extra ) = @fallback_result;
                $profile = $fallback_profile;
            }
        }
        $c->stash( profile => $profile );
    }
    if ( defined($return) && $return == 1 ) {
        my ($matched_source) = grep { $_->id eq $source_id } @{$sources};
        pf::auth_log::record_auth($source_id, $matched_source ? $matched_source->type : '', $portalSession->clientMac, $username, $pf::auth_log::COMPLETED, $profile->name);
        # save login into session
        $c->user_session->{username} = $username // $default_pid;
        $c->user_session->{source_id} = $source_id;
        $c->user_session->{source_match} = $source_id;
        $c->user_session->{extra} = $extra;
        # The rights of a previous single sign-on aren't those of this user
        delete $c->user_session->{sso_login};
        # A new browser session ID for the logged in user session
        $c->renew_browser_session_id;
        if(!person_exist($username)){
            # A status page login records where the person comes from, as a registration does
            person_add($username, ($status_login ? (portal => $profile->getName, source => $source_id) : ()));
        }
        # Logging USER/IP/MAC of the just-authenticated user
        $logger->info("Successfully authenticated ".$username."/".$portalSession->clientIP->normalizedIP."/".$portalSession->clientMac);
    } else {
        pf::auth_log::record_auth(join(',',map { $_->id } @{$sources}), join(',',map { $_->type } @{$sources}), $portalSession->clientMac, $username, $pf::auth_log::FAILED, $profile->name);
        $c->error($message);
    }
}

=head2 getSources

Return the source to use to login

=cut

sub getSources : Private {
    my ($self,$c,$stripped_username,$realm) = @_;
    my @sources;
    my $use_local_source = $c->stash->{use_local_source};
    my $profile = $c->stash->{profile};

    if ($use_local_source) {
        @sources = pf::authentication::getAuthenticationSource('local');
    } else {
        #If we try to validate a sponsor access then use all Internal Sources
        if ($c->request->{'match'} =~ "activate/email") {
            @sources = @{pf::authentication::getInternalAuthenticationSources()};
        } else {
            @sources =
                ( $profile->getInternalSources, $profile->getExclusiveSources );
        }
    }

    my $realm_source = get_realm_authentication_source($stripped_username, $realm, \@sources);
    if (ref($realm_source) eq 'ARRAY') {
        if (@$realm_source) {
            $c->log->info("Realm source is part of the connection profile sources. Using it as the only auth source.");
        } else {
            my $from = $c->request->{'match'} =~ "activate/email" ? "internal sources" : "sources of the connection profile " . $profile->getName;
            $c->log->warn("None of the $from can be used for realm " . ($realm // 'null'));
        }
        return ($realm_source);
    }
    return \@sources;
}

sub _clean_username {
    my ($username) = @_;
    return $username unless defined $username;
    # Do cleaning that could be related to a human error input ( like a space after the username )

    # This removes trailing and leading whitespaces
    $username =~ s/^\s+|\s+$//g ;

    return $username;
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
