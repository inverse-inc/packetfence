package captiveportal::PacketFence::DynamicRouting::Module::PortalSSO;

=head1 NAME

DynamicRouting::Module::PortalSSO

=head1 DESCRIPTION

Base of the root modules that authenticate a user through the portal sources (SAML,
OAuth, MFA, ...) on behalf of another portal page: SponsorSSO for the sponsor activation
link, StatusSSO for the self-service login.

That page sends the browser here with a callback and a state. The chained modules
authenticate the user, and the result (pid, source, state, ...) is stored under a random
token before redirecting back to the callback. Each root module has its own settings and
its own token namespace, so a token can't be used on the page of another one, nor be
exchanged for an admin session (RootSSO).

A subclass defines cache, sso_config_section, sso_name, sso_target and callback_path_regex.

=cut

use Moose;
extends 'captiveportal::DynamicRouting::Module::RootSSO';

use pf::log;
use pf::constants qw($TRUE $FALSE);

# Sources of the internal class that don't prove who the user is: Kickbox only checks that
# an e-mail address exists, the password of the day is shared
our %UNTRUSTED_SOURCE_TYPES = map { $_ => 1 } qw(Kickbox Potd);

=head2 is_valid_callback_path

The token is only sent to the page this root module is for

=cut

sub is_valid_callback_path {
    my ($self, $uri) = @_;
    # ?token= is appended to the callback
    return $FALSE if defined($uri->query) || defined($uri->fragment);
    return ($uri->path // '') =~ $self->callback_path_regex ? $TRUE : $FALSE;
}

=head2 execute_child

Keep the state of the page that started the login, it is given back with the token

=cut

before 'execute_child' => sub {
    my ($self) = @_;
    my $request = $self->app->request;
    $self->app->session->{sso_state} = $request->param('state') if $request->param('callback');
};

=head2 is_trusted_source

Whether the source proves who the user is. A guest source (Email, SMS, Null, ...) lets
a visitor choose their identity, so it can't be used to log in as an existing user.

=cut

sub is_trusted_source {
    my ($self, $source) = @_;
    return $FALSE unless defined($source);
    return $TRUE if $source->base_type eq 'OAuth';
    return ($source->class eq 'internal' && !$UNTRUSTED_SOURCE_TYPES{$source->type}) ? $TRUE : $FALSE;
}

=head2 can_issue_token

Any user authenticated by a trusted source gets a token: the page it is for checks the rights of the user

=cut

sub can_issue_token {
    my ($self) = @_;
    my $source = $self->app->session->{source};
    unless ($self->is_trusted_source($source)) {
        get_logger->warn($self->sso_name . " denied for " . ($self->username // 'unknown user') . ": source " . (defined($source) ? $source->id : 'unknown') . " can't be used for a single sign-on");
        return $FALSE;
    }
    return $TRUE;
}

=head2 execute_actions

Record which source authenticated the user and the state of the page that started the login

=cut

before 'execute_actions' => sub {
    my ($self) = @_;
    my $source = $self->app->session->{source};
    $self->new_node_info->{source_id} = $source->id if defined($source);
    $self->new_node_info->{sso_state} = $self->app->session->{sso_state};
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

