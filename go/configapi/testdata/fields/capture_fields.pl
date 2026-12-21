#!/usr/bin/perl

=head1 NAME

capture_fields.pl - capture how the Perl forms handle each field type

=head1 SYNOPSIS

  cd go/configapi/testdata/fields && perl capture_fields.pl [case ...]

=head1 DESCRIPTION

Reads ./cases.json and writes ./golden.json, the expected results of
TestFieldTypesGolden (go/configapi/schema_types_test.go).

Each case defines the fields of a throwaway form (an id field, then the
has_field list of the case, as [name, attributes] pairs, and form_code, Perl
code defining the methods of the form a field calls, and uploads, a
directory whose files written by a validation are recorded then removed)
and:

=over

=item validate

params to validate (process with posted => 1, the validate_item of
pf::UnifiedApi::Controller::Config): the form value of f, or the
field_errors

=item format

stored items to read (process with init_object, cleanup_item): the form value
of f, after ensure_integer_fields

=back

and records the OPTIONS meta of f (field_meta). With case names, only these
cases are captured, the others are kept from golden.json.

It needs a PacketFence server: run it from a copy of the repository there
(the classes of the repository are loaded, with the CPAN modules of
/usr/local/pf/lib_perl).

=cut

use strict;
use warnings;

use Cwd qw(abs_path);
use FindBin;

our $ROOT;
BEGIN { $ROOT = abs_path("$FindBin::Bin/../../../..") }
use lib "$ROOT/lib", "$ROOT/html/pfappserver/lib", "$ROOT/html/captive-portal/lib", '/usr/local/pf/lib_perl/lib/perl5', '/usr/local/fingerbank/lib';

use File::Find ();
use File::Path ();
use JSON::PP ();
use Scalar::Util qw(blessed);
use pfappserver::Base::Form;
use pf::UnifiedApi::Controller::Config;
use pf::config::crypt;

my $json = JSON::PP->new->utf8->canonical->pretty->allow_nonref->allow_blessed->convert_blessed;
my $cases = read_json("$FindBin::Bin/cases.json");
my $golden = -e "$FindBin::Bin/golden.json" ? read_json("$FindBin::Bin/golden.json") : {};
my %only = map { $_ => 1 } @ARGV;
my $controller = pf::UnifiedApi::Controller::Config->new;

my $n = 0;
for my $case (@$cases) {
    my $name = $case->{name};
    next if %only && !$only{$name};
    my $class = form_class($case, ++$n);
    my %out;
    my $form = $class->new;
    $out{meta} = $controller->field_meta($form->field('f'), {});
    for my $params (@{ $case->{validate} || [] }) {
        my $form = $class->new;
        my %r;
        # HTML::FormHandler dies on some inputs: a 500 of the API
        if (!eval { $form->process(posted => 1, params => { id => 'x', %{ plain($params) } }); 1 }) {
            ($r{die}) = split /\n/, $@;
            $r{die} =~ s/ at \S+ line \d+\.?$//;
        }
        elsif ($form->has_errors) {
            $r{errors} = [ map { { field => $_, message => $form->field_errors->{$_} } } sort keys %{ $form->field_errors } ];
        }
        else {
            my $value = $form->value;
            $r{exists} = exists $value->{f} ? JSON::PP::true : JSON::PP::false;
            $r{value} = decrypted($value->{f});
        }

        # uploads: the files written under this directory, by path, then removed
        if (my $dir = $case->{uploads}) {
            $r{files} = {};
            File::Find::find({ no_chdir => 1, wanted => sub {
                return unless -f $_;
                open(my $fh, '<', $_) or die "$_: $!";
                local $/;
                $r{files}{ substr($_, length($dir) + 1) } = <$fh>;
            } }, $dir) if -d $dir;
            File::Path::remove_tree($dir);
        }

        push @{ $out{validate} }, \%r;
    }

    for my $item (@{ $case->{format} || [] }) {
        my $form = $class->new;
        my $stored = { id => 'x', %{ plain($item) } };
        if (!eval { $form->process(init_object => $stored, posted => 0); 1 }) {
            my ($die) = split /\n/, $@;
            $die =~ s/ at \S+ line \d+\.?$//;
            push @{ $out{format} }, { die => $die };
            next;
        }

        my $value = $form->value;
        $controller->ensure_integer_fields($value, $form);
        push @{ $out{format} }, { value => $value->{f} };
    }

    $golden->{$name} = \%out;
    print "$name\n";
}

open(my $fh, '>', "$FindBin::Bin/golden.json") or die "golden.json: $!";
print $fh $json->encode($golden);
close $fh;

# form_class builds the form class of a case
sub form_class {
    my ($case, $n) = @_;
    my $class = "ConfigapiFieldCase$n";
    # form_code: the methods of the form a field uses (ex: for_module)
    my $code = $case->{form_code} // '';
    eval "package $class; use HTML::FormHandler::Moose; extends 'pfappserver::Base::Form'; $code; 1" or die $@;
    $class->meta->add_to_field_list({ name => 'id', type => 'Text' });
    for my $f (@{ $case->{fields} }) {
        my ($name, $attrs) = @$f;
        $class->meta->add_to_field_list({ name => $name, %{ plain($attrs) } });
    }

    return $class;
}

# decrypted replaces the encrypted values (random) by their plain value
sub decrypted {
    my ($v) = @_;
    return "PF_ENC[" . pf::config::crypt::pf_decrypt($v) . "]" if defined $v && !ref $v && $v =~ /^PF_ENC\[/;
    return { map { $_ => decrypted($v->{$_}) } keys %$v } if ref $v eq 'HASH';
    return [ map { decrypted($_) } @$v ] if ref $v eq 'ARRAY';
    return $v;
}

# plain turns the JSON booleans into 1 and 0
sub plain {
    my ($v) = @_;
    return $v ? 1 : 0 if JSON::PP::is_bool($v);
    return { map { $_ => plain($v->{$_}) } keys %$v } if ref $v eq 'HASH';
    return [ map { plain($_) } @$v ] if ref $v eq 'ARRAY';
    return $v;
}

sub read_json {
    my ($file) = @_;
    open(my $fh, '<', $file) or die "$file: $!";
    local $/;
    return $json->decode(<$fh>);
}
