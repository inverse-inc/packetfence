package pf::ssl;

=head1 NAME

pf::ssl

=cut

=head1 DESCRIPTION

Helper functions to manipulate certificates and keys

=cut

use strict;
use warnings;

use File::Temp qw(tempfile);
use pf::constants qw($TRUE $FALSE);
use Digest::MD5 qw(md5_hex);
use File::Slurp qw(read_file write_file);
use LWP::UserAgent;
use pf::util;
use pf::log;
use pf::cluster;
use pf::config qw($OS);
use Readonly;
use pfconfig::git_storage;

use Crypt::OpenSSL::RSA;
use Crypt::OpenSSL::X509;
use Crypt::OpenSSL::PKCS10;

use pf::file_paths qw(
    $server_cert
    $server_key
    $server_pem
    $radius_server_cert
    $radius_ca_cert
    $radius_server_key
);

Readonly::Scalar our $DEB_CA_CERT_FILE => '/etc/ssl/certs/ca-certificates.crt';
Readonly::Scalar our $RHEL_CA_CERT_FILE => '/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem';
Readonly::Scalar our $OS_CA_CERT_FILE => get_ca_cert_file();

=head2 certs_map

The configuration map of each certificate resource

=cut

sub certs_map {
    return {
        http => {
            cert_file => $server_cert,
            key_file => $server_key,
            bundle_file => $server_pem,
            restart_services => ['haproxy-portal', 'haproxy-admin', 'api-frontend'],
        },
        radius => {
            cert_file => $radius_server_cert,
            ca_file => $radius_ca_cert,
            key_file => $radius_server_key,
            restart_services => ['radiusd-load_balancer', 'radiusd-acct', 'radiusd-auth', 'radiusd-eduroam'],
        },
    };
}

=head2 rsa_from_string

Get a Crypt::OpenSSL::RSA from a PEM string

=cut

sub rsa_from_string {
    my ($key) = @_;
    return Crypt::OpenSSL::RSA->new_private_key($key);
}

=head2 x509_from_string

Get a Crypt::OpenSSL::RSA from a PEM or ASN1 string

=cut

sub x509_from_string {
    my ($cert) = @_;

    # Ordered list: PEM is by far the most common, try it first
    my @encodings = (
        [ PEM => Crypt::OpenSSL::X509::FORMAT_PEM ],
        [ ASN1 => Crypt::OpenSSL::X509::FORMAT_ASN1 ],
    );

    for my $encoding (@encodings) {
        my ($encoding_str, $format) = @$encoding;
        my $x509;
        eval {
            $x509 = Crypt::OpenSSL::X509->new_from_string($cert, $format);
        };
        if($@) {
            get_logger->debug("Certificate is not $encoding_str encoded. Trying next encoding.");
        }
        else {
            return $x509;
        }
    }

    get_logger->warn("Certificate cannot be decoded with known encodings: ".join(", ", map { $_->[0] } @encodings));
    return undef;
}

=head2 cn_from_dn

Extract a CN from a DN as seen in certificates

=cut

sub cn_from_dn {
    my ($dn) = @_;
    if($dn =~ /CN=(.*?)(\/|$)/) {
        return $1; 
    }
    else {
        get_logger->error("Unable to extract CN from DN");
        return undef;
    }
}

=head2 rsa_modulus_md5

Get the modulus MD5 of an RSA key

=cut

sub rsa_modulus_md5 {
    my ($rsa) = @_;
    return modulus_md5("rsa", $rsa->get_private_key_string());
}

=head2 x509_modulus_md5

Get the modulus MD5 of an x509 certificate

=cut

sub x509_modulus_md5 {
    my ($x509) = @_;
    return modulus_md5("x509", $x509->as_string());
}

=head2 modulus_md5

Get the modulus MD5 of an RSA key ("rsa") or x509 certificate ("x509").

This computes the same value as the OpenSSL pipeline:

    openssl $type -noout -modulus | openssl md5

i.e. the MD5 of the C<Modulus=E<lt>UPPERCASE-HEXE<gt>\n> line that
C<openssl -modulus> prints, but does so in pure Perl without shelling out.

=cut

sub modulus_md5 {
    my ($type, $data) = @_;

    my $modulus = eval {
        if ($type eq "rsa") {
            my $rsa = rsa_from_string($data);
            my ($n) = $rsa->get_key_parameters();
            $n->to_hex;
        }
        elsif ($type eq "x509") {
            my $x509 = x509_from_string($data);
            defined($x509) ? $x509->modulus() : undef;
        }
        else {
            die "unsupported modulus type '$type'\n";
        }
    };

    if ($@ || !defined($modulus) || $modulus eq "") {
        get_logger->error("Unable to get modulus: " . ($@ || "no modulus could be extracted"));
        return undef;
    }

    # openssl prints the modulus as "Modulus=<UPPERCASE-HEX>" followed by a
    # newline, and that exact byte sequence is what gets hashed.
    return md5_hex("Modulus=" . $modulus . "\n");
}

=head2 validate_cert_key_match

Given a Crypt::OpenSSL::X509 and a Crypt::OpenSSL::RSA, validate that the certificate should be used with the key (same modulus)

=cut

sub validate_cert_key_match {
    my ($cert, $key) = @_;
    my $cert_mod = x509_modulus_md5($cert);
    unless(defined($cert_mod)) {
        my $msg = "Unable to determine modulus of certificate ". $cert->subject();
        get_logger->error($msg);
        return (undef, $msg)
    }

    my $key_mod = rsa_modulus_md5($key);
    unless(defined($key_mod)) {
        my $msg = "Unable to determine modulus of key";
        get_logger->error($msg);
        return (undef, $msg)
    }

    if($cert_mod ne $key_mod) {
        return ($FALSE, "Modulus don't match. Key modulus MD5 '$key_mod' and certificate modulus MD5 '$cert_mod' aren't the same");
    }
    else {
        return ($TRUE);
    }
}

=head2 fetch_all_intermediates

Fetch all the intermediates associated to a Crypt::OpenSSL::X509 object

=cut

sub fetch_all_intermediates {
    my ($x509, $chain) = @_;
    $chain //= [];

    get_logger->info("Getting intermediate for ".$x509->subject());
    
    my $ca_info_ext = eval { $x509->extensions_by_name()->{authorityInfoAccess} };
    unless($ca_info_ext) {
        get_logger->warn("Unable to read CA extension for certificate. Assuming end of the chain has been reached");
        return ($TRUE, $chain);
    }

    my $ca_info = $ca_info_ext->to_string;
    if($ca_info =~ /CA Issuers\s*-\s*URI:(.*)/ms) {
        my $url = $1;
        
        get_logger->info("Downloading certificate at $url");

        my ($res, $cert) = download_file($url);
        unless($res) {
            return ($FALSE, "Unable to download intermediate certificate $url: $cert");
        }

        my $inter = x509_from_string($cert);
        unless(defined($inter)) {
            get_logger->warn("Unable to load certificate as x509. Assuming end of the chain has been reached/");
            return ($TRUE, $chain);
        }

        push @$chain, $inter;

        if(!is_self_signed($inter)) {
            return fetch_all_intermediates($inter, $chain);
        }
        else {
            get_logger->info("Reached the top of the signing chain");
            return ($TRUE, $chain);
        }
    }
    else {
        get_logger->warn("Unable to find CA issuer certificate download link in certificate data. Assuming top of the chain was reached.");
        return ($TRUE, $chain);
    }
}

=head2 download_file

Download a file

=cut

sub download_file {
    my ($url) = @_;
    my $ua = LWP::UserAgent->new;
    my $response = $ua->get($url);

    if($response->is_success) {
        return ($TRUE, $response->decoded_content);
    }
    else {
        return ($FALSE, "Unable to download $url: ".$response->status_line);
    }
}

=head2 install_file

Install a file on the filesystem ensuring proper permissions will be maintained

=cut

sub install_file {
    my ($filename, $content) = @_;
    eval {
        pf::util::safe_file_update($filename, $content);
    };
    if($@) {
        return ($FALSE, $@);
    }
    else {
        if(pfconfig::git_storage->is_enabled) {
            get_logger->info("Synching $filename in git_storage");
            my $stripped_fname = strip_path_for_git_storage($filename);
            # Don't push the file here, let install_to_file push it
            my ($res, $msg) = pfconfig::git_storage->commit_file($filename, $stripped_fname, push => 0);
            if(!$res) {
                return ($FALSE, $msg);
            }
        }
        if($cluster_enabled){
            get_logger->info("Synching $filename in cluster");
            my $failed = pf::cluster::sync_files([$filename]);
            if(@$failed){
                return ($FALSE, "Failed to sync file on ".join(', ', @$failed));
            }
        }
        return ($TRUE);
    }
}

=head2 generate_csr

Generate a CSR given a set of information

=cut

sub generate_csr {
    my ($rsa, $info) = @_;

    my $required = ["country", "state", "locality", "organization_name", "common_name"];
    my $optional = ["subject_alt_names"];

    foreach my $field (@$required) {
        my $value = $info->{$field};
        if(!defined($value) || length($value) == 0) {
            my $msg = "$field must be specified.";
            get_logger->error($msg);
            return ($FALSE, $msg);
        }
    }
    
    if(length($info->{country}) != 2) {
        return ($FALSE, "Country length must be exactly 2.");
    }

    my $subject = "/C=$info->{country}/ST=$info->{state}/L=$info->{locality}/O=$info->{organization_name}/CN=$info->{common_name}";

    get_logger->info("Generating CSR with subject $subject");

    my $csr = Crypt::OpenSSL::PKCS10->new_from_rsa($rsa);
    $csr->set_subject($subject);
    $csr->add_ext(Crypt::OpenSSL::PKCS10::NID_ext_key_usage, "serverAuth");

    # default behavior; we always want CN to be part of SAN
    my @san_dns = "DNS: $info->{common_name}";

    if (defined($info->{subject_alt_names})) {
        foreach my $san_dns (split('\s*,\s*', $info->{subject_alt_names})) {
            push @san_dns, "DNS: ".$san_dns;
        }
    }

    $csr->add_ext(Crypt::OpenSSL::PKCS10::NID_subject_alt_name, join(',', @san_dns));
    $csr->add_ext_final();
    $csr->sign();
    
    return ($TRUE, $csr);
}

=head2 is_self_signed

Whether a Crypt::OpenSSL::X509 certificate is self-signed (its own issuer)

=cut

sub is_self_signed {
    my ($x509) = @_;
    return $x509->issuer() eq $x509->subject();
}

=head2 unrelated_certificates

Given a Crypt::OpenSSL::X509 certificate, the certificates available to build
its chain and the certificates that must be part of it, return the latter that
are not on any signing path of the certificate.

The paths are followed by issuer name, the way fetch_all_intermediates does,
from the certificate up to a self-signed certificate or to an issuer that is
not among the available certificates (the OS CA bundle takes over from there).
Every available certificate whose subject matches an issuer is followed, so
cross-signed certificates (same subject, different issuers) are all on the
chain.

=cut

sub unrelated_certificates {
    my ($cert, $available, $required) = @_;

    my %on_chain;
    my @to_visit = ($cert);
    while (my $current = shift @to_visit) {
        next if is_self_signed($current);
        foreach my $candidate (@$available) {
            next if $on_chain{$candidate->as_string()};
            next unless $candidate->subject() eq $current->issuer();
            $on_chain{$candidate->as_string()} = 1;
            push @to_visit, $candidate;
        }
    }

    return grep { !$on_chain{$_->as_string()} } @$required;
}

=head2 verify_chain

Given a Crypt::OpenSSL::X509 certificate and an array of Crypt::OpenSSL::X509 intermediates, validate that the whole signing chain is valid.
Will include the built-in CAs while performing the verification

When an array of intermediate certificates is passed as third argument (the
ones that are installed with the certificate), each of them must also be part
of the signing chain: an unrelated intermediate would be accepted by OpenSSL
and then sent to the clients along with the certificate (#6630).

=cut

sub verify_chain {
    my ($cert, $intermediates, $installed_intermediates) = @_;
    my $cert_str = $cert->as_string();

    my $bundle = "";
    foreach my $inter (@$intermediates) {
        $bundle .= $inter->as_string();
    }

    # A self-signed certificate is its own trust anchor, so it has to be part
    # of the trusted material to verify. In any other case the certificate
    # being verified must NOT be trusted itself, otherwise the verification
    # succeeds no matter what intermediates were provided (#6630).
    if (is_self_signed($cert)) {
        $bundle .= "\n$cert_str\n";
    }

    # Trusted material for the verification: the system CA bundle followed by
    # the provided intermediates, so that chains ending on a private CA are
    # accepted as long as that CA was provided.
    my $ca_content = (-r $OS_CA_CERT_FILE) ? read_file($OS_CA_CERT_FILE) : "";
    my (undef, $cafile) = tempfile();
    write_file($cafile, $ca_content . $bundle);

    # The certificate being verified, passed as a file argument rather than
    # through a shell pipe.
    my (undef, $certfile) = tempfile();
    write_file($certfile, $cert_str);

    my $status;
    my $result = safe_pf_run(
        "openssl", "verify", "-verbose", "-CAfile", $cafile, $certfile,
        # Keep diagnostics for usage/file errors (1) and verification failures
        # (2); the status check below still rejects the chain.
        { redirect_stderr_to_stdout => 1, status_ref => \$status,
          accepted_exit_status => [1, 2] },
    );
    unlink $cafile;
    unlink $certfile;

    if (!defined($status) || $status != 0) {
        $result //= "Unable to run OpenSSL certificate verification";
        get_logger->error("Chain verification failed: $result");
        return ($FALSE, $result);
    }

    if (my @unrelated = unrelated_certificates($cert, $intermediates, $installed_intermediates // [])) {
        my $msg = "Intermediate certificate(s) not part of the signing chain of the certificate: "
            . join("; ", map { $_->subject() } @unrelated);
        get_logger->error("Chain verification failed: $msg");
        return ($FALSE, $msg);
    }
    else {
        get_logger->info("Chain verification succeeded");
        return ($TRUE, $result);
    }
}

=head2 x509_info

Basic information of a Crypt::OpenSSL::X509 object as a hash value

=cut

sub x509_info {
    my ($x509) = @_;
    # extensions_by_name croaks on a certificate without extensions (e.g. v1)
    my $exts = eval { $x509->extensions_by_name() } || {};
    return {
        subject => $x509->subject(),
        common_name => cn_from_dn($x509->subject()),
        issuer => $x509->issuer(),
        not_before => $x509->notBefore(),
        not_after => $x509->notAfter(),
        serial => $x509->serial(),
        subject_alt_name => ($exts->{subjectAltName} ? [split(/\s*,\s*/, $exts->{subjectAltName}->to_string)] : []),
    };
}

=head2 install_to_file

Install a set of files to the resource file paths

=cut

sub install_to_file {
    my ($id, %to_install) = @_;
    
    my $config = pf::ssl::certs_map->{$id};

    my @errors;
    while(my ($k, $content) = each(%to_install)) {
        my $file = $config->{$k};
        next unless(defined($file));

        my ($res,$msg) = pf::ssl::install_file($file, $content);
        if($res) {
            get_logger->info("Installed file $file successfully");
        }
        else {
            my $msg = "Failed installing file $file: $msg";
            get_logger->error($msg);
            push @errors, $msg;
        }
    }

    if(pfconfig::git_storage->is_enabled) {
        my ($res, $msg) = pfconfig::git_storage->push();
        if(!$res) {
            push @errors, $msg;
        }
    }

    return @errors;
}

=head2 get_ca_cert_file

Get OS specific file for CA certificates

=cut

sub get_ca_cert_file {
    if ($OS eq 'debian') {
        return $DEB_CA_CERT_FILE;
    }
    elsif ($OS eq 'rhel') {
        return $RHEL_CA_CERT_FILE;
    }
    else {
        get_logger->error("Unable to get CA certificates file");
        return undef;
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

1;

