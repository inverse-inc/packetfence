#!/usr/bin/perl

=head1 NAME

services_manager_ntlm_auth_api

=head1 DESCRIPTION

unit test for pf::services::manager::ntlm_auth_api

=cut

use strict;
use warnings;
#
BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 20;

#This test will running last
use Test::NoWarnings;

our $FAIL_CHOWN;
BEGIN {
    # Lets a test make chown fail; must be set before the module is compiled.
    *CORE::GLOBAL::chown = sub { $FAIL_CHOWN ? 0 : CORE::chown(@_) };
}

use pf::services::manager::ntlm_auth_api;
use File::Temp qw(tempdir);

my %domains = (
    'enabled'           => { status => 'enabled' },
    'no_status'         => {},
    'disabled'          => { status => 'disabled' },
    'connector'         => { status => 'enabled', use_connector => 'enabled' },
    'disabled_connector' => { status => 'disabled', use_connector => 'enabled' },
);

is_deeply(
    [ pf::services::manager::ntlm_auth_api::local_domains(\%domains) ],
    [ 'enabled', 'no_status' ],
    'only enabled domains not using a connector run a local ntlm-auth-api',
);

is_deeply(
    [ pf::services::manager::ntlm_auth_api::local_domains({ 'disabled' => { status => 'disabled' } }) ],
    [],
    'disabled domains do not run a local ntlm-auth-api',
);

is_deeply(
    [ pf::services::manager::ntlm_auth_api::local_domains({}) ],
    [],
    'no domains',
);

{
    no warnings 'redefine';
    no warnings 'once';
    local *pf::services::manager::isManaged = sub { 1 };
    local %pf::services::manager::ntlm_auth_api::ConfigDomain = ( 'disabled' => { status => 'disabled' } );
    my $manager = pf::services::manager::ntlm_auth_api->new;
    ok(!$manager->isManaged, 'not managed when all domains are disabled');
    $pf::services::manager::ntlm_auth_api::ConfigDomain{'enabled'} = { status => 'enabled' };
    ok($manager->isManaged, 'managed when a domain is enabled');
}

{
    # issue #9900: db.ini must not be written through `sudo echo` (sudo logs the
    # DB password) and must not be world-readable.
    no warnings 'redefine';
    no warnings 'once';
    my $secret = 'S3cr3t-Pa55';
    my $tmpdir = tempdir(CLEANUP => 1);
    my @commands;
    local $pf::services::manager::ntlm_auth_api::generated_conf_dir = $tmpdir;
    local *pf::services::manager::ntlm_auth_api::safe_pf_run = sub {
        my @args = grep { !ref } @_;
        push @commands, join(' ', @args);
        if ($args[0] eq 'sudo') {
            shift @args;
            system(@args);
        }
        return;
    };
    local *pf::db::db_config = sub {
        return {
            host        => 'db.example',
            port        => '3306',
            user        => 'pf',
            pass        => $secret,
            db          => 'pf',
            unix_socket => '/var/lib/mysql/mysql.sock',
        };
    };
    local %pf::services::manager::ntlm_auth_api::ConfigDomain = ();
    local $pf::services::manager::ntlm_auth_api::Config{services}{redis_cache_host} = '127.0.0.1';
    local $pf::services::manager::ntlm_auth_api::Config{services}{redis_cache_port} = '6379';

    my $manager = pf::services::manager::ntlm_auth_api->new;
    $manager->generateConfig;

    my $db_ini = "$tmpdir/ntlm-auth-api.d/db.ini";
    ok(-f $db_ini, 'db.ini is generated');
    is_deeply([grep { /\Q$secret\E/ } @commands], [], 'the DB password is never passed on a command line');
    is_deeply([grep { /\becho\b/ } @commands], [], 'no file is written through echo');
    is((stat($db_ini))[2] & 07777, 0640, 'db.ini is not world-readable');
    open(my $fh, '<', $db_ini) or die "cannot open $db_ini: $!";
    my $content = do { local $/; <$fh> };
    close($fh);
    is(
        $content,
        "[DB]\nDB_HOST=db.example\nDB_PORT=3306\nDB_USER=pf\nDB_PASS=$secret\nDB=pf\nDB_UNIX_SOCKET=/var/lib/mysql/mysql.sock\n"
          . "[CACHE]\nCACHE_HOST=127.0.0.1\nCACHE_PORT=6379\n",
        'db.ini content is unchanged',
    );
    opendir(my $dh, "$tmpdir/ntlm-auth-api.d") or die $!;
    my @leftovers = grep { !/^\.\.?$/ && $_ ne 'db.ini' } readdir($dh);
    closedir($dh);
    is_deeply(\@leftovers, [], 'no temporary file is left behind');
    SKIP: {
        skip 'the owner is only set when running as root', 1 if $> != 0;
        my ($uid, $gid) = (stat($db_ini))[4, 5];
        is_deeply([$uid, $gid], [$pf::constants::user::PF_UID, $pf::constants::user::PF_GID], 'db.ini belongs to pf');
    }

    $pf::services::manager::ntlm_auth_api::ConfigDomain{'pf.example dom'} = {
        ntlm_auth_host => '127.0.0.1', ntlm_auth_port => '5000', machine_account_password => 'x',
    };
    local *pf::services::manager::ntlm_auth_api::hostname = sub { 'pf.example' };
    $manager->generateConfig;
    open($fh, '<', "$tmpdir/ntlm-auth-api.d/dom.env") or die "cannot open dom.env: $!";
    $content = do { local $/; <$fh> };
    close($fh);
    is($content, "HOST=127.0.0.1\nLISTEN=5000\nIDENTIFIER=dom\n", 'domain env file content is unchanged');
}

{
    # A failed write must neither replace the target nor leave the secret behind
    # in a temporary file.
    my $tmpdir = tempdir(CLEANUP => 1);
    my $target = "$tmpdir/db.ini";
    mkdir($target) or die "cannot create $target: $!";
    ok(
        !eval { pf::services::manager::ntlm_auth_api::write_conf_file($target, "DB_PASS=secret\n", 0640); 1 },
        'write_conf_file dies when the file cannot be put in place',
    );
    ok(-d $target, 'the target is left untouched');
    opendir(my $dh, $tmpdir) or die $!;
    my @leftovers = grep { !/^\.\.?$/ && $_ ne 'db.ini' } readdir($dh);
    closedir($dh);
    is_deeply(\@leftovers, [], 'no temporary file is left behind on failure');
}

SKIP: {
    # The owner is only set, so chown can only fail, when running as root.
    skip 'the owner is only set when running as root', 3 if $> != 0;
    my $tmpdir = tempdir(CLEANUP => 1);
    my $target = "$tmpdir/db.ini";
    local $FAIL_CHOWN = 1;
    ok(
        !eval { pf::services::manager::ntlm_auth_api::write_conf_file($target, "DB_PASS=secret\n", 0640); 1 },
        'write_conf_file dies when the owner cannot be set',
    );
    ok(!-e $target, 'a file with the wrong owner is not put in place');
    opendir(my $dh, $tmpdir) or die $!;
    my @leftovers = grep { !/^\.\.?$/ } readdir($dh);
    closedir($dh);
    is_deeply(\@leftovers, [], 'no temporary file is left behind when the owner cannot be set');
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
Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA
02110-1301,USA.

=cut

1;
