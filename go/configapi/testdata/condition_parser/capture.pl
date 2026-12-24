#!/usr/bin/perl

=head1 NAME

capture.pl - capture the results of pf::condition_parser

=head1 SYNOPSIS

  cd go/configapi/testdata/condition_parser && perl capture.pl

=head1 DESCRIPTION

Reads cases.json (a list of condition strings, and of condition objects
under "objects") and writes golden.json: for each string the AST and the
error of parse_condition_string, its ast_to_object, top_level_condition and
the object_to_str of that; for each object its object_to_str. The strings
also include every condition of the filter engines .defaults files of the
repository. Run it on a PacketFence server from a copy of the repository.

=cut

use strict;
use warnings;
use Cwd qw(abs_path);
use File::Basename qw(dirname);
my $repo;
BEGIN { $repo = abs_path(dirname(abs_path(__FILE__)) . '/../../../..') }
use lib ("$repo/lib", '/usr/local/pf/lib_perl/lib/perl5');
use JSON::PP;
use pf::condition_parser qw(parse_condition_string ast_to_object top_level_condition);

my $json = JSON::PP->new->canonical->pretty->allow_nonref;
open(my $fh, '<', 'cases.json') or die "cases.json: $!";
my $cases = $json->decode(do { local $/; <$fh> });
close $fh;

my %seen;
my @strings = grep { !$seen{$_}++ } @{ $cases->{strings} };
for my $file (sort glob("$repo/conf/*filters.conf.defaults"), sort glob("$repo/conf/*_filters.conf.example")) {
    open(my $in, '<', $file) or die "$file: $!";
    while (<$in>) {
        chomp;
        push @strings, $1 if /^\s*condition\s*=\s*(.*?)\s*$/ && !$seen{$1}++;
    }
    close $in;
}

my @results;
for my $s (@strings) {
    my ($ast, $err) = parse_condition_string($s);
    my %r = (condition => $s, ast => $ast, error => $err);
    # ast_to_object dies on some trees (a ! on an id): died is its message
    eval {
        $r{object} = ast_to_object($ast);
        $r{top_level} = top_level_condition($r{object});
        $r{string} = pf::condition_parser::object_to_str($r{top_level});
        1;
    } or $r{died} = died($@);
    push @results, \%r;
}

my @objects;
for my $o (@{ $cases->{objects} }) {
    my %r = (object => $o);
    eval { $r{string} = pf::condition_parser::object_to_str($o); 1 } or $r{died} = died($@);
    push @objects, \%r;
}

# died is the message of a die, without its location
sub died {
    my ($e) = @_;
    $e =~ s/ at \S+ line \d+\.\n\z//;
    return $e;
}

open(my $out, '>', 'golden.json') or die "golden.json: $!";
print $out $json->encode({ strings => \@results, objects => \@objects });
close $out;
print scalar(@results), " strings, ", scalar(@objects), " objects\n";
