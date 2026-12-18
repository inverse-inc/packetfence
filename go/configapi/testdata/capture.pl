#!/usr/bin/perl

=head1 NAME

capture.pl - capture the golden outputs of a config API resource

=head1 SYNOPSIS

  cd maintenance_tasks && perl ../capture.pl http://127.0.0.1:22298 /usr/local/pf/conf/pfcron.conf [config::Maintenance]

=head1 DESCRIPTION

Replays ./scenarios.json against a Perl API on a dev server and writes
./golden.json, the expected responses and files of a Go test (see
replayScenarios in go/configapi/scenarios_test.go). Run it in the fixtures
directory of the resource.

For each scenario the config file is replaced by the file of the scenario,
then its requests are made. The config file is restored at the end, with its
owner.

With a pfconfig namespace, it is expired after the file of each scenario is
written, and after the restore: give it when the Perl code reads the resource
from pfconfig (ex: a uniqueness check of the form against the other items).
Without it, pfconfig keeps the items of the last commit: expire the namespace
afterwards.

Only core modules: it runs with the system perl of any server.

=cut

use strict;
use warnings;
use Encode qw(decode encode);
use HTTP::Tiny;
use JSON::PP;

my ($base, $conf, $namespace) = @ARGV;
die "usage: $0 <api url> <config file> [<pfconfig namespace>]\n" unless defined $conf;

my $json = JSON::PP->new->utf8->canonical->pretty;
my $scenarios = $json->decode(read_file('scenarios.json'));
my ($uid, $gid) = (stat($conf))[4, 5];
defined $uid or die "$conf: $!\n";
my $original = read_file($conf);
my $http = HTTP::Tiny->new(timeout => 120);

my %golden;
my $ok = eval {
    for my $name (sort keys %$scenarios) {
        my $s = $scenarios->{$name};
        write_file($conf, encode('UTF-8', $s->{file}));
        expire();
        my @results;
        for my $step (@{ $s->{steps} }) {
            my ($method, $path, $body) = @$step;
            my ($code, $out) = call($method, $path, $body);
            push @results, { code => $code, body => $out };
        }

        $golden{$name} = { results => \@results, file => decode('UTF-8', read_file($conf)) };
        print "$name [", join(', ', map { $_->{code} } @results), "]\n";
    }

    1;
};
my $err = $@;
write_file($conf, $original);
# the error of a scenario first, then the one of the expire
my $expired = eval { expire(); 1 };
die $err unless $ok;
die $@ unless $expired;

open(my $fh, '>:raw', 'golden.json') or die "golden.json: $!\n";
print $fh $json->encode(\%golden);
close($fh) or die "golden.json: $!\n";

# expire expires the pfconfig namespace, when one is given
sub expire {
    return unless defined $namespace;
    system('/usr/local/pf/bin/pfcmd', 'pfconfig', 'expire', $namespace) == 0
      or die "pfcmd pfconfig expire $namespace failed: $?\n";
}

# call makes a request, the body is the decoded JSON response, or the
# response as text when it is not JSON
sub call {
    my ($method, $path, $body) = @_;
    my %options = (headers => {
        'X-PacketFence-Username' => 'configapi-test',
        'Content-Type'           => 'application/json',
    });
    $options{content} = $json->encode($body) if defined $body;
    my $res = $http->request($method, $base . $path, \%options);
    # 599 is an HTTP::Tiny error: no response
    die "$method $path: $res->{content}\n" if $res->{status} == 599;
    my $out = eval { $json->decode($res->{content}) };
    $out = decode('UTF-8', $res->{content}) unless defined $out;
    return ($res->{status}, $out);
}

sub read_file {
    my ($file) = @_;
    open(my $fh, '<:raw', $file) or die "$file: $!\n";
    local $/;
    my $content = <$fh>;
    return defined $content ? $content : '';
}

# write_file writes the bytes, keeping the owner of the config file
sub write_file {
    my ($file, $content) = @_;
    open(my $fh, '>:raw', $file) or die "$file: $!\n";
    print $fh $content;
    close($fh) or die "$file: $!\n";
    chown($uid, $gid, $file) or die "chown $file: $!\n";
}
