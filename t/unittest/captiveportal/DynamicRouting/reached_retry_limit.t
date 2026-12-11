#!/usr/bin/perl

=head1 NAME

reached_retry_limit

=head1 DESCRIPTION

The portal retry limits allow exactly the configured number of attempts:
with a limit of N the attempts 1 to N go through and the attempt N+1 is
refused (#9806). A PIN resend counts against the SMS request limit, 5 by
default, not against the PIN retry limit.

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t /usr/local/pf/html/captive-portal/lib);
    use setup_test_config;
}

use Test::More tests => 19;
use Test::NoWarnings;
use captiveportal::DynamicRouting::Application;
use captiveportal::Base::Controller;
use captiveportal::DynamicRouting::Module::Authentication::SMS;
use pf::Connection::ProfileFactory;

# A user cache that keeps the values in a hash
{
    package test_cache;
    sub new { bless { data => {} }, $_[0] }
    sub get { $_[0]{data}{$_[1]} }
    sub set { $_[0]{data}{$_[1]} = $_[2] }
}

# Something with a user cache and a profile, as the application and the Catalyst context
{
    package test_holder;
    sub new { bless { cache => test_cache->new, profile => { _block_interval => 60 } }, $_[0] }
    sub user_cache { $_[0]{cache} }
    sub profile { $_[0]{profile} }
}

my %implementations = (
    'DynamicRouting::Application' => sub {
        my ($holder, $key, $max) = @_;
        captiveportal::PacketFence::DynamicRouting::Application::reached_retry_limit($holder, $key, $max);
    },
    'Base::Controller' => sub {
        my ($holder, $key, $max) = @_;
        captiveportal::Base::Controller::reached_retry_limit(undef, $holder, $key, $max);
    },
);

for my $name (sort keys %implementations) {
    my $check = $implementations{$name};

    my $holder = test_holder->new;
    my @refused = map { $check->($holder, 'sms_retries', 5) ? 1 : 0 } 1 .. 6;
    is_deeply(\@refused, [0, 0, 0, 0, 0, 1], "$name: a limit of 5 allows 5 attempts and refuses the 6th");

    $holder = test_holder->new;
    ok(!$check->($holder, 'sms_retries', 1), "$name: a limit of 1 allows the first attempt");
    ok($check->($holder, 'sms_retries', 1), "$name: a limit of 1 refuses the second attempt");

    $holder = test_holder->new;
    ok(!(grep { $check->($holder, 'sms_retries', 0) } 1 .. 10), "$name: a limit of 0 never refuses");

    $holder = test_holder->new;
    $check->($holder, 'sms_retries', 2) for 1 .. 2;
    ok(!$check->($holder, 'login_retries', 2), "$name: the counters of different keys are independent");

    $holder = test_holder->new;
    $check->($holder, 'sms_retries', 2);
    is($holder->user_cache->get('sms_retries'), 1, "$name: the first attempt is stored as 1");
}

# A resend counts against the SMS request limit
{
    package test_sms_app;
    sub new { bless { keys => [], flash => {}, profile => { _sms_pin_retry_limit => 5, _sms_request_limit => 3 } }, $_[0] }
    sub reached_retry_limit { my ($self, $key, $max) = @_; push @{$self->{keys}}, [$key, $max]; 1 }
    sub profile { $_[0]{profile} }
    sub flash { $_[0]{flash} }

    package test_sms_module;
    sub new { bless { app => test_sms_app->new, prompted => 0 }, $_[0] }
    sub app { $_[0]{app} }
    sub prompt_pin { $_[0]{prompted}++ }
}

my $sms = test_sms_module->new;
captiveportal::PacketFence::DynamicRouting::Module::Authentication::SMS::resend($sms);
is_deeply($sms->app->{keys}, [['sms_request_limit', 3]], 'a resend is checked against the SMS request limit only');
ok($sms->app->flash->{error}, 'a resend over the limit sets an error');
is($sms->{prompted}, 1, 'and prompts for the PIN again');

# A PIN submission is checked against the PIN retry limit
$sms = test_sms_module->new;
captiveportal::PacketFence::DynamicRouting::Module::Authentication::SMS::validation($sms);
is_deeply($sms->app->{keys}, [['sms_retries', 5]], 'a PIN submission is checked against the PIN retry limit');

# Both SMS limits are set by default, so resends are limited out of the box
my $profile = pf::Connection::ProfileFactory->instantiate("00:11:22:33:44:55");
is($profile->{_sms_request_limit}, 5, "the default SMS request limit is 5");
is($profile->{_sms_pin_retry_limit}, 5, "the default SMS PIN retry limit is 5");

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
