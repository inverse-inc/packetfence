#!/usr/bin/perl

=head1 NAME

LDAP

=head1 DESCRIPTION

unit test for pf::LDAP

=cut

use strict;
use warnings;

BEGIN {
    #include test libs
    use lib qw(/usr/local/pf/t);
    #Module for overriding configuration paths
    use setup_test_config;
}

use Test::More tests => 10;

#This test will running last
use Test::NoWarnings;

use pf::LDAP;
use IO::Socket::INET;
use Convert::ASN1 qw(asn_read);
use Net::LDAP::ASN qw(LDAPRequest LDAPResponse);
# Loaded before it is stubbed: Net::LDAP requires it at connection time
require IO::Socket::SSL;

# The real Net::LDAP code runs; only IO::Socket::SSL is stubbed, to capture
# the arguments the handshake gets
my %ssl_args;
my $ssl_calls = 0;

no warnings qw(redefine once);
local *IO::Socket::SSL::new = sub {
    my ($class, %arg) = @_;
    $ssl_calls++;
    %ssl_args = %arg;
    $@ = 'mocked';
    return undef;
};
local *IO::Socket::SSL::start_SSL = sub {
    my ($class, $sock, $arg) = @_;
    $ssl_calls++;
    %ssl_args = %$arg;
    $@ = 'mocked';
    return undef;
};
use warnings;

# An LDAP peer that accepts the StartTLS extended request, so that
# Net::LDAP::start_tls goes on to the TLS handshake
sub start_tls_peer {
    my $listen = IO::Socket::INET->new(LocalAddr => '127.0.0.1', LocalPort => 0, Listen => 1, ReuseAddr => 1)
      or die "listen: $!";
    my $pid = fork() // die "fork: $!";
    if ($pid == 0) {
        my $client = $listen->accept or exit 1;
        my $pdu;
        while (asn_read($client, $pdu)) {
            my $req = $LDAPRequest->decode($pdu) or last;
            last unless exists $req->{extendedReq};
            print $client $LDAPResponse->encode(
                messageID   => $req->{messageID},
                protocolOp  => { extendedResp => { resultCode => 0, matchedDN => '', errorMessage => '' } },
            );
            undef $pdu;
        }
        exit 0;
    }
    my $port = $listen->sockport;
    close $listen;
    return ($pid, $port);
}

sub connect_with {
    my ($server, %args) = @_;
    %ssl_args = ();
    $ssl_calls = 0;
    local $SIG{PIPE} = 'IGNORE';
    pf::LDAP->compute_connection($server, { port => 40389, %args }, []);
    return \%ssl_args;
}

sub starttls_with {
    my (%start_tls_options) = @_;
    my ($pid, $port) = start_tls_peer();
    my $ssl = connect_with('127.0.0.1', port => $port, encryption => 'starttls', start_tls_options => \%start_tls_options);
    waitpid $pid, 0;
    return $ssl;
}

my $ssl = connect_with('containers-gateway.internal', encryption => 'ssl', verify => 'require', sslserver => 'ldap.example.com');
is($ssl->{SSL_verifycn_name}, 'ldap.example.com', "ldaps verifies the given server name");
is($ssl->{SSL_hostname}, 'ldap.example.com', "ldaps sends the given server name as SNI");

$ssl = connect_with('containers-gateway.internal', encryption => 'ssl', verify => 'require', sslserver => '192.0.2.10');
ok(!exists $ssl->{SSL_hostname}, "no SNI for an IP address");

$ssl = connect_with('containers-gateway.internal', encryption => 'ssl', verify => 'require');
ok($ssl_calls && !exists $ssl->{SSL_hostname}, "no SNI override without a server name");

$ssl = connect_with('containers-gateway.internal', encryption => 'ssl', verify => 'none', sslserver => 'ldap.example.com');
ok($ssl->{SSL_hostname} eq 'ldap.example.com' && !exists $ssl->{SSL_verifycn_name}, "ldaps with verify none sends the SNI without verifying it");

$ssl = starttls_with(verify => 'require', sslserver => 'ldap.example.com');
is($ssl->{SSL_verifycn_name}, 'ldap.example.com', "starttls verifies the given server name");
is($ssl->{SSL_hostname}, 'ldap.example.com', "starttls sends the given server name as SNI");

%ssl_args = Net::LDAP::_SSL_context_init_args({ verify => 'require', sslserver => 'ldap.example.com' });
ok(!exists $ssl_args{SSL_hostname}, "Net::LDAP is restored after the connection");

{
    # Net::LDAP's private _SSL_context_init_args gone: connect without the SNI
    # override instead of installing a wrapper that dies in the handshake
    my $wrapped;
    no warnings qw(redefine once);
    local *Net::LDAP::_SSL_context_init_args;
    local *Net::LDAPS::new = sub { $wrapped = defined &Net::LDAP::_SSL_context_init_args; $@ = 'mocked'; undef };
    pf::LDAP->compute_connection('containers-gateway.internal', { port => 40389, encryption => 'ssl', verify => 'require', sslserver => 'ldap.example.com' }, []);
    ok(!$wrapped, "no SNI override when Net::LDAP has no _SSL_context_init_args");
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
