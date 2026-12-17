#!/usr/bin/perl

=head1 NAME

switchtypes_go

=head1 DESCRIPTION

The switch types and vendors of Go (go/switchtypes/types_generated.go) are
the ones of pf::SwitchFactory: run addons/dev-helpers/gen-go-switch-types.pl
when this test fails

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/lib);
    use lib qw(/usr/local/pf/lib_perl/lib/perl5);
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 4;
use Test::NoWarnings;

require '/usr/local/pf/addons/dev-helpers/gen-go-switch-types.pl';

my $file = GenGoSwitchTypes::go_file();
my $go   = do {
    local $/;
    open( my $fh, '<', $file ) or BAIL_OUT("Cannot read $file: $!");
    <$fh>;
};

my ( $types, $vendors ) = GenGoSwitchTypes::switch_types();
my $fix = 'run addons/dev-helpers/gen-go-switch-types.pl';
is_deeply( differences( [ go_list( $go, 'Types' ) ], $types ), { missing => [], extra => [] },
    "the switch types of Go are the ones of pf::SwitchFactory ($fix)" );
is_deeply( differences( [ go_list( $go, 'Vendors' ) ], $vendors ), { missing => [], extra => [] },
    "the switch vendors of Go are the ones of pf::SwitchFactory ($fix)" );
is( $go, GenGoSwitchTypes::go_source(), "$file is the generated one ($fix)" );

=head2 differences

The names of Perl missing in Go, and the extra names of Go

=cut

sub differences {
    my ( $go, $perl ) = @_;
    my %go   = map { $_ => 1 } @$go;
    my %perl = map { $_ => 1 } @$perl;
    return {
        missing => [ grep { !$go{$_} } @$perl ],
        extra   => [ grep { !$perl{$_} } @$go ],
    };
}

=head2 go_list

The strings of a []string variable of the Go file

=cut

sub go_list {
    my ( $source, $name ) = @_;
    my ($body) = $source =~ /^var \Q$name\E = \[\]string\{\n(.*?)^\}/ms
      or return;
    return map { s/\\(.)/$1/gr } $body =~ /^\t"((?:[^"\\]|\\.)*)",$/mg;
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
