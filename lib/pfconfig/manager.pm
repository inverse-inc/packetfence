package pfconfig::manager;

=head1 NAME

pfconfig::manager

=cut

=head1 DESCRIPTION

pfconfig::manager

This module controls the access, buikd and expiration of the config namespaces

This module will serve as an interface to build and cache the namespaces

It will first search in the raw in-memory cache, then the layer 2 backend (pfconfig::backend),
then it will build the associated object of the namespace

=cut

=head1 USAGE

In order to access the configuration namespaces :
- Instanciate the object
- Then call get_cache on a specific namespace in order to fetch it
- The classes that build the namespaces are located in pfconfig::namespaces

=cut

use strict;
use warnings;

use JSON::MaybeXS;
use List::MoreUtils qw(any firstval uniq);
use Scalar::Util qw(refaddr reftype tainted blessed);
use UNIVERSAL::require;
use pf::log;
use pf::util;
use Fcntl;
use Time::HiRes qw(stat time);
use File::Find;
use pfconfig::util qw(normalize_namespace_query is_valid_namespace);
use POSIX;
use POSIX::2008;
use List::MoreUtils qw(first_index);
use Tie::IxHash;
use pfconfig::config;
use pf::constants::user;
use pfconfig::git_storage;
use pf::config::crypt;
use pf::config::crypt::object;
use pf::config::crypt::object::freeze;
use Scalar::Util qw(reftype);

my $ordered_prefix = "ORDERED::";

=head2 config_builder

Builds the object associated to a namespace
See it as a mini-factory

=cut

sub config_builder {
    my ( $self, $namespace ) = @_;
    my $logger = get_logger;
    my $elem = $self->get_namespace($namespace);
    my $tmp  = $elem->build();
    return filter_data($tmp);
}

sub filter_data {
    my ($value) = @_;
    return $value if !defined $value;
    my $ref_type = reftype($value);
    if (!defined ($ref_type)) {
        if (rindex($value, $pf::config::crypt::PREFIX, 0) == 0) {
            return pf::config::crypt::object->new($value);
        }
        return $value;
    }

    if ($ref_type eq 'ARRAY') {
        for (my $i =0;$i<@$value;$i++) {
            $value->[$i] = filter_data($value->[$i]);
        }

        return $value;
    }

    if ($ref_type eq 'HASH') {
        while (my ($k, $v) = each %$value) {
            $value->{$k} = filter_data($v);
        }

        return $value;
    }

    return $value;
}

=head2 get_namespace

Dynamicly requires the namespace module and instanciates the object associated to it

=cut

sub get_namespace {
    my ( $self, $name ) = @_;

    my $logger = get_logger;

    my $full_name = $name;

    unless (is_valid_namespace($name)) {
        $logger->warn("Invalid namespace name " . ($name // 'undef'));
        return undef;
    }

    my @args;
    ($name, @args) = pfconfig::util::parse_namespace($name);

    my $type   = "pfconfig::namespaces::$name";

    $type = untaint_chain($type);

    # load the module to instantiate
    if ( !$type->require() ) {
        $logger->error( "Can not load namespace $name " . "Read the following message for details: $@" );
        return undef;
    }

    my $elem = $type->new($self, @args);

    return $elem;
}

=head2 is_overlayed_namespace

Returns 0 if the namespace is static, 1 if it is an overlayed namespace

=cut

sub is_overlayed_namespace {
    my ($self, $base_namespace) = @_;
    if($base_namespace =~ /.*\(.+\)$/){
        return 1;
    }
    return 0;
}

=head2 overlayed_namespaces

Returns the overlayed namespaces for a static namespace
  ex :
    static namespace : "config::Pf"
    overlayed namespaces : ("config::Pf(some-argument)", "config::Pf(another-argument)")

=cut

sub overlayed_namespaces {
    my ($self, $base_namespace) = @_;

    # Namespace is an empty overlay
    if($base_namespace =~ /(.+)\(\)$/) {
        $base_namespace = $1;
    }

    # An overlayed namespace can't have overlayed namespaces
    return () if $self->is_overlayed_namespace($base_namespace);

    my @namespaces = @{ $self->all_overlayed_namespaces() };
    my @overlayed_namespaces;
    $base_namespace = quotemeta($base_namespace);
    foreach my $namespace (@namespaces){
        if($namespace =~ /^$base_namespace/){
            push @overlayed_namespaces, $namespace if $self->is_overlayed_namespace($namespace);
        }
    }
    return @overlayed_namespaces;
}

=head2 all_overlayed_namespaces

Returns an Array ref of all the overlayed namespaces persisted in the backend

=cut

sub all_overlayed_namespaces {
    my ($self) = @_;
    return [ uniq($self->{cache}->list_matching('\(.+\)$'), $self->list_control_overlayed_namespaces()) ];
}

=head2 list_control_overlayed_namespaces

List all the overlayed namespaces contained in the control directory

=cut

sub list_control_overlayed_namespaces {
    my ($self) = @_;
    my $control_dir = $pfconfig::constants::CONTROL_FILE_DIR;
    my @modules;
    if(! -d $pfconfig::constants::CONTROL_FILE_DIR) {
        return @modules;
    }
    find(
        {   wanted => sub {
                my $module = $_;
                #Ignore directories
                return if -d $module;
                $module =~ s/$control_dir\///g;
                return if $module !~ /-control$/;
                $module =~ s/\-control$//g;
                if($module =~ /\(.*\)$/) {
                    push @modules, $module;
                }
            },
            no_chdir => 1
        },
        $control_dir
    );
    @modules = sort @modules;
    return @modules;
}

=head2 new

Constructor for the manager

=cut

sub new {
    my ($class) = @_;
    my $self = bless {}, $class;

    $self->init_cache();

    return $self;
}

=head2 init_cache

Creates the backend and internal data structures for the L1 and L2 cache

=cut

sub init_cache {
    my ($self) = @_;
    my $logger = get_logger;

    $self->{cache} = pfconfig::config->new->get_backend;
    $self->{memory}       = {};
    # Timestamp of the control file that was in effect when each namespace was
    # loaded in $self->{memory}. See is_valid
    $self->{control_timestamp} = {};
    $self->{last_touch_cache} = time;
}

=head2 touch_cache

Updates the timestamp on the control file
That sends the signal that the raw memory is expired
Returns the timestamp of the expiration it just did, so a caller can record that one rather
than whichever one the control file carries by the time it gets around to reading it itself

=cut

sub touch_cache {
    my ( $self, $what ) = @_;
    $what =~ s/\//;/g;
    $what = normalize_namespace_query($what);
    my $filename = pfconfig::util::control_file_path($what);
    $filename = untaint_chain($filename);
    my $timestamp = touch_file($filename);
    $self->{last_touch_cache} = $pfconfig::cached::LAST_TOUCH_CACHE = $pfconfig::cached::RELOADED_TOUCH_CACHE = time;
    return $timestamp;
}

=head2 get_cache

Gets a namespace either in the L1, L2 or L3 (builds it)
Will use the control_timestamp hash to know if it's still valid
It should not have to build the L3 since that's the slowest. The L3 should be built externally and this should only have to call the L2

=cut

sub get_cache {
    my ( $self, $what ) = @_;

    my $logger = get_logger;
    unless (is_valid_namespace($what)) {
        $logger->warn("Invalid namespace name " . ($what // 'undef'));
        return undef;
    }

    $what = normalize_namespace_query($what);

    # we look in raw memory and make sure that it's not expired
    my $memory = $self->{memory}{$what};
    unless (defined($memory) && $self->is_valid($what)) {
        # Read the control file timestamp before loading. If the namespace gets
        # expired while we are loading it, we keep the timestamp from before the
        # expiration and reload on the next access instead of missing the change.
        # Create the file when it isn't there yet (fresh install, var/control wiped):
        # without a timestamp what we are about to load is invalid on arrival and the
        # next access pays another L2 round trip for it
        my $control_timestamp = $self->control_file_timestamp($what)
            // $self->touch_cache($what);
        my $cached = $self->{cache}->get($what);
        # raw memory is expired but cache is not
        if ($cached) {
            $logger->debug("Getting $what from cache backend");
            $memory = $cached;
            $self->{memory}{$what} = $cached;
            $self->{control_timestamp}{$what} = $control_timestamp;
        } else {
            # everything is expired. need to rebuild completely
            $memory = $self->cache_resource($what);
        }
    }

    return $memory;
}

=head2 get_cache_ordered

Same as get_cache but it will order all the keys when the resource is a hash

=cut

sub get_cache_ordered {
    my ($self, $what) = @_;

    unless (is_valid_namespace($what)) {
        get_logger->warn("Invalid namespace name " . ($what // 'undef'));
        return undef;
    }

    $what = normalize_namespace_query($what);
    
    my $memory = $self->{memory}{"$ordered_prefix$what"};

    unless (defined($memory) && $self->is_valid($what)) {
        $memory = $self->get_cache($what);

        if(ref($memory) eq "HASH") {
            $memory = $self->tie_ixhash_copied($memory);
        }
        
        $self->{memory}{"$ordered_prefix$what"} = $memory;
    }

    return $memory;
}

=head2 post_process_element

Post processes an element fetched from the cache backend
For now, it is used only to transform non-ordered hashes into ordered ones so forked processes have the same ordering of the keys

=cut

sub post_process_element {
    my ($self, $what, $element) = @_;
    return $element;
}

=head2 tie_ixhash_copied

tie_ixhash_copied

=cut

sub tie_ixhash_copied {
    my ($self, $hash) = @_;
    tie my %copy, 'Tie::IxHash';
    my @keys = keys(%$hash);
    @keys = sort(@keys);
    @copy{@keys} = @{$hash}{@keys};
    return tied(%copy);
}

=head2 cache_resource

Builds the resource associated to a namespace and then caches it in the L1 and L2

=cut

sub cache_resource {
    my ( $self, $what ) = @_;
    my $logger = get_logger;

    $what = normalize_namespace_query($what);

    $logger->debug("loading $what from outside");
    my $result = $self->config_builder($what);
    # inflates the element if necessary
    $result = $self->post_process_element($what, $result);
    my $cache_w = $self->{cache}->set( $what, $result, 864000 );
    unless ($cache_w) {
        my $message = "Could not write namespace $what to L2 cache !";
        print STDERR $message . "\n";
        $logger->error($message);
    } else {
        $logger->trace("Cache write gave : $cache_w");
    }
    if (!$self->{pfconfig_server} && !pfconfig::git_storage->is_enabled) {
        pfconfig::util::socket_expire(namespace => $what, light => 1);
    }
    my $control_timestamp;
    if ($self->{pfconfig_server} || !$cache_w) {
        # Keep our own expiration marker, including when bootstrap has no L2.
        # Reading it back could adopt a concurrent writer's expiration.
        $control_timestamp = $self->touch_cache($what);
    }
    # External builds successfully written to L2 stay invalid until reloaded: the pfconfig
    # server expires the namespace for us, and we cannot tell the timestamp of an expiration
    # we did not do. $control_timestamp is left undefined for them on purpose, which makes
    # is_valid report the entry below as invalid, so the first get_cache reloads it from L2
    # and records the timestamp that came with it. Keeping such a manager around therefore
    # costs one L2 round trip per namespace instead of serving it from memory
    $self->{memory}->{$what}       = $result;
    delete $self->{memory}->{"$ordered_prefix$what"};
    $self->{control_timestamp}->{$what} = $control_timestamp;

    return $result;

}

=head2 control_file_timestamp

Returns the modification timestamp of the control file of a namespace
Returns undef when the control file doesn't exist

=cut

sub control_file_timestamp {
    my ( $self, $what ) = @_;
    return ( stat( pfconfig::util::control_file_path($what) ) )[9];
}

=head2 is_valid

Method that is used to determine if the object has been refreshed in pfconfig
Uses the control files in var/control and the control_timestamp hash to know if a namespace has expired

=cut

sub is_valid {
    my ( $self, $what ) = @_;
    my $logger         = get_logger;
    my $file_timestamp = $self->control_file_timestamp($what);

    unless ( defined($file_timestamp) ) {
        $logger->warn(
            "Filesystem timestamp is not set for $what. Setting it as now and considering memory as invalid."
        );
        $self->touch_cache($what);
        return 0;
    }

    my $memory_timestamp = $self->{control_timestamp}->{$what};
    $logger->trace(
        sub {
            "Control file has timestamp $file_timestamp and memory was loaded with timestamp "
                . ( $memory_timestamp // 'none' ) . " for key $what";
        }
    );

    # The control file is touched every time the namespace is expired, so any change
    # of its timestamp means what we have in memory is stale.
    # Only timestamps of the control file are compared with each other, never with the
    # local time: the file is touched by whichever process expired the namespace, and
    # its clock can be ahead of ours (another container, another cluster member) or
    # step backwards, which would otherwise keep the namespace expired forever
    if ( defined($memory_timestamp) && $memory_timestamp == $file_timestamp ) {
        $logger->trace("Memory configuration is still valid for key $what");
        return 1;
    }
    else {
        $logger->debug("Memory configuration is not valid anymore for key $what");
        return 0;
    }
}

=head2 expire

Expire a namespace in the cache and rebuild it
If the namespace has child resources, it expires them too.
Will expire the memory cache after building

If expiring an overlayed namespace, it doesn't expire it's child resources as it's considered as a final resource to not duplicate expiration during it's associated namespace.

To fully expire a namespace with it's child resources and overlayed namespaces, the non-overlayed namespace must be passed to expire

=cut

sub expire {
    my ( $self, $what, $light ) = @_;
    $self->expire_namespaces([$what], $light);
}

=head2 expire_namespaces

Expire the given namespaces and everything that derives from them (child
resources, overlayed namespaces), each once, a namespace only after all the
namespaces it derives from in this run: a resource with several parents (e.g.
resource::pfconnector_static_connections, built from config::Connector and
config::DnsConnectors) is otherwise rebuilt as soon as its first parent is,
from the previous value of the others, and skipped when they are rebuilt.

=cut

sub expire_namespaces {
    my ( $self, $namespaces, $light ) = @_;

    # What the expiry reaches, in discovery order, and the derived namespaces
    # of each
    my ( @order, %seen, %children );
    my $visit;
    $visit = sub {
        my ($what) = @_;
        return if $seen{$what}++;
        push @order, $what;
        # An overlayed namespace is final: its base namespace expires the rest
        return if $self->is_overlayed_namespace($what);
        my $namespace = $self->get_namespace($what);
        my @derived = (
            # prevent deep recursion on namespace itself
            ( grep { $_ ne $what } $self->overlayed_namespaces($what) ),
            @{ ( $namespace && $namespace->{child_resources} ) // [] },
        );
        for my $derived ( map { normalize_namespace_query($_) } @derived ) {
            push @{ $children{$what} }, $derived;
            $visit->($derived);
        }
    };
    for my $what (@$namespaces) {
        unless (is_valid_namespace($what)) {
            get_logger->warn("Invalid namespace name " . ($what // 'undef'));
            next;
        }
        $visit->( normalize_namespace_query($what) );
    }
    undef $visit;

    # Topological order (Kahn), discovery order among the ready namespaces
    my %parents = map { $_ => 0 } @order;
    for my $what (@order) {
        $parents{$_}++ for @{ $children{$what} // [] };
    }
    my @ready = grep { !$parents{$_} } @order;
    my %done;
    while (@ready) {
        my $what = shift @ready;
        $self->_expire_namespace( $what, $light );
        $done{$what} = 1;
        for my $child ( @{ $children{$what} // [] } ) {
            push @ready, $child unless --$parents{$child};
        }
    }

    # A dependency cycle leaves namespaces behind: expire them anyway
    my @left = grep { !$done{$_} } @order;
    if (@left) {
        get_logger->warn("Dependency cycle between the namespaces @left, expiring them in discovery order");
        $self->_expire_namespace( $_, $light ) for @left;
    }
}

sub _expire_namespace {
    my ( $self, $what, $light ) = @_;
    my $logger = get_logger;
    if(defined($light) && $light){
        $logger->info("Light expiring resource : $what");
        delete $self->{control_timestamp}->{$what};
        $self->touch_cache($what);
    }
    else {
        $logger->info("Hard expiring resource : $what");
        $self->cache_resource($what);
    }

    delete $self->{memory}->{"$ordered_prefix$what"};
}

=head2 list_namespaces

Method that lists the namespaces available to pfconfig
Has an ignore list declared below

=cut

sub list_namespaces {
    my ( $self, $what ) = @_;

    my $static_namespaces = $self->list_static_namespaces();
    my $overlayed_namespaces = $self->all_overlayed_namespaces;
    return (@$static_namespaces, @$overlayed_namespaces);
}

our %skip = ( 'config'=> 1, 'resource'=> 1, 'config::template'=> 1, 'FilterEngine::AccessScopes' => 1 );

sub list_static_namespaces {
    my $namespace_dir = "/usr/local/pf/lib/pfconfig/namespaces";
    my @modules;
    find(
        {   wanted => sub {
                my $module = $_;
                #Ignore directories
                return if -d $module;
                return unless $module =~ /\.pm$/;
                $module =~ s/$namespace_dir\///g;
                $module =~ s/\.pm$//g;
                $module =~ s/\//::/g;
                return if $module =~ /::\..*$/;
                return if $module =~ /^\..*$/;
                return if exists $skip{$module};
                push @modules, $module;
            },
            no_chdir => 1
        },
        $namespace_dir
    );
    @modules = sort @modules;
    return \@modules;
}

sub list_top_namespaces {
    my ( $self ) = @_;
    my $static_namespaces = $self->list_static_namespaces();
    my @children;
    my @top_level_namespaces;

    foreach my $namespace (@$static_namespaces){
        my $o = $self->get_namespace($namespace);
        push @children, @{$o->{child_resources}} if $o->{child_resources};
    }

    foreach my $namespace (@$static_namespaces){
        push @top_level_namespaces, $namespace unless any { $_ eq $namespace } @children;
    }

    return @top_level_namespaces;
}

=head2 preload_all

Method that preloads all the objects through the get_cache method
Will build the object if needed and make sure it's in L1

=cut

sub preload_all {
    my ($self) = @_;
    my @namespaces = $self->list_namespaces;
    print "\n------------------\n";
    foreach my $namespace (@namespaces) {
        if ( !defined $namespace || $namespace eq '' ) {
            print "Skipping empty namespace\n";
            next;
        }
        $namespace = normalize_namespace_query($namespace);

        print "Preloading $namespace\n";
        $self->get_cache($namespace);
        $self->config_builder($namespace);
    }
    print "------------------\n";
}

=head2 expire_all

Method that expires all the namespaces defined by list_namespaces

=cut

sub expire_all {
    my ($self, $light) = @_;
    my $logger = get_logger;
    $self->expire_namespaces([$self->list_top_namespaces], $light);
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

# vim: set shiftwidth=4:
# vim: set expandtab:
# vim: set backspace=indent,eol,start:
