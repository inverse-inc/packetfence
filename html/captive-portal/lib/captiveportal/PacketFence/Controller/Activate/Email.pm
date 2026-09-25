package captiveportal::PacketFence::Controller::Activate::Email;
use Moose;
use namespace::autoclean;

BEGIN { extends 'captiveportal::Base::Controller'; }

use POSIX;
use List::Util qw(any);

use pf::constants;
use pf::config qw(%Config);
use pf::activation qw($GUEST_ACTIVATION $SPONSOR_ACTIVATION);
use pf::node;
use pf::Portal::Session;
use pf::util qw(valid_mac isenabled);
use pf::web;
use pf::log;
use pf::web::guest 1.30;
use HTML::Entities;
use URI::Escape qw(uri_escape);
use pf::CHI;

# called last to allow redefinitions
use pf::web::custom;

use pf::authentication;
use pf::Authentication::constants;
use pf::Authentication::Action;
use pf::constants::realm;

=head1 NAME

captiveportal::PacketFence::Controller::Activate::Email - Catalyst Controller

=head1 DESCRIPTION

Catalyst Controller.

=head1 METHODS

=cut

=head2 index

=cut

sub index : Path : Args(0) {
    my ( $self, $c ) = @_;
    my $request = $c->request;
    $self->showError($c,"An type and activation code is required");
    $c->detach;
}

sub code : Path : Args(2) {
    my ( $self, $c, $type, $code ) = @_;
    my $portalSession = $c->portalSession;
    my $profile       = $c->profile;
    my $node_mac;
    my $request = $c->request;
    my $logger  = $c->log;

    # Email security gateways (Outlook Safe Links, Proofpoint, ...) pre-fetch
    # links with a HEAD request before the user ever clicks. Consuming the
    # activation code on that request leaves the real click with an already
    # used code. Only a GET (or POST) from the user may validate the code.
    if ( $request->method ne 'GET' && $request->method ne 'POST' ) {
        $logger->info("Ignoring " . $request->method . " request for activation code $code from " . $request->address);
        $c->response->status(200);
        $c->response->body('');
        $c->detach;
    }

    # validate code
    my $activation_record = pf::activation::validate_code($type, $code);
    if (  !defined($activation_record)
        || ref($activation_record) ne 'HASH'
        || !defined( $activation_record->{'type'} ) ) {

        $self->showError($c,"The activation code provided is invalid. Reasons could be: it never existed, it was already used or has expired.");
        $c->detach;
    }

    # if we have a MAC, guest was on-site and we set that MAC in the session
    $node_mac = $activation_record->{'mac'};
    if ( defined($node_mac) ) {
        $portalSession->guestNodeMac($node_mac);
    }
    $c->stash( activation_record => $activation_record );

    # Email activated guests only need to prove their email was valid by clicking on the link.
    if ( $activation_record->{'type'} eq $GUEST_ACTIVATION ) {

        my $source = pf::authentication::getAuthenticationSource($activation_record->{source_id});
        my $unregdate = $activation_record->{unregdate};

        # The device is waiting on the portal: just mark the code as verified,
        # the portal registers the device once it sees the verified status.
        # A code with an unregdate was issued with temporary access (before the
        # option was enabled) and goes through the regular flow below.
        if ( !$unregdate && $source && $source->can('waitForActivation') && $source->waitForActivation ) {
            get_logger->info("Activation code verified, the device is waiting on the portal to complete its registration");
            # The auth log entry is completed by the portal, once the device is registered
            pf::activation::set_status_verified($GUEST_ACTIVATION, $code);
            $c->stash(
                title => "Access granted",
                template => "activation/email.html",
                wait_for_activation => 1,
            );
            $c->detach();
        }

        if($unregdate) {
            get_logger->info("Extending duration to $unregdate");
            node_modify($node_mac, unregdate => $unregdate);
            pf::activation::set_status_verified($GUEST_ACTIVATION, $code);
            pf::auth_log::record_completed_guest($activation_record->{source_id}, $source ? $source->type : '', $node_mac, $pf::auth_log::COMPLETED);
            # The access was granted with the activation timeout, apply the new unregdate on the network device (ex: Unifi guest authorization)
            if (defined($node_mac)) {
                eval { pf::enforcement::reevaluate_access($node_mac, "manage_register", force => 1) };
                get_logger->error("Unable to re-evaluate the access of $node_mac after its e-mail activation: $@") if $@;
            }
            $c->stash(
                title => "Access granted",
                template => "activation/email.html",
                unregdate => $unregdate,
            );
            $c->detach();
        }
        else {
            $self->showError($c, "Could not find unregistration date for this activation code.");
        }
    }

    #
    # Sponsor activated guests. We need the sponsor to authenticate before allowing access
    #
    elsif ( $activation_record->{'type'} eq $SPONSOR_ACTIVATION ) {
        $c->forward('doSponsorRegistration', [$code]);

    } else {
        $self->showError($c, "The activation code provided is not valid for this page.");
        $c->detach;
    }
}

=head2 login

=cut

sub login : Private {
    my ( $self, $c ) = @_;
    if ( $c->has_errors ) {
        $c->stash->{txt_auth_error} = join(' ', grep { ref ($_) eq '' } @{$c->error});
        $c->clear_errors;
    }
    elsif ( my $error = $c->request->param("error") ) {
        # Coming back from the SSO flow (SelfRegSSO logout)
        $c->stash->{txt_auth_error} = $error eq "canceled" ? "The single sign-on login was canceled." : "The single sign-on login failed.";
    }
    my $sso = $Config{self_reg_login};
    if ( isenabled($sso->{sso_status}) ) {
        # Send the sponsor through the SelfRegSSO root module and back to this activation link
        my $callback = $c->request->uri->clone;
        $callback->scheme("https");
        $callback->query(undef);
        $callback->fragment(undef);
        $c->stash(
            sso_login_url  => $sso->{sso_base_url} . $sso->{sso_login_path} . "?callback=" . uri_escape($callback->as_string),
            sso_login_text => $sso->{sso_login_text} || "Single Sign On",
        );
    }
    $c->stash(
        title => "Guest Sponsor Login",
        template => $pf::web::guest::SPONSOR_LOGIN_TEMPLATE,
        username => $c->request->param_encoded("username"),
        allow_username_password => $self->sponsorPasswordLoginAllowed,
    );
}

=head2 sponsorPasswordLoginAllowed

Whether the sponsor may authenticate with a username and password on the activation page

=cut

sub sponsorPasswordLoginAllowed {
    my $sso = $Config{self_reg_login};
    return 1 unless isenabled($sso->{sso_status});
    return isenabled($sso->{allow_username_password}) ? 1 : 0;
}

=head2 sponsorSsoCache

The cache where the SelfRegSSO root module stores its tokens

=cut

sub sponsorSsoCache { return pf::CHI->new(namespace => 'portalselfreg'); }

=head2 loginFromSsoToken

Authenticate the sponsor from the single-use token handed back by the SelfRegSSO root module

=cut

sub loginFromSsoToken : Private {
    my ( $self, $c, $token ) = @_;
    my $cache = $self->sponsorSsoCache;
    my $info = $cache->get($token);
    $cache->remove($token) if defined $info;
    unless ( ref($info) eq 'HASH' && defined $info->{pid} && defined $info->{source_id} ) {
        $c->log->warn("Invalid or expired sponsor SSO token");
        $c->error("Your single sign-on session is invalid or has expired. Please try again.");
        return;
    }
    $c->log->info("Sponsor $info->{pid} authenticated through single sign-on with source $info->{source_id}");
    $c->user_session->{username}     = $info->{pid};
    $c->user_session->{source_id}    = $info->{source_id};
    $c->user_session->{source_match} = $info->{source_id};
    $c->user_session->{sponsor_sso}  = $info;
}

=head2 set_access_durations

=cut

sub set_access_durations : Private {
    my ( $self, $c ) = @_;
    if ( $c->has_errors ) {
        $c->stash->{txt_auth_error} = join(' ', grep { ref ($_) eq '' } @{$c->error});
        $c->clear_errors;
    }
    $c->stash(
        title => "Choose the access duration",
        template => $pf::web::guest::SPONSOR_SET_ACCESS_DURATIONS_TEMPLATE,
    );
}

=head2 doSponsorRegistration

=cut

sub doSponsorRegistration : Private {
    my ( $self, $c, $code ) = @_;
    my $logger            = $c->log();
    my $request           = $c->request;
    my $activation_record = $c->stash->{activation_record};
    my $portalSession     = $c->portalSession;
    my $node_mac          = $portalSession->guestNodeMac;
    my ( $pid, $email ) = @{$activation_record}{ 'pid', 'contact_info' };
    my $auth_params = {
        'username'   => $pid,
        'user_email' => $email
    };
    my $sponsor_source_id = $activation_record->{source_id};
    my $profile = $c->profile;
    my $source = getAuthenticationSource($sponsor_source_id);
    if ($source) {
        if (isenabled($source->{validate_sponsor})) {
            # if we have a username in session it means user has already authenticated
            # so we go ahead and allow the guest in
            if ( !defined( $c->user_session->{"username"} ) ) {

                if ( my $token = $request->param("token") ) {
                    # Sponsor is coming back from the single sign-on flow (SelfRegSSO root module)
                    $c->forward('loginFromSsoToken', [$token]);
                    $c->detach('login') if $c->has_errors;
                }
                # User is not logged and didn't provide username or password: show login form
                elsif ( !( $request->param("username") && $request->param("password") ) || !$self->sponsorPasswordLoginAllowed ) {
                    $logger->info(
                        "Sponsor needs to authenticate in order to activate guest. Guest token: $code"
                    );
                    $c->detach('login');
                }
                else {
                    # User provided username and password: authenticate
                    $c->forward(Authenticate => 'authenticationLogin');
                    $c->detach('login') if $c->has_errors;
                }
            }
            # Verify if the user has the role mark as sponsor.
            # After a single sign-on the rules were already evaluated with the full source context
            # (SAML/OAuth attributes) by the portal modules, so we use those results.
            my $sponsor_sso = $c->user_session->{sponsor_sso};
            my $source_match = $c->user_session->{source_match} || $c->user_session->{source_id};
            my $values;
            if ($sponsor_sso) {
                $values = {
                    $Actions::MARK_AS_SPONSOR      => $sponsor_sso->{mark_as_sponsor},
                    $Actions::SET_ACCESS_DURATIONS => $sponsor_sso->{access_durations},
                };
            }
            else {
                my $matched = pf::authentication::match2($source_match, {username => $c->user_session->{"username"}, rule_class => $Rules::ADMIN, action => $Actions::MARK_AS_SPONSOR, 'context' => $pf::constants::realm::PORTAL_CONTEXT});
                $values = $matched->{values};
            }

            unless (defined $values->{$Actions::MARK_AS_SPONSOR}) {
                $c->log->error( $c->user_session->{"username"} . " does not have permission to sponsor a user"  );
                $c->user_session->{username} = undef;
                delete $c->user_session->{sponsor_sso};
                $self->showError($c,"does not have permission to sponsor a user");
                $c->detach('login');
            }

            unless ($sponsor_sso) {
                my $matched = pf::authentication::match2($source_match, {username => $c->user_session->{"username"}, rule_class => $Rules::ADMIN, action => $Actions::SET_ACCESS_DURATIONS, 'context' => $pf::constants::realm::PORTAL_CONTEXT});
                $values = $matched->{values};
            }
            if ($values->{$Actions::SET_ACCESS_DURATIONS}) {
                if ($request->param("access_duration")) {
                    my $unregdate = pf::config::access_duration($request->param("access_duration"));
                    pf::activation::set_unregdate('sponsor',$activation_record->{'activation_code'}, $unregdate);
                    $activation_record->{unregdate} = $unregdate;
                } else {
                    my @options_duration = map { { value => $_, label => $_ } } split(',', $values->{$Actions::SET_ACCESS_DURATIONS});
                    if (scalar(@options_duration) eq 1) {
                        my $unregdate = pf::config::access_duration($values->{$Actions::SET_ACCESS_DURATIONS});
                        pf::activation::set_unregdate('sponsor',$activation_record->{'activation_code'}, $unregdate);
                        $activation_record->{unregdate} = $unregdate;
                    } else {
                        my @options_duration = map { { value => $_, label => $_ } } split(',', $values->{$Actions::SET_ACCESS_DURATIONS});
                        $c->stash->{set_access_durations} = \@options_duration;
                        $c->detach('set_access_durations');
                    }
		        }
            }
        }
        # handling log out (not exposed to the UI at this point)
        # TODO: if we ever expose it, we'll need to alter the form action to make sure to trim it
        # otherwise we'll submit our authentication but with ?action=logout so it'll delete the session right away
        if ( defined( $request->param("action") )
            && $request->param("action") eq "logout" ) {
            $c->user_session->{username} = undef;
            $c->detach('login');
        }

        # User is authenticated (session username exists OR auth_return == $TRUE above)
        $logger->debug( $c->user_session->{username}
              . " successfully authenticated. Activating sponsored guest" );

        my ( %info, $template );

        if ( defined( $activation_record->{'pid'} ) ) {
            $pid = $activation_record->{'pid'};

            # populating variables used to send email
            $template = $pf::web::guest::TEMPLATE_EMAIL_SPONSOR_CONFIRMED;
            $info{'subject'} = i18n_format("%s: Guest access request accepted", $Config{'general'}{'domain'});

            # TO:
            $info{'email'} = $pid;

            # username
            $info{'pid'} = $pid;
            $info{'bcc'} = $source->{sponsorship_bcc};

            # we create a password using the actions from the sponsor authentication source;
            # NOTE: When sponsoring a network access, the new user will be created (in the password table) using
            # the actions of the sponsor authentication source of the connection profile on which the *sponsor* has landed.
            my $actions = pf::authentication::match( $source->{id}, { username => $pid, user_email => $pid , 'context' => $pf::constants::realm::PORTAL_CONTEXT} );
            add_expiration($source, $actions);
            $info{'password'} =
              pf::password::generate( $pid, $actions );

            pf::web::guest::send_template_email( $template, $info{'subject'},
                \%info );
        }

        if(isenabled($source->register_on_activation)) {
            $logger->info("Sponsor source is configured to register device when sponsor activates the access. Registering the device.");
            my $unregdate = $activation_record->{unregdate};
            my $category_id = $activation_record->{category_id};
            if($category_id && $unregdate) {
                get_logger->info("Extending duration to $unregdate and assigning role with ID $category_id");
                my ($status, $status_msg) = node_register($node_mac, $activation_record->{pid}, unregdate => $unregdate, category_id => $category_id);
                if(!$status) {
                    $self->showError($c, "Unable to register the device: %s", $status_msg);
                    $c->detach();
                }
                pf::enforcement::reevaluate_access($node_mac, "manage_register")
            }
            else {
                $self->showError($c, "Could not find unregistration date or role for this activation code.");
            }
        }

        pf::activation::set_status_verified($SPONSOR_ACTIVATION, $code);
        # send to a success page
        $c->stash(
            title => "Sponsor request accepted",
            template => $pf::web::guest::SPONSOR_CONFIRMED_TEMPLATE );
        $c->user_session({});
        $c->detach;
    } else {
        $logger->warn( "No active sponsor source for profile "
              . $profile->getName
        );
        $self->showError($c, "No active sponsor source for this Connection Profile.");
    }
}

sub add_expiration {
    my ($source, $actions) = @_;
    return if any {$_->{type} eq "expiration" } @$actions;

    if (pf::config::normalize_time($source->local_account_expiration) != 0) {
        push @$actions, pf::Authentication::Action->new(class => "authentication", type => "expiration", value => pf::config::access_duration($source->local_account_expiration));
        return;
    }

    for my $action (@$actions) {
        if ($action->type eq "set_access_duration") {
            push @$actions, pf::Authentication::Action->new(class => "authentication", type => "expiration", value => pf::config::access_duration($action->value));
            last;
        }

        if ($action->type eq "set_unreg_date") {
            push @$actions, pf::Authentication::Action->new(class => "authentication", type => "expiration", value => $action->value);
            last;
        }
    }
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

