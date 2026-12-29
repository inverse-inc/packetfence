#!/usr/bin/perl

=head1 NAME

Switches

=cut

=head1 DESCRIPTION

unit test for Switches

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 109;
use List::Util qw(first);
use Test::Mojo;
use Utils;
use pf::ConfigStore::Switch;
use pf::util::pfqueue;
use JSON::PP::Boolean;
use Test2::Tools::Compare qw(hash field etc);

my ($fh, $filename) = Utils::tempfileForConfigStore("pf::ConfigStore::Switch");

#This test will running last
use Test::NoWarnings;
my $t = Test::Mojo->new('pf::UnifiedApi');

my $collection_base_url = '/api/v1/config/switches';

my $base_url = '/api/v1/config/switch';

my @roles = qw(registration isolation inline Machine REJECT User custom1 default gaming guest normal r1 r2 r3 voice);
my $roles_allowed = [ map { {text => $_, value => $_} } @roles];
my $false = bless( do{\(my $o = 0)}, 'JSON::PP::Boolean' );
my $true = bless( do{\(my $o = 1)}, 'JSON::PP::Boolean' );
my $cs  = pf::ConfigStore::Switch->new();
my $defaults = $cs->read('defaults');


{

    $t->post_ok(
        $collection_base_url => json => {
            type => 'Cisco::Cisco_IOS_15_5',
            id                     => "33:44:55:22:33:44",
            voiceVlan              => '222',
            description            => "Bob",
            registrationAccessList => "permit ip any any\n" x 80,

        }
    )->status_is(422);
}

{

    my $id =  "arubra.packetfence.org";
    $t->post_ok(
        $collection_base_url => json => {
            type => 'Aruba',
            id                     => $id,
            voiceVlan              => '222',
            description            => "Bob",

        }
    )->status_is(422);

    $t->post_ok(
        $collection_base_url => json => {
            type => 'Aruba::Instant',
            id                     => $id,
            voiceVlan              => '222',
            description            => "Bob",

        }
    )->status_is(201);

    $t->get_ok("$base_url/$id")
    ->status_is(200);
}

{

    $t->post_ok(
        $collection_base_url => json => {
            type => 'Cisco::Cisco_IOS_15_5',
            id                     => "33:44:55:22:33:99",
            voiceVlan              => '222',
            description            => "Bob",
            ACLsLimit              => 80,
            registrationAccessList => "permit ip any any\n" x 80,

        }
    )->status_is(201);
}

$t->options_ok($collection_base_url)
  ->status_is(200);

my $json = $t->tx->res->json;

Test2::Tools::Compare::is(
    $json->{meta},
    hash {
        field normalVlan => {
            default     => undef,
            type        => 'string',
            required    => $false,
            placeholder => 1,
        };
        field isolationVlan => {
            default     => undef,
            type        => 'string',
            required    => $false,
            placeholder => 2
        };
        field registrationVlan => {
            default     => undef,
            type        => 'string',
            required    => $false,
            placeholder => 3
        };
        field guestVlan => {
            default     => undef,
            type        => 'string',
            required    => $false,
            placeholder => 5
        };
        field voiceVlan => {
            default     => undef,
            type        => 'string',
            required    => $false,
            placeholder => 10
        };
        field custom1Vlan => {
            default     => undef,
            type        => 'string',
            required    => $false,
            placeholder => 'patate'
        };
        etc();
    },
    "Placeholders for VlanMapping is correct"
);

$t->post_ok($collection_base_url => json => { id => "172.16.9.1", type => 'Cisco::ASA', description => "ss"})
  ->status_is(201)
  ->json_is( '/warnings/0/code', 10002);

$t->post_ok($collection_base_url => json => { id => "172.16.9.2", type => 'Cisco::ASA', description => "ss", UseDownloadableACLs => 'enabled'})
  ->status_is(201)
  ->json_is( '/warnings/0/code', 10001);

$t->post_ok($collection_base_url => json => { id => "blahasas", description => "ss"})
  ->status_is(422);

$t->post_ok($collection_base_url => json => { id => "172.16.8.20/32", description => "ss"})
  ->status_is(201);

$t->post_ok($collection_base_url => json => { id => "172.16.8.20", description => "ss"})
  ->status_is(409);

$t->get_ok( "$base_url/172.16.8.20" )
  ->status_is(200);

$t->get_ok( "$base_url/172.16.8.20%2f32" )
  ->status_is(404);

{
    my $id = '111.1.1.1';
    my $switch_url = "$base_url/$id";
    my $group_id = 'bug-5482';
    my $group_url = "/api/v1/config/switch_group/$group_id";
    $t->patch_ok( $switch_url => json => { voiceVlan => 501 })
        ->status_is(200);
    $t->patch_ok( $group_url => json => { voiceRole => "zammit" });
    $t->get_ok( $group_url  )
      ->status_is(200)
      ->json_is("/item/voiceRole", "zammit")
      ->json_is(
        "/item/ControllerRoleMapping",
        [
            {
                'role'            => 'inline',
                'controller_role' => 'inline'
            },
            {
                'role'            => 'isolation',
                'controller_role' => ''
            },
            {
                'role'            => 'normal',
                'controller_role' => ''
            },
            {
                'role'            => 'registration',
                'controller_role' => ''
            },
            {
                'role'            => 'voice',
                'controller_role' => 'zammit'
            }
        ]
    );

    $t->get_ok( $switch_url  )
      ->status_is(200)
      ->json_is("/item/voiceRole", "zammit")
      ->json_is("/item/ControllerRoleMapping", [
            {
                'role'            => 'inline',
                'controller_role' => 'inline'
            },
            {
                'role'            => 'isolation',
                'controller_role' => ''
            },
            {
                'role'            => 'normal',
                'controller_role' => ''
            },
            {
                'role'            => 'registration',
                'controller_role' => ''
            },
            {
                'role'            => 'voice',
                'controller_role' => 'zammit'
            }
      ]);

    $t->patch_ok( $switch_url => json => { voiceVlan => undef })
        ->status_is(200);

    $t->get_ok( $group_url )
        ->status_is(200)
        ->json_is("/item/voiceVlan", 500);

    $t->get_ok( $switch_url  )
      ->status_is(200)
      ->json_is("/item/voiceVlan", "500")
      ->json_is("/item/group", $group_id);
}

$t->get_ok($collection_base_url)
  ->status_is(200);

$t->post_ok($collection_base_url => json => {})
  ->status_is(422);

$t->post_ok($collection_base_url => json => { id => "33:44:55:22:33:44", voiceVlan => '222', description => "Bob" })
  ->status_is(201);

$t->get_ok("$base_url/33:44:55:22:33:44")
  ->status_is(200)
  ->json_is("/item/id", "33:44:55:22:33:44")
  ->json_is("/item/voiceVlan", "222")
  ;

$t->post_ok($collection_base_url, {'Content-Type' => 'application/json'} => '{')
  ->status_is(400);

$t->get_ok("$base_url/172.16.0.0%2f16")
  ->status_is(200);

$t->get_ok("$base_url/172.16.0.0~16")
  ->status_is(200);

$t->patch_ok("$base_url/172.16.8.24" => json => {RoleMap => undef})
  ->status_is(200);

$t->get_ok("$base_url/172.16.8.24")
  ->status_is(200)
  ->json_is('/item/RoleMap', 'N');

$t->patch_ok("$base_url/172.16.8.24" => json => {RoleMap => 'Y'})
  ->status_is(200);

$t->get_ok("$base_url/172.16.8.24")
  ->status_is(200)
  ->json_is('/item/RoleMap', 'Y');

$t->get_ok("$base_url/172.16.8.37")
  ->status_is(200)->json_is(
    '/item/registrationAccessList',
    "permit udp any range bootps 65347 any range bootpc 65348\ndeny ip any any"
  )
  ->json_is(
    '/item/AccessListMapping',
    [
        {
            accesslist =>
"permit udp any range bootps 65347 any range bootpc 65348\ndeny ip any any",
            role => 'registration'
        }
    ]
  );

{
    # The import of a switch whose type is unknown is refused, it doesn't fail the request
    my $commits = 0;
    my $commit = \&pf::ConfigStore::Switch::commit;
    no warnings qw(redefine);
    local *pf::ConfigStore::Switch::commit = sub { $commits++; return $commit->(@_) };
    use warnings qw(redefine);

    $t->post_ok(
        "$collection_base_url/bulk_import" => json => {
            stopOnFirstError => $true,
            items            => [
                { id => '192.0.2.31', description => 'Unknown type', type => 'Cisco::Does_Not_Exist' },
                { id => '192.0.2.32', description => 'Valid', type => 'Cisco::Cisco_IOS_15_5' },
            ],
        }
      )
      ->status_is(200)
      ->json_is('/items/0/status', 422)
      ->json_is('/items/0/errors/0/field', 'type')
      ->json_like('/items/0/errors/0/message', qr/Cisco::Does_Not_Exist/)
      ->json_is('/items/1/status', 424);

    $t->post_ok(
        "$collection_base_url/bulk_import" => json => {
            items => [ { id => 'not an identifier', description => 'Invalid identifier', type => 'Cisco::Cisco_IOS_15_5' } ],
        }
      )
      ->status_is(200)
      ->json_is('/items/0/status', 422)
      ->json_is('/items/0/errors/0/field', 'id')
      ->json_is('/items/0/errors/0/message', 'Value must be an IPv4 address or a mac address');

    # A dry run skips every item: nothing to commit
    $t->post_ok(
        "$collection_base_url/bulk_import" => json => {
            ignoreInsertIfNotExists => $true,
            ignoreUpdateIfExists    => $true,
            items                   => [
                { id => '192.0.2.32', description => 'Valid', type => 'Cisco::Cisco_IOS_15_5' },
                { id => '172.16.8.24', description => 'Existing' },
            ],
        }
      )
      ->status_is(200)
      ->json_is('/items/0/status', 404)
      ->json_is('/items/1/status', 409);

    is($commits, 0, "Nothing is committed when no item is imported");

    $t->get_ok("$base_url/192.0.2.32")
      ->status_is(404);

    $t->post_ok(
        "$collection_base_url/bulk_import" => json => {
            items => [ { id => '192.0.2.32', description => 'Valid', type => 'Cisco::Cisco_IOS_15_5' } ],
        }
      )
      ->status_is(200)
      ->json_is('/items/0/status', 200);

    is($commits, 1, "An imported item is committed");

    $t->delete_ok("$base_url/192.0.2.32")
      ->status_is(200);
}

{
    # An asynchronous import that fails ends its task instead of leaving it in progress
    no warnings qw(redefine once);
    local *pf::UnifiedApi::Controller::Config::do_bulk_import = sub { die "import failure\n" };
    use warnings qw(redefine once);

    $t->post_ok(
        "$collection_base_url/bulk_import" => json => {
            async => $true,
            items => [ { id => '192.0.2.33', description => 'Valid', type => 'Cisco::Cisco_IOS_15_5' } ],
        }
      )
      ->status_is(202)
      ->json_has('/task_id');

    my $task_id = $t->tx->res->json->{task_id};
    my $redis = pf::util::pfqueue::consumer_redis_client();
    my %status;
    for (1 .. 50) {
        %status = $redis->hgetall("$task_id-Status");
        last if ($status{status} // 202) != 202;
        select(undef, undef, undef, 0.1);
    }

    is($status{status}, 400, "The task of a failed import is failed");
    like($status{error}, qr/Unknown error/, "The task of a failed import carries an error");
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

