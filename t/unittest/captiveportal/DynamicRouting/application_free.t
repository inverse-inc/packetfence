#!/usr/bin/perl

=head1 NAME

application_free

=head1 DESCRIPTION

The portal application and its modules are freed once the request is done:
the references that point back up the tree (module app, parent and renderer,
application request) are weak

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t /usr/local/pf/html/captive-portal/lib);
    use setup_test_config;
}

use Test::More tests => 10;
use Test::NoWarnings;
use Scalar::Util qw(weaken);
use pf::Connection::ProfileFactory;
use captiveportal::DynamicRouting::Application;
use captiveportal::DynamicRouting::Module::Root;
use captiveportal::DynamicRouting::Module::Chained;

# A request whose environment holds the stash, as the Catalyst one does
{
    package test_request;
    sub new { bless { env => { stash => {} } }, $_[0] }
    sub parameters { {} }
    sub stash { $_[0]{env}{stash} }
}

my $profile = pf::Connection::ProfileFactory->instantiate("00:11:22:33:44:55");

my ($app_ref, $request_ref, $root_ref, $child_ref, $dynamic_ref);
{
    my $request = test_request->new;
    my $app = captiveportal::DynamicRouting::Application->new(
        user_session => {},
        session => {},
        profile => $profile,
        request => $request,
        root_module_id => 'root',
    );
    $request->stash->{application} = $app;

    my $root = captiveportal::DynamicRouting::Module::Root->new(id => 'root', app => $app, modules_order => ['child']);
    my $child = captiveportal::DynamicRouting::Module::Chained->new(id => 'child', app => $app, parent => $root, modules_order => ['dynamic']);
    $root->add_module($child);
    $app->root_module($root);
    # A module created on the fly
    $child->add_module(captiveportal::DynamicRouting::Module::Chained->new(id => 'dynamic', app => $app, parent => $child, modules_order => []));

    ($app_ref, $request_ref, $root_ref, $child_ref, $dynamic_ref) = ($app, $request, $root, $child, $child->module_map->{dynamic});
    weaken($_) for ($app_ref, $request_ref, $root_ref, $child_ref, $dynamic_ref);
    undef $root;
    undef $child;

    # Only the request (through the stash) keeps the tree during the request
    is($dynamic_ref && $dynamic_ref->app, $app, 'a module created on the fly reaches the application');
    is($dynamic_ref && $dynamic_ref->parent && $dynamic_ref->parent->parent, $app->root_module, 'and the root module through its parents');
    is($dynamic_ref && $dynamic_ref->renderer, $child_ref, 'its renderer is its parent');
    is($app->request, $request, 'the application reaches the request');
}

ok(!defined $app_ref, 'the application is freed after the request');
ok(!defined $request_ref, 'the request is freed');
ok(!defined $root_ref, 'the root module is freed');
ok(!defined $child_ref, 'a child module is freed');
ok(!defined $dynamic_ref, 'a module created on the fly is freed');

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
