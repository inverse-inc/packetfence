package pf::UnifiedApi::Controller::Users;

=head1 NAME

pf::UnifiedApi::Controller::User -

=cut

=head1 DESCRIPTION

pf::UnifiedApi::Controller::User

=cut

use strict;
use warnings;
use Mojo::Base 'pf::UnifiedApi::Controller::Crud';
use pf::dal::person;
use pf::dal::node;
use pf::log;
use pf::dal::security_event;
use pf::security_event;
use pf::constants;
use pf::person qw(person_security_events person_unassign_nodes person_delete person_modify);
use pf::node;
use pf::lookup::person;
use pf::constants qw($default_pid);
use pf::constants::realm;
use pf::error qw(is_error is_success);
use pf::UnifiedApi::Search::Builder::Users;
use pf::lookup::person qw();
use pf::activation;
use pf::constants::Connection::Profile qw($DEFAULT_PROFILE);
use pf::admin_roles;
use pf::UnifiedApi::Controller::Nodes ();
use pf::Authentication::constants ();
use pf::nodecategory ();
use pf::UnifiedApi::Controller::Users::Password ();

has 'search_builder_class' => 'pf::UnifiedApi::Search::Builder::Users';

has dal => 'pf::dal::person';
has url_param_name => 'user_id';
has primary_key => 'pid';

=head2 create_data_update

create_data_update

=cut

sub create_data_update {
    my ($self, $data) = @_;
    if (exists $data->{sponsor} && length($data->{sponsor})) {
        return;
    }

    $data->{sponsor} = $self->stash->{current_user};
    return ;
}

=head2 cleanup_item

Remove the password field from the item

=cut

sub cleanup_item {
    my ($self, $item) = @_;
    if (exists $item->{password}) {
        $item->{has_password} =  defined (delete $item->{password}) ? $self->json_true : $self->json_false;
    }
    $item = $self->SUPER::cleanup_item($item);
    if (exists $item->{category}) {
        $item->{category_name} = delete $item->{category};
    }

    if (exists $item->{category_id}) {
        $item->{category} = delete $item->{category_id};
    }

    return $item;
}

=head2 unassign_nodes

unassign user nodes

=cut

sub unassign_nodes {
    my ($self) = @_;
    my $pid = $self->id;
    my $count = person_unassign_nodes($pid);
    if (!defined $count) {
        return $self->render_error(500, "Unable the unassign nodes for $pid");
    }

    return $self->render(json => {count => $count});
}

=head2 security_events

security_events

=cut

sub security_events {
    my ($self) = @_;
    my $pid = $self->id;
    my @security_events = eval {
        map { $_->{release_date} = '' if ($_->{release_date} eq '0000-00-00 00:00:00'); $_ } person_security_events($pid)
    };
    if ($@) {
        return $self->render_error(500, "Can't fetch security events from database.");
    }

    return $self->render(json => { items => \@security_events });
}

=head2 bulk_register

bulk_register

=cut

sub bulk_register {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    ($status, my $iter) = pf::dal::node->search(
        -columns => [qw(mac pid node.category_id)],
        -where => {
            pid => { -in => $items},
            status => { "!=" => $pf::node::STATUS_REGISTERED }
        },
        -with_class => undef,
    );

    my ($indexes, $results) = bulk_init_results($items, 'nodes');
    my $nodes = $iter->all;
    for my $node (@$nodes) {
        my $pid = delete $node->{pid};
        my $mac = $node->{mac};
        my ($result, $msg) = node_register($mac, $pid, category_id => delete $node->{category_id});
        my %status = ( mac => $mac );
        if ($result) {
            $node->{status} = 200;
            pf::enforcement::reevaluate_access($mac, "admin_modify");
        } else {
            $node->{status} = 422;
            $node->{message} = $msg // '';
        }

        push @{$results->[$indexes->{$pid}]{nodes}}, $node;
    }

    return $self->render(json => { items => $results });
}

=head2 bulk_deregister

bulk_deregister

=cut

sub bulk_deregister {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    ($status, my $iter) = pf::dal::node->search(
        -columns => [qw(mac pid)],
        -where => {
            pid => { -in => $items},
            status => { "!=" => $pf::node::STATUS_UNREGISTERED }
        },
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error($status, "Error finding nodes");
    }

    my ($indexes, $results) = bulk_init_results($items, 'nodes');
    my $nodes = $iter->all;
    for my $node (@$nodes) {
        my $pid = delete $node->{pid};
        my $mac = $node->{mac};
        my $result = node_deregister($mac);
        if ($result) {
            $node->{status} = 200;
            pf::enforcement::reevaluate_access($mac, "admin_modify");
        } else {
            $node->{status} = 422;
        }

        push @{$results->[$indexes->{$pid}]{nodes}}, $node;
    }

    return $self->render(json => { items => $results });
}

sub create_obj {
    my ($self, $data) = @_;
    my $obj = $self->dal->new($data);
    my $status = $data->{pid_overwrite} ? $obj->create_or_update() : $obj->insert();
    if (is_error($status)) {
        return ($status, {message => $self->status_to_error_msg($status)});
    }

    return ($status, $obj);
}

=head2 bulk_close_security_events

bulk_close_security_events

=cut

sub bulk_close_security_events {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    ($status, my $iter) = pf::dal::security_event->search(
        -where => {
            'node.pid' => { -in => $items},
            'security_event.status' => "open",
        },
        -columns => [qw(security_event.security_event_id security_event.mac node.pid)],
        -from => [-join => qw(security_event <=>{security_event.security_event_id=class.security_event_id} class), '=>{security_event.mac=node.mac}', 'node'],
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error($status, "Error finding security_events");
    }

    my ($indexes, $results) = bulk_init_results($items, 'security_events');
    my $security_events = $iter->all;
    for my $security_event (@$security_events) {
        my $pid = delete $security_event->{pid};
        my $mac = $security_event->{mac};
        my $index = $indexes->{$pid};
        if (security_event_force_close($mac, $security_event->{security_event_id})) {
            pf::enforcement::reevaluate_access($mac, "admin_modify");
            $security_event->{status} = 200;
        } else {
            $security_event->{status} = 422;
        }

        push @{$results->[$indexes->{$pid}]{security_events}}, $security_event;
    }

    return $self->render(json => { items => $results });
}

=head2 close_security_events

close_security_events

=cut

sub close_security_events {
    my ($self) = @_;

    my ($status, $iter) = pf::dal::security_event->search(
        -where => {
            'node.pid' => $self->id,
            'security_event.status' => "open",
        },
        -columns => [qw(security_event.security_event_id security_event.mac)],
        -from => [-join => qw(security_event <=>{security_event.security_event_id=class.security_event_id} class), '=>{security_event.mac=node.mac}', 'node'],
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error($status, "Error finding security_events");
    }
    my $results = [];
    my $security_events = $iter->all;
    for my $security_event (@$security_events) {
        my $mac = $security_event->{mac};
        if (security_event_force_close($mac, $security_event->{security_event_id})) {
            pf::enforcement::reevaluate_access($mac, "admin_modify");
            $security_event->{status} = 200;
        } else {
            $security_event->{status} = 422;
        }

        push @$results, $security_event;
    }

    return $self->render(json => { items => $results });
}

=head2 bulk_apply_security_event

bulk_apply_security_event

=cut

sub bulk_apply_security_event {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    my $security_event_id = $data->{security_event_id};
    ($status, my $iter) = pf::dal::node->search(
        -columns => [qw(mac pid)],
        -where => {
            pid => { -in => $items},
        },
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error($status, "Error finding nodes");
    }

    my ($indexes, $results) = bulk_init_results($items, 'security_events');
    my $nodes = $iter->all;
    for my $node (@$nodes) {
        my $pid = delete $node->{pid};
        my $mac = $node->{mac};
        $node->{'security_event_id'} = $security_event_id;
        my ($last_id) = security_event_add($mac, $security_event_id, ( 'force' => $TRUE ));
        if ($last_id > 0) {
            $node->{status} = 200;
            $node->{security_event_id} = $last_id;
        } else {
            $node->{status} = 422;
        }
        push @{$results->[$indexes->{$pid}]{security_events}}, $node;
    }

    return $self->render(json => { items => $results });
}

=head2 bulk_reevaluate_access

bulk_reevaluate_access

=cut

sub bulk_reevaluate_access {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    ($status, my $iter) = pf::dal::node->search(
        -columns => [qw(mac pid)],
        -where => {
            pid => { -in => $items},
        },
        -with_class => undef,
    );
    if (is_error($status)) {
        return $self->render_error($status, "Error finding nodes");
    }

    my ($indexes, $results) = bulk_init_results($items, 'nodes');
    my $nodes = $iter->all;
    for my $node (@$nodes) {
        my $pid = delete $node->{pid};
        my $result = pf::enforcement::reevaluate_access($node->{mac}, "admin_modify");
        $node->{status} = $result ? 200 : 422;
        push @{$results->[$indexes->{$pid}]{nodes}}, $node;
    }

    return $self->render(json => { items => $results });
}

=head2 bulk_init_results

bulk_init_results

=cut

sub bulk_init_results {
    my ($items, $key) = @_;
    my $i = 0;
    my %index = map { $_ => $i++ } @$items;
    my @results = map { { pid => $_, (defined $key ? ($key => [] ) : ()) } } @$items;
    return (\%index, \@results);
}

=head2 bulk_fingerbank_refresh

bulk_fingerbank_refresh

=cut

sub bulk_fingerbank_refresh {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    ($status, my $iter) = pf::dal::node->search(
        -columns => [qw(mac pid)],
        -where => {
            pid => { -in => $items},
        },
        -with_class => undef,
    );
    if (is_error($status)) {
        return $self->render_error($status, "Error finding nodes");
    }

    my ($indexes, $results) = bulk_init_results($items, 'nodes');
    my $nodes = $iter->all;
    for my $node (@$nodes) {
        my $mac = $node->{mac};
        my $pid = delete $node->{pid};
        my $result = pf::fingerbank::process($mac, $TRUE);
        $node->{status} = $result ? 200 : 422;
        push @{$results->[$indexes->{$pid}]{nodes}}, $node;
    }

    return $self->render(json => { items => $results });
}


=head2 do_bulk_update_field

do_bulk_update_field

=cut

sub do_bulk_update_field {
    my ($self, $field, $validator) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    # Changing the nodes of the users requires NODES_UPDATE (without admin
    # roles, the request doesn't come from the admin API frontend)
    my $roles = $self->stash->{admin_roles} // [];
    if (@$roles && !admin_can($roles, 'NODES_UPDATE')) {
        return $self->render_error(403, "NODES_UPDATE is required");
    }

    my $items = $data->{items} // [];
    my $value = $data->{$field};
    if ($validator) {
        ($status, my $msg) = $validator->($self, $value);
        if (is_error($status)) {
            return $self->render_error($status, $msg);
        }
    }
    ($status, my $iter) = pf::dal::node->search(
        -columns => [qw(mac pid)],
        -where => {
            pid => { -in => $items },
            "node.${field}" => [ {"!=" => $value}, defined $value ? ({"=" => undef} ) : () ],
        },
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error($status, "Error finding nodes");
    }

    my ($indexes, $results) = bulk_init_results($items, 'nodes');
    my $nodes = $iter->all;
    for my $node (@$nodes) {
        my $mac = $node->{mac};
        my $pid = delete $node->{pid};
        my $result = node_modify($mac, $field => $value);
        if ($result) {
            $node->{status} = 200;
            pf::enforcement::reevaluate_access($mac, "admin_modify");
        } else {
            $node->{status} = 422;
        }

        push @{$results->[$indexes->{$pid}]{nodes}}, $node;
    }

    return $self->render( status => 200, json => { items => $results } );
}

=head2 bulk_apply_role

bulk_apply_role

=cut

sub bulk_apply_role {
    my ($self) = @_;
    return $self->do_bulk_update_field('category_id', \&pf::UnifiedApi::Controller::Nodes::validate_bulk_category_id);
}

=head2 bulk_apply_bypass_role

bulk_apply_bypass_role

=cut

sub bulk_apply_bypass_role {
    my ($self) = @_;
    return $self->do_bulk_update_field('bypass_role_id', \&pf::UnifiedApi::Controller::Nodes::validate_bulk_bypass_role_id);
}

=head2 bulk_delete

bulk_delete

=cut

sub bulk_delete {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    my ($indexes, $results) = bulk_init_results($items);
    for my $pid ( @$items ) {
        my ($status, $msg) = _can_remove($pid);
        if (is_success($status)) {
            ($status, $msg) = $self->_can_manage_user($pid);
        }
        if(is_success($status)) {
            person_unassign_nodes($pid);
            person_delete($pid);
            $results->[$indexes->{$pid}]->{status} = 200;
        }
        else {
            $results->[$indexes->{$pid}]->{status} = $status;
            $results->[$indexes->{$pid}]->{msg} = $msg;
        }
    }

    return $self->render(json => { items => $results });
}

=head2 bulk_import

bulk_import

=cut

sub bulk_import {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];
    my $count = @$items;
    if ($count == 0) {
        return $self->render(json => { items => [] });
    }

    my $stopOnError = $data->{stopOnFirstError};
    my @results;
    $#results = $count - 1;
    my $i;
    for ($i=0;$i<$count;$i++) {
        my $result = $self->import_item($data, $items->[$i]);
        $results[$i] = $result;
        $status = $result->{status} // 200;
        if ($stopOnError && $status == 422) {
            $i++;
            last;
        }
    }

    for (;$i<$count;$i++) {
        my $item = $items->[$i];
        my $result = { item => $item, status => 424, message => "Skipped" };
        $results[$i] =  $result;
        my @errors = $self->import_item_check_for_errors($data, $item);
        if (@errors) {
            $result->{errors} = \@errors;
        }
    }

    return $self->render(json => { items => \@results });
}

sub import_item {
    my ($self, $request, $item) = @_;
    my @errors = $self->import_item_check_for_errors($request, $item);
    if (@errors) {
        return { item => $item, errors => \@errors, message => 'Cannot save user', status => 422 };
    }

    my $pid = $item->{pid};
    $item->{sponsor} //= $self->stash->{current_user};
    my $exists = pf::person::person_exist($pid);
    if ($exists) {
        if ($request->{ignoreUpdateIfExists}) {
            return { item => $item, status => 409, message => "Skip already exists", isNew => $self->json_false } ;
        }
    } else {
        if ($request->{ignoreInsertIfNotExists}) {
            return { item => $item, status => 404, message => "Skip does not exists", isNew => $self->json_true} ;
        }
    }

    my $result = person_modify($pid, %$item);
    if (!$result) {
        return { item => $item, status => 422, message => "Cannot save user"};
    }

    my @actions = (
        { type => 'valid_from', value => $item->{valid_from} },
        { type => 'expiration', value => $item->{expiration} },
        @{$item->{actions} // []}
    );
    $result = pf::password::generate($pid, \@actions, $item->{password});

    return { item => $item, status => 200, password => $result, isNew => ( $exists ? $self->json_false : $self->json_true ) };
}

sub import_item_check_for_errors {
    my ($self, $request,  $item) = @_;
    my @errors;
    my $logger = get_logger();
    for my $f (qw(pid)) {
        if ((!exists $item->{$f}) || !(defined ($item->{$f})) || length($item->{$f}) == 0) {
            push @errors, { field => $f, message => "Missing $f" };
        }
    }

    my $pid = $item->{pid};
    if ($pid) {
        if($pid !~ /$pf::person::PID_RE/) {
            my $message = "Invalid PID ($pid)";
            $logger->debug($message);
            push @errors, { field => "pid", message => $message };
        }

        if ($pid eq $default_pid || $pid eq $admin_pid) {
            push @errors, { field => "pid", message => "$pid cannot be updated via bulk import"};
        }
    }


    if ($item->{'email'} && $item->{'email'} !~ /^[A-z0-9_.-]+@[A-z0-9_-]+(\.[A-z0-9_-]+)*\.[A-z]{2,6}$/) {
        push @errors, { field => "email", message => 'invalid format' };
    }

    my $roles = $self->stash->{admin_roles};
    my $actions = $item->{actions} // [];
    if (ref($actions) ne 'ARRAY' || grep { ref($_) ne 'HASH' } @$actions) {
        push @errors, { field => "actions", message => 'must be a list of actions' };
    } else {
        # every action is checked, as pf::password::generate applies all of them
        push @errors, map {
            pf::UnifiedApi::Controller::Users::Password::validate_fields($roles, $_)
        } _password_fields_from_actions($actions);
    }

    if ($pid && !pf::UnifiedApi::Controller::Users::Password::can_manage_user($roles, $self->stash->{current_user}, $pid)) {
        push @errors, { field => "pid", message => "Not allowed to change the password of $pid" };
    }

    return @errors;
}

=head2 _password_fields_from_actions

Returns the password field that each import action sets (one hash per
action), to check them like the fields of a password update

=cut

sub _password_fields_from_actions {
    my ($actions) = @_;
    my %field_of_action = (
        $Actions::SET_ACCESS_LEVEL    => 'access_level',
        $Actions::SET_ACCESS_DURATION => 'access_duration',
        $Actions::SET_UNREG_DATE      => 'unregdate',
    );
    my @fields;
    for my $action (@$actions) {
        my $type = $action->{type} // '';
        my $value = $action->{value};
        if (my $field = $field_of_action{$type}) {
            push @fields, { $field => $value };
        } elsif ($type eq $Actions::SET_ROLE) {
            push @fields, { category => pf::nodecategory::nodecategory_lookup($value) // $value };
        }
    }

    return @fields;
}

sub can_remove {
    my ($self) = @_;
    my ($status, $msg) = _can_remove($self->id);
    if (is_error($status)) {
        return ($status, $msg);
    }

    return $self->_can_manage_user($self->id);
}

=head2 can_update

can_update

=cut

sub can_update {
    my ($self) = @_;
    return $self->_can_manage_user($self->id);
}

sub _can_manage_user {
    my ($self, $pid) = @_;
    if (!pf::UnifiedApi::Controller::Users::Password::can_manage_user($self->stash->{admin_roles}, $self->stash->{current_user}, $pid)) {
        return (403, "Not allowed to change the user $pid");
    }

    return (200, '');
}

sub _can_remove {
    my ($id) = @_;
    if(exists $pf::constants::BUILTIN_USERS{$id}) {
        return (422, "Cannot delete a built-in user");
    }
    else {
        return (200, '');
    }
}

sub post_delete {
    my ($self) = @_;
    my $item = $self->item;
    my $source = $item->{source};
    for my $ctx ('', @pf::constants::realm::CONTEXTS) {
        pf::lookup::person::clear_lookup_person($self->id, $item->{source}, $ctx);
    }

}

=head2 password_reset

Send password reset email to a single user

=cut

sub password_reset {
    my ($self) = @_;
    my $pid = $self->id;
    my $logger = get_logger();

    # Get user details
    my ($status, $iter) = pf::dal::person->search(
        -columns => [qw(person.pid person.email person.portal)],
        -where => { 'person.pid' => $pid },
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error(500, "Error finding user");
    }

    my $user = $iter->next;
    if (!$user) {
        return $self->render_error(404, "User not found");
    }

    if (!pf::UnifiedApi::Controller::Users::Password::can_manage_user($self->stash->{admin_roles}, $self->stash->{current_user}, $pid)) {
        return $self->render_error(403, "Not allowed to change the password of $pid");
    }

    my $email = $user->{email};
    if (!$email) {
        return $self->render_error(422, "User has no email address");
    }

    # Send password reset email (admin API - no rate limiting)
    my $portal = $user->{portal} // $DEFAULT_PROFILE;
    my ($success, $result) = pf::activation::admin_send_password_reset($pid, $email, $portal, ());

    if ($success) {
        $logger->info("Password reset email sent to $email for user $pid");
        return $self->render(json => { message => "Password reset email sent", pid => $pid, email => $email }, status => 200);
    } else {
        $logger->error("Failed to send password reset email to $email for user $pid: $result");
        return $self->render_error(422, $result);
    }
}

=head2 bulk_password_reset

Send password reset emails to multiple users

=cut

sub bulk_password_reset {
    my ($self) = @_;
    my ($status, $data) = $self->parse_json;
    if (is_error($status)) {
        return $self->render(json => $data, status => $status);
    }

    my $items = $data->{items} // [];

    if (@$items == 0) {
        return $self->render(json => { items => [] });
    }

    # Get user details for all requested pids
    ($status, my $iter) = pf::dal::person->search(
        -columns => [qw(person.pid person.email person.portal)],
        -where => { 'person.pid' => { -in => $items } },
        -with_class => undef,
    );

    if (is_error($status)) {
        return $self->render_error(500, "Error finding users");
    }

    # Build a hash of pid => user data
    my %users;
    while (my $user = $iter->next) {
        $users{$user->{pid}} = $user;
    }

    my ($indexes, $results) = bulk_init_results($items);

    for my $pid (@$items) {
        my $result = $results->[$indexes->{$pid}];

        # Check if user exists
        if (!exists $users{$pid}) {
            $result->{status} = 404;
            $result->{message} = "User not found";
            next;
        }

        if (!pf::UnifiedApi::Controller::Users::Password::can_manage_user($self->stash->{admin_roles}, $self->stash->{current_user}, $pid)) {
            $result->{status} = 403;
            $result->{message} = "Not allowed to change the password of $pid";
            next;
        }

        my $user = $users{$pid};
        my $email = $user->{email};

        # Check if user has email
        if (!$email) {
            $result->{status} = 422;
            $result->{message} = "User has no email address";
            next;
        }

        # Send password reset email (admin API - no rate limiting)
        my $portal = $user->{portal} // $DEFAULT_PROFILE;
        my ($success, $msg) = pf::activation::admin_send_password_reset($pid, $email, $portal, ());

        if ($success) {
            $result->{status} = 200;
            $result->{email} = $email;
            $result->{message} = "Password reset email sent";
        } else {
            $result->{status} = 422;
            $result->{message} = $msg;
        }
    }

    return $self->render(json => { items => $results });
}

=head2 fields_to_mask

fields_to_mask

=cut

sub fields_to_mask { qw(password psk) }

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
