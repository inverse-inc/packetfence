#!/usr/bin/perl

=head1 NAME

namespaces_lazy_init

=head1 DESCRIPTION

Namespaces that derive from another namespace build it in build, not in their
constructor: pfconfig::manager creates each namespace on every expire, light
ones included, only to read its child resources.

=over

=item resource::network_config builds config::Pf (child of config::Cluster,
light expired on every peer for each configuration save)

=item resource::connectors_ordered builds config::Connector

=item resource::accounting_triggers and
resource::bandwidth_expired_security_events build FilterEngine::SecurityEvent

=back

=cut

use strict;
use warnings;

BEGIN {
    use lib qw(/usr/local/pf/t);
    use setup_test_config;
}

use Test::More tests => 18;
use Test::NoWarnings;
use pfconfig::manager;
use pfconfig::namespaces::config::Pf;
use pfconfig::namespaces::config::Connector;
use pfconfig::namespaces::FilterEngine::SecurityEvent;

# Count the builds of each namespace class
my %builds;
my @touched;
{
    no warnings 'redefine';
    for my $class (qw(config::Pf config::Connector FilterEngine::SecurityEvent)) {
        # can: config::Connector inherits its build
        my $build = "pfconfig::namespaces::$class"->can('build');
        no strict 'refs';
        *{"pfconfig::namespaces::${class}::build"} = sub { $builds{$class}++; goto &$build };
    }
    # A light expire only touches the control files: record them instead
    *pfconfig::manager::touch_cache = sub { push @touched, $_[1] };
}

my $manager = pfconfig::manager->new;
# Build what the namespaces read first: a cache miss builds them too
$manager->get_cache($_) for qw(config::Pf interfaces config::Network resource::clusters_hostname_map config::Cluster config::Connector FilterEngine::SecurityEvent);

my @cases = (
    [ 'resource::network_config', 'config::Pf', 'config::Cluster' ],
    [ 'resource::connectors_ordered', 'config::Connector', 'config::Connector' ],
    [ 'resource::accounting_triggers', 'FilterEngine::SecurityEvent', 'FilterEngine::SecurityEvent' ],
    [ 'resource::bandwidth_expired_security_events', 'FilterEngine::SecurityEvent', 'FilterEngine::SecurityEvent' ],
);

for my $case (@cases) {
    my ($name, $built, $parent) = @$case;
    %builds = ();
    my $namespace = $manager->get_namespace($name);
    is($builds{$built} // 0, 0, "creating $name does not build $built");
    $namespace->build;
    is($builds{$built} // 0, 1, "building $name builds $built once");

    %builds = ();
    @touched = ();
    $manager->expire($parent, 1);
    ok((grep { /^\Q$name\E\b/ } @touched), "a light expire of $parent reaches $name");
    is($builds{$built} // 0, 0, "a light expire of $parent does not build $built");
}

is_deeply(
    [ sort keys %{ $manager->get_namespace('resource::network_config')->build } ],
    [ sort keys %{ $manager->get_cache('config::Network') } ],
    'resource::network_config builds every network'
);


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
