#!/usr/bin/perl

=head1 NAME

namespaces_config_pf_selfsigned

=head1 DESCRIPTION

pfconfig::namespaces::config::Pf::isSelfSigned runs on every build of
config::Pf when captive_portal.secure_redirect is enabled. It must find the
basicConstraints extension by name: extensions_by_oid of
Crypt::OpenSSL::X509 keeps memory on each call, and both die on a
certificate without extensions.

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 10;
use Test::NoWarnings;
use File::Temp qw(tempdir);
use File::Slurp qw(read_file write_file);
use Crypt::OpenSSL::X509;
use pfconfig::namespaces::config::Pf;

my $dir = tempdir(CLEANUP => 1);
write_file("$dir/openssl.cnf", "[req]\ndistinguished_name = dn\nprompt = no\n[dn]\n");

sub openssl {
    open(my $stderr, '>&', \*STDERR) or die;
    open(STDERR, '>', '/dev/null') or die;
    my $status = system('openssl', @_);
    open(STDERR, '>&', $stderr) or die;
    $status == 0 or BAIL_OUT("openssl @_ failed");
}

# A self-signed certificate named $name, with the extensions given
sub self_signed {
    my ($name, @exts) = @_;
    openssl(qw(req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1),
        -config => "$dir/openssl.cnf", -subj => "/CN=$name",
        -keyout => "$dir/$name.key", -out => "$dir/$name.pem",
        (map { (-addext => $_) } @exts));
    return scalar read_file("$dir/$name.pem");
}

# A certificate named $name issued by $ca, with the extensions given
sub issued {
    my ($name, $ca, @exts) = @_;
    write_file("$dir/$name.ext", join("\n", @exts) . "\n");
    openssl(qw(req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes),
        -config => "$dir/openssl.cnf", -subj => "/CN=$name",
        -keyout => "$dir/$name.key", -out => "$dir/$name.csr");
    openssl(qw(x509 -req -days 1 -CAcreateserial),
        -in => "$dir/$name.csr", -CA => "$dir/$ca.pem", -CAkey => "$dir/$ca.key",
        -extfile => "$dir/$name.ext", -out => "$dir/$name.pem");
    return scalar read_file("$dir/$name.pem");
}

my %pem = (
    leaf    => self_signed('leaf', 'basicConstraints=critical,CA:FALSE'),
    none    => self_signed('none'),
    ca      => self_signed('ca', 'basicConstraints=critical,CA:TRUE'),
    server  => issued('server', 'ca', 'basicConstraints=CA:FALSE',
        'authorityInfoAccess=caIssuers;URI:http://ca.example.com/ca.crt'),
);

sub is_self_signed {
    my (@certs) = @_;
    write_file("$dir/bundle.pem", map { $pem{$_} } @certs);
    local $pfconfig::namespaces::config::Pf::server_pem = "$dir/bundle.pem";
    return pfconfig::namespaces::config::Pf::isSelfSigned() ? 1 : 0;
}

is(is_self_signed('leaf'), 1, 'a self-signed certificate with CA:FALSE is self-signed');
is(is_self_signed('none'), 1, 'a self-signed certificate without extensions is self-signed');
is(is_self_signed('ca'), 0, 'a self-signed CA is not');
is(is_self_signed('server'), 0, 'a certificate issued by a CA is not');
is(is_self_signed('server', 'ca'), 0, 'a bundle with its CA is not');

# The names give the same extensions as the OIDs
for my $test (
    [ leaf   => '2.5.29.19',         'basicConstraints' ],
    [ ca     => '2.5.29.19',         'basicConstraints' ],
    [ server => '1.3.6.1.5.5.7.1.1', 'authorityInfoAccess' ],
) {
    my ($name, $oid, $ext_name) = @$test;
    my $cert = Crypt::OpenSSL::X509->new_from_string($pem{$name});
    my $by_oid = $cert->extensions_by_oid()->{$oid};
    my $by_name = $cert->extensions_by_name()->{$ext_name};
    is($by_name && $by_name->to_string, $by_oid->to_string, "$name: $ext_name by name is $oid");
}

sub rss {
    open(my $fh, '<', "/proc/self/status") or return 0;
    while (<$fh>) {
        return $1 if /^VmRSS:\s+(\d+)/;
    }
    return 0;
}

write_file("$dir/bundle.pem", $pem{leaf});
{
    local $pfconfig::namespaces::config::Pf::server_pem = "$dir/bundle.pem";
    pfconfig::namespaces::config::Pf::isSelfSigned() for 1 .. 500;
    my $before = rss();
    pfconfig::namespaces::config::Pf::isSelfSigned() for 1 .. 5000;
    my $growth = rss() - $before;
    cmp_ok($growth, '<', 512, "isSelfSigned keeps no memory over 5000 calls (${growth} kB)");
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
