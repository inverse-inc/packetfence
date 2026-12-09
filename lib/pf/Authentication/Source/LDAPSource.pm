package pf::Authentication::Source::LDAPSource;

=head1 NAME

pf::Authentication::Source::LDAPSource

=head1 DESCRIPTION

=cut

use pf::log;
use pf::constants qw($TRUE $FALSE);
use pf::constants::authentication::messages;
use pf::Authentication::constants qw($DEFAULT_LDAP_READ_TIMEOUT $DEFAULT_LDAP_WRITE_TIMEOUT $DEFAULT_LDAP_CONNECTION_TIMEOUT $DEFAULT_LDAP_DEAD_DURATION);
use pf::Authentication::Condition;
use pf::CHI;
use pf::util;
use Readonly;

use pf::LDAP;
use List::Util;
use Net::LDAP::Util qw(escape_filter_value);
use pf::config qw(%Config);
use List::MoreUtils qw(uniq any firstval none);
use pf::StatsD::Timer;
use pf::util::statsd qw(called);

use Moose;
use pf::Moose::Types;
extends 'pf::Authentication::Source';
with qw(pf::Authentication::InternalRole);

# available encryption
use constant {
    NONE => "none",
    SSL => "ssl",
    TLS => "starttls",
};

our %sslargs_mapping = (
    verify      => 'verify',
    client_cert_file => 'clientcert',
    client_key_file  => 'clientkey',
    ca_file     => 'cafile',
);

Readonly our %ATTRIBUTES_MAP => (
  'firstname'   => "givenName",
  'lastname'    => "sn",
  'address'     => "physicalDeliveryOfficeName",
  'telephone'   => "telephoneNumber",
  'email'       => "mailLocalAddress|mailAlternateAddress|mail",
  'work_phone'  => "homePhone",
  'cell_phone'  => "mobile",
  'company'     => "company",
  'title'       => "title",
);

has '+type' => (default => 'LDAP');
has 'host' => (isa => 'ArrayOfStr', is => 'rw', default => sub { [] }, coerce => 1);
has 'port' => (isa => 'Maybe[Int]', is => 'rw', default => 389);
has 'connection_timeout' => ( isa => 'Num', is => 'rw', default => $DEFAULT_LDAP_CONNECTION_TIMEOUT );
has 'write_timeout' => (isa => 'Num', is => 'rw', default => $DEFAULT_LDAP_WRITE_TIMEOUT);
has 'read_timeout' => (isa => 'Num', is => 'rw', default => $DEFAULT_LDAP_READ_TIMEOUT);
has 'basedn' => (isa => 'Str', is => 'rw', required => 1);
has 'binddn' => (isa => 'Maybe[Str]', is => 'rw');
has 'password' => (isa => 'Maybe[Str]', is => 'rw');
has 'encryption' => (isa => 'Str', is => 'rw', required => 1);
has 'scope' => (isa => 'Str', is => 'rw', required => 1);
has 'usernameattribute' => (isa => 'Str', is => 'rw', required => 1);
has 'searchattributes' => (isa => 'ArrayRef[Str]', is => 'rw', required => 0);
has 'append_to_searchattributes' => (isa => 'Maybe[Str]', is => 'rw', required => 0);
has '_cached_connection' => (is => 'rw');
# Search results shared by the rules of one match() call (see preMatchProcessing)
has '_search_memo' => (is => 'rw');
has 'cache_match' => ( isa => 'Bool', is => 'rw', default => 0 );
has 'email_attribute' => (isa => 'Maybe[Str]', is => 'rw', default => 'mail');
has 'monitor' => ( isa => 'Bool', is => 'rw', default => 1 );
has 'shuffle' => ( isa => 'Bool', is => 'rw', default => 0 );
has 'dead_duration' => ( isa => 'Num', is => 'rw', default => $DEFAULT_LDAP_DEAD_DURATION);
has 'client_cert_file' => ( isa => 'Maybe[Str]', is => 'rw', default => "");
has 'client_key_file' => ( isa => 'Maybe[Str]', is => 'rw', default => "");
has 'ca_file' => (isa => 'Maybe[Str]', is => 'rw', default => '');
has 'verify' => ( isa => 'Str', is => 'rw', default => 'none');
has 'use_connector' => (isa => 'Bool', is => 'rw', default => 1);
has '_ldap_attributes' => ( isa => 'ArrayRef', is => 'rw', default => sub { [] });

our $logger = get_logger();

=head1 METHODS

=head2 dynamic_routing_module

Which module to use for DynamicRouting

=cut

sub dynamic_routing_module { 'Authentication::Login' }


=head2 available_attributes

=cut

sub available_attributes {
    my $self = shift;

    my $super_attributes = $self->SUPER::available_attributes;
    my @ldap_attributes = $self->ldap_attributes;

    # We check if our username attribute is present, if not we add it.
    my $usernameattribute = $self->{'usernameattribute'};
    if ( length ($usernameattribute) && !grep {$_->{value} eq $usernameattribute } @ldap_attributes ) {
        push (@ldap_attributes, { value => $usernameattribute, type => $Conditions::LDAP_ATTRIBUTE });
    }
    push(@$super_attributes, @ldap_attributes);
    my %seen;
    @$super_attributes = grep { ! $seen{$_->{value}}++ } @$super_attributes;

    return [{ value => $Conditions::LDAP_FILTER, type => $Conditions::LDAP_FILTER  }, sort { lc($a->{value}) cmp lc($b->{value}) } @$super_attributes]
}

=head2 ldap_attributes

get the ldap attributes

=cut

sub ldap_attributes {
    my ($self) = @_;
    my @ldap_attributes = (
        (map { { value => $_, type => $Conditions::LDAP_ATTRIBUTE } } @{$Config{advanced}->{ldap_attributes}}),
        @{$self->_ldap_attributes},
    );

    my %seen;
    return grep { !$seen{$_->{value}}++ } @ldap_attributes;
}

=head2 common_attributes

Add the radius attributes to the common attributes

=cut

sub common_attributes {
    my $self = shift;
    my $super_common_attributes = $self->SUPER::common_attributes;
    my @radius_attributes = map { {value => "radius_request.".$_, type => $Conditions::SUBSTRING}} qw(
        TLS-Client-Cert-Serial
        TLS-Client-Cert-Expiration
        TLS-Client-Cert-Issuer
        TLS-Client-Cert-Subject
        TLS-Client-Cert-Common-Name
        TLS-Client-Cert-Filename
        TLS-Client-Cert-Subject-Alt-Name-Email
        TLS-Client-Cert-X509v3-Extended-Key-Usage
        TLS-Cert-Serial
        TLS-Cert-Expiration
        TLS-Cert-Issuer
        TLS-Cert-Subject
        TLS-Cert-Common-Name
        TLS-Client-Cert-Subject-Alt-Name-Dns
    );

    push(@radius_attributes, map { {value => "radius_request.".$_, type => $Conditions::SUBSTRING}} @{$Config{radius_configuration}->{radius_attributes}});
    push(@$super_common_attributes, @radius_attributes);

    return $super_common_attributes;
}

=head2 authenticate

=cut

sub authenticate {
  my ( $self, $username, $password ) = @_;
  my $timer_stat_prefix = called() . "." .  $self->{'id'};
  my $timer = pf::StatsD::Timer->new({'stat' => "${timer_stat_prefix}", level => 6});
  my $before; # will hold time before StatsD calls

  my ($connection, $LDAPServer, $LDAPServerPort ) = $self->_connect();

  if (!defined($connection)) {
    return ($FALSE, $COMMUNICATION_ERROR_MSG);
  }

  my $filter = $self->_makefilter($username);

  my $result = do {
    my $timer = pf::StatsD::Timer->new({'stat' => "${timer_stat_prefix}.search", level => 7});
    $connection->search(
      base => $self->{'basedn'},
      filter => $filter,
      scope => $self->{'scope'},
      attrs => ['dn']
    );
  };

  if ($result->is_error) {
    $logger->error("[$self->{'id'}] Unable to execute search $filter from $self->{'basedn'} on $LDAPServer:$LDAPServerPort :" . $result->error_desc());
    $pf::StatsD::statsd->increment(called() . "." . $self->{'id'} .".error.count" );
    return ($FALSE, $COMMUNICATION_ERROR_MSG);
  }

  if ($result->count == 0) {
    $logger->warn("[$self->{'id'}] No entries found (". $result->count .") with filter $filter from $self->{'basedn'} on $LDAPServer:$LDAPServerPort");
    $pf::StatsD::statsd->increment(called() . "." . $self->{'id'} . ".failure.count" );
    return ($FALSE, $AUTH_FAIL_MSG);
  } elsif ($result->count > 1) {
    $logger->warn("[$self->{'id'}] Unexpected number of entries found (" . $result->count .") with filter $filter from $self->{'basedn'} on $LDAPServer:$LDAPServerPort for source $self->{'id'}");
    $pf::StatsD::statsd->increment(called() . "." . $self->{'id'} . ".failure.count" );
    return ($FALSE, $AUTH_FAIL_MSG);
  }

  my $user = $result->entry(0);

  $result = do {
    my $timer = pf::StatsD::Timer->new({'stat' => "${timer_stat_prefix}.bind", level => 7});
    $connection->bind($user->dn, password => $password)
  };

  if ($result->is_error) {
    $logger->warn("[$self->{'id'}] User " . $user->dn . " cannot bind from $self->{'basedn'} on $LDAPServer:$LDAPServerPort: " . $result->error_desc());
    $pf::StatsD::statsd->increment(called() . "." . $self->{'id'} . ".failure.count" );
    return ($FALSE, $AUTH_FAIL_MSG);
  }

  $logger->info("[$self->{'id'}] Authentication successful for $username");
  return ($TRUE, $AUTH_SUCCESS_MSG);
}


=head2 _connect

Try every server in @LDAPSERVER in turn.
Returns the connection object and a valid LDAP server and port or undef
if all connections fail

=cut

sub _connect {
  my $self = shift;
  my $timer_stat_prefix = called() . "." .  $self->{'id'};
  my $timer = pf::StatsD::Timer->new({ 'stat' => "${timer_stat_prefix}", level => 7});
  my $connection;
  my $logger = Log::Log4perl::get_logger(__PACKAGE__);
  my $LDAPServer;
  my @LDAPServers;
  if ($self->{'encryption'} eq SSL && $self->{'verify'} eq 'require') {
      # Not expanding hostnames in order to allow LDAPS to send SNI header and verify hostname header against certifcate (at the cost of IP based round robin)
      @LDAPServers = @{$self->{'host'} // []};
  } else {
      # Lookup the server hostnames to IPs so they can be shuffled better and to improve the failure detection
      if(!$self->use_connector) {
          @LDAPServers = map { valid_ip($_) ? $_ : @{resolve($_) // []} } @{$self->{'host'} // []};
      } else {
          @LDAPServers = @{$self->{'host'} // []};
      }
  }
  if ($self->shuffle) {
      @LDAPServers = List::Util::shuffle @LDAPServers;
  }

  my $LDAPServerPort =  $self->{'port'} ;
  my %LDAPArgs = $self->_LDAPArgs();
  my $try_connect = sub {
      my $honor_dead = shift;
      TRYSERVER:
      foreach my $s (@LDAPServers) {
        $LDAPServer = $s;
        $LDAPServerPort =  $self->{'port'} ;
        
        my $dead_cache_key = "SERVER_DEAD:".$self->{id}.":$LDAPServer";

        if($honor_dead && $self->cache->get($dead_cache_key)) {
          $logger->warn("[$self->{'id'}] $LDAPServer detected as dead, switching to next server");
          next TRYSERVER;
        }

        if($self->use_connector) {
            require pf::factory::connector;
            my $dest_ip = pf::factory::connector->resolve($LDAPServer);
            if (!defined $dest_ip) {
                $logger->warn("[$self->{'id'}] Unable to resolve $LDAPServer, switching to next server");
                # Like a server that can't be reached: don't ask the resolver
                # again on every bind for dead_duration
                if($honor_dead && $self->dead_duration) {
                    $self->cache->set($dead_cache_key, $TRUE, $self->dead_duration);
                }
                next TRYSERVER;
            }
            my $connector_conn = pf::factory::connector->for_ip($dest_ip)->dynreverse("$dest_ip:$LDAPServerPort");
            $connection = pf::LDAP->new(
                $connector_conn->{host},
                $self->_connectorTLSArgs($LDAPServer, %LDAPArgs),
                port => $connector_conn->{port},
            );
        } 
        else {
            $connection = pf::LDAP->new(
                $LDAPServer,
                %LDAPArgs,
            );
        }


        if (! defined($connection)) {
          $logger->warn("[$self->{'id'}] Unable to connect to $LDAPServer");
          if($honor_dead && $self->dead_duration) {
              $self->cache->set($dead_cache_key, $TRUE, $self->dead_duration);
          }
          next TRYSERVER;
        }


        $logger->debug("[$self->{'id'}] Using LDAP connection to $LDAPServer");
        return ( $connection, $LDAPServer, $LDAPServerPort );
      }
      return ( undef, $LDAPServer, $LDAPServerPort );
  };

  ($connection, $LDAPServer, $LDAPServerPort) = $try_connect->($TRUE);

  if (! defined($connection)) {
    $logger->error("[$self->{'id'}] Unable to connect to any LDAP server, will try while ignoring the dead servers detection");
    $pf::StatsD::statsd->increment("${timer_stat_prefix}.error.count" );
  } else {
    return ($connection, $LDAPServer, $LDAPServerPort);
  }
  
  # If we're here then all servers were marked dead or failed to get a valid connection
  # We now try again without honoring the dead servers flags
  ($connection, $LDAPServer, $LDAPServerPort) = $try_connect->($FALSE);
  
  if (! defined($connection)) {
    $logger->error("[$self->{'id'}] Unable to connect to any LDAP server");
    $pf::StatsD::statsd->increment("${timer_stat_prefix}.error.count" );
    return (undef, $LDAPServer, $LDAPServerPort);
  } else {
    return ($connection, $LDAPServer, $LDAPServerPort);
  }
}

sub _LDAPArgs {
    my ($self) = @_;
    my @credentials;
    if ( $self->{'binddn'} && $self->{'password'} ) {
        @credentials = ( $self->{'binddn'}, password => $self->{'password'} );
    }
    my $encryption  = $self->{encryption};
    my %args = (
        credentials   => \@credentials,
        port          => $self->{'port'},
        timeout       => $self->{'connection_timeout'},
        write_timeout => $self->{'write_timeout'},
        read_timeout  => $self->{'read_timeout'},
        encryption    => $encryption,
    );

    if ($encryption eq SSL) {
        $self->addSSLArgs(\%args)
    } elsif ($encryption eq TLS) {
        my %start_tls_options;
        $self->addSSLArgs(\%start_tls_options);
        $args{start_tls_options} = \%start_tls_options;
    }

    return %args;
}

=head2 _connectorTLSArgs

The TLS session goes to the connector's local endpoint, whose name is not
the one in the server's certificate: pass the configured server as the
certificate name (sslserver), which pf::LDAP also sends as SNI.
Net::LDAP verifies against it for "SSL Verify Mode" Optional and Required
(Optional maps to SSL_verify_mode 1, for which IO::Socket::SSL checks the
name on a client just as it does for Required) and ignores it for none, where
it still gives the right SNI to SNI-routing load balancers

=cut

sub _connectorTLSArgs {
    my ($self, $server, %args) = @_;
    my $encryption = $self->{'encryption'} // '';
    if ($encryption eq SSL) {
        $args{sslserver} = $server;
    } elsif ($encryption eq TLS) {
        $args{start_tls_options} = { %{ $args{start_tls_options} // {} }, sslserver => $server };
    }
    return %args;
}

sub addSSLArgs {
    my ($self, $args) = @_;
    while (my ($k1, $k2) = each %sslargs_mapping) {
        next if !exists $self->{$k1};
        my $v = $self->{$k1};
        next if !$v;
        $args->{$k2} = $v;
    }
}

=head2 cache

    get the cache object

=cut

sub cache {
    return pf::CHI->new( namespace => 'ldap_auth');
}

=head2 match_rule

match_rule

=cut

sub match_rule {
    my ($self, $rule, $params, $extra) = @_;
    if ($self->is_rule_cacheable($rule)) {
        my $results = $self->cache->compute_with_undef($self->rule_cache_key($rule, $params, $extra), sub {
            $pf::StatsD::statsd->increment("pf::Authentication::Source::LDAPSource::match_rule.$self->{id}.cache_miss.count" );
            return [$self->SUPER::match_rule($rule, $params, $extra)];
        });
        return @{$results // []};
    }
    return $self->SUPER::match_rule($rule, $params, $extra);
}

our %NON_CACHEABLE_OPS = (
   $Conditions::IS_BEFORE => 1, 
   $Conditions::IS_AFTER => 1, 
   $Conditions::IN_TIME_PERIOD => 1, 
);


=head2 is_rule_cacheable

is_rule_cacheable

=cut

sub is_rule_cacheable {
    my ($self, $rule) = @_;
    if (!defined ($rule) || !$self->cache_match) {
        return $FALSE;
    }
    return (any { exists $NON_CACHEABLE_OPS{$_->{operator} // ''}  } @{$rule->{'conditions'} // []}) ? $FALSE : $TRUE;
}


=head2 rule_cache_key

rule_cache_key

=cut

sub rule_cache_key {
    my ($self, $rule, $params, $extra) = @_;
    my %allowed_conditions = map { $_->{attribute} => 1 } @{$rule->{conditions} // []};
    my @key_values = (
        $self->{id},
        $rule->{id},
        $rule->{class},
        $rule->{cache_key},
        $params->{username} || $params->{email} || '',
        (
            map {
                my $v = $_->{value};
                ($v => $params->{$v})
            } grep { $_->{type} ne $Conditions::LDAP_ATTRIBUTE && exists $allowed_conditions{$_->{value}} } @{$self->common_attributes() // []}
        )
    );
    return \@key_values;
}

=head2 match_in_subclass

match_in_subclass

=cut

sub match_in_subclass {
    my ($self, $params, $rule, $own_conditions, $matching_conditions) = @_;
    my $basedn = $self->{'basedn'};
    my ($filter, $forcedbasedn) = $self->ldap_filter_for_conditions($own_conditions, $rule->match, $self->{'usernameattribute'}, $params);
    my $id = $self->id;
    if (! defined($filter)) {
        $logger->error("[$id] Missing parameters to construct LDAP filter");
        $pf::StatsD::statsd->increment(called() . "." . $id . ".error.count" );
        return (undef, undef);
    }
    if (defined($forcedbasedn) && $forcedbasedn ne '') {
        $basedn = $forcedbasedn;
    }
    return $self->_match_in_subclass($basedn, $filter, $params, $rule, $own_conditions, $matching_conditions);
}

=head2 _match_in_subclass

C<$params> are the parameters gathered at authentication (username, SSID, connection type, etc).

C<$rule> is the rule instance that defines the conditions.

C<$own_conditions> are the conditions specific to an LDAP source.

C<$basedn> is the basedn of the search

Conditions that match are added to C<$matching_conditions>.

=cut

sub _match_in_subclass {
    my ($self, $basedn, $filter, $params, $rule, $own_conditions, $matching_conditions) = @_;
    my $timer_stat_prefix = called() . "." .  $self->{'id'};
    my $timer = pf::StatsD::Timer->new({ 'stat' => "${timer_stat_prefix}",  level => 6});

    my $cached_connection = $self->_cached_connection;
    unless ( $cached_connection ) {
        my ($connection, $LDAPServer, $LDAPServerPort) = $self->_connect();
        if (! defined($connection)) {
            return (undef, undef);
        }

        $cached_connection = [$connection, $LDAPServer, $LDAPServerPort];
        $self->_cached_connection($cached_connection);
    }
    my ( $connection, $LDAPServer, $LDAPServerPort ) = @$cached_connection;
    my @attributes = map { $_->{'attribute'} } @{$own_conditions};
    if (my $action = firstval { $_->type eq $Actions::SET_ROLE_FROM_SOURCE } @{$rule->{actions} // []}) {
        push @attributes, $action->value;
    }

    # Regexp and static-group conditions are not part of the LDAP filter, so
    # consecutive rules of the same match() usually run the very same search
    # (the username lookup): run it once and reuse the entries for the other
    # rules of this request instead of one round trip per rule.
    my $memo = $self->_search_memo;
    my $memo_key = join("\0", $basedn, $filter, $self->{'scope'}, sort @attributes);
    my ($result, $result_count, @entries);
    if ($memo && exists $memo->{$memo_key}) {
        ($result_count, @entries) = ($memo->{$memo_key}{count}, @{$memo->{$memo_key}{entries}});
        $logger->debug("[$self->{'id'} $rule->{'id'}] Reusing the result of the search $filter from $basedn already done for this request");
    } else {
        $logger->warn("[$self->{'id'} $rule->{'id'}] Searching for $filter, from $basedn, with scope $self->{'scope'}");
        $result = do {
            my $timer = pf::StatsD::Timer->new({ 'stat' => "${timer_stat_prefix}.search",  level => 6});
            $connection->search(
              base => $basedn,
              filter => $filter,
              scope => $self->{'scope'},
              attrs => \@attributes
            )
        };

        if ($result->is_error) {
            $logger->error("[$self->{'id'}] Unable to execute search $filter from $basedn on $LDAPServer:$LDAPServerPort, we skip the rule.");
            $pf::StatsD::statsd->increment(called() . "." . $self->{'id'} . ".error.count" );
            return (undef, undef);
        }

        $result_count = $result->count;
        @entries = $result->entries;
        $memo->{$memo_key} = { count => $result_count, entries => [@entries] } if $memo;
    }

    $logger->debug("[$self->{'id'} $rule->{'id'}] Found $result_count results");
    if ($result_count == 1) {
        my $entry = $entries[0];
        my $dn = $entry->dn;
        my $entry_matches = 1;
        my ($condition, $attribute, $value);

        # Perform match on regexp conditions since they were not included in the LDAP filter
        foreach $condition (grep { $_->{'operator'} eq $Conditions::MATCHES } @{$own_conditions}) {
            $attribute = $condition->{'attribute'};
            $value = $condition->{'value'};
            my @attributes = $entry->get_value($attribute);
            if (scalar @attributes > 0 && grep /$value/i, @attributes) {
                $entry_matches = 1;
                $logger->debug("[$self->{'id'} $rule->{'id'}] Regexp $attribute =~ /$value/ matches ($dn)");
                last if ($rule->match eq $Rules::ANY)
            }
            else {
                $entry_matches = 0;
                if ($rule->match eq $Rules::ALL) {
                    last;
                }
            }
        }

        # Perform match on a static group condition since they require a second LDAP search
        foreach $condition (grep { $_->{'operator'} eq $Conditions::IS_MEMBER } @{$own_conditions}) {
            $value = escape_filter_value($condition->{'value'});
            $attribute = $entry->get_value($condition->{'attribute'}) // '';
            $attribute = escape_filter_value($attribute);
            # Search for any type of group definition:
            # - groupOfNames       => member (dn)
            # - groupOfUniqueNames => uniqueMember (dn)
            # - posixGroup         => memberUid (uid)
            my $dn_search = escape_filter_value($dn);
            $filter = "(|(member=${dn_search})(uniqueMember=${dn_search})(memberUid=${attribute}))";
            $logger->info("[$self->{'id'} $rule->{'id'}] Searching is_member filter $filter");
            $result = $connection->search
              (
               base => $value,
               filter => $filter,
               scope => $self->{ 'scope'},
               attrs => ['dn']
              );
            if ($result->is_error || $result->count != 1) {
                $entry_matches = 0;
                if ( $result->is_error ) {
                    $pf::StatsD::statsd->increment(called() . "." . $self->{'id'} . ".error.count" );
                    $logger->error(
                        "[$self->{'id'}] Unable to execute search $filter from $value on $LDAPServer:$LDAPServerPort, we skip the condition ("
                        . $result->error . ").");
                }

                if ($rule->match eq $Rules::ALL) {
                    last;
                }
            }
            else {
                $entry_matches = 1;
                $logger->debug("[$self->{'id'} $rule->{'id'}] Group $value has member $attribute ($dn)");
                last if ($rule->match eq $Rules::ANY);
            }
        }

        if ($entry_matches) {
            # If we found a result, we push all conditions as matched ones.
            # That is normal, as we used them all to build our LDAP filter.
            $logger->trace("[$self->{'id'} $rule->{'id'}] Found a match ($dn)");
            if ( (any {$_->type eq $Actions::SET_ROLE_ON_NOT_FOUND } @{$rule->{actions} // []}) && (none {$_->type eq $Actions::SET_ROLE } @{$rule->{actions} // []}) ) {
                $logger->trace("[$self->{'id'} $rule->{'id'}] match ($dn) but no set role action, continue");
            } else {
                push @{ $matching_conditions }, @{ $own_conditions };
                return ((($params->{'username'} || $params->{'email'}) ? $entry : undef), $Actions::SET_ROLE_ON_NOT_FOUND);
            }
        }
    }
    elsif($result_count > 1) {
        $logger->warn("[$self->{'id'} $rule->{'id'}] Found more than 1 match. Ignoring all of them. Make sure your filtering rules (on username and on email) can only return a single result");
    }
    else {
        $logger->debug("[$self->{'id'} $rule->{'id'}] No match found for this LDAP filter");
        if (any {$_->type eq $Actions::SET_ROLE_ON_NOT_FOUND } @{$rule->{actions} // []} ) {
            push @{ $matching_conditions }, @{ $own_conditions };
            return ($params->{'username'} || $params->{'email'}, $Actions::SET_ROLE);
        }
    }

    return (undef, undef);
}

=head2 test

Test if we can bind and search to the LDAP server

=cut

sub test {
  my ($self) = @_;

  # Connect
  my ( $connection, $LDAPServer, $LDAPServerPort ) = $self->_connect();
  my $id = $self->{id};

  if (!defined($connection)) {
    my $binddn = $self->{'binddn'} // '';
    $logger->warn("[$id] Unable to connect to any LDAP server");
    my @hosts = @{$self->{'host'} // []};
    my ($unresolved, $outside) = $self->_unresolvable_hosts;
    my @problems;
    if (@$unresolved) {
      push @problems, "Unable to resolve " . join(', ', @$unresolved) . ", check the DNS configuration" . ($self->use_connector ? " of the connector" : "");
    }
    foreach my $host (sort keys %$outside) {
      my @ips = @{$outside->{$host}};
      push @problems, "$host resolves to " . join(', ', @ips) . (@ips > 1 ? ", none of which is" : " which isn't") . " in any network of the connector, check the networks of the connector";
    }
    # Only blame the name resolution when none of the hosts could be used, otherwise a
    # connection or bind error on the other hosts is the main problem
    if (@problems && @$unresolved + keys(%$outside) == @hosts) {
      return ($FALSE, join('. ', @problems));
    }
    my $server = $LDAPServer // join(', ', @hosts);
    return ($FALSE, join('. ', "Can't connect to server or bind with '$binddn' on $server:$LDAPServerPort", @problems));
  }
  my $base = $self->{basedn};
  # Search
  my $filter = "($self->{'usernameattribute'}=packetfence)";
  my $result = $connection->search(
    base => $base,
    filter => $filter,
    scope => $self->{'scope'},
    attrs => ['dn'],
    sizelimit => 1,
  );

  if ($result->is_error) {
      $logger->warn("[$id] Unable to execute search $filter from '$base' on $LDAPServer:$LDAPServerPort: " . ($result->error // '' ));
      return ($FALSE, 'Wrong base DN or username attribute');
  }

  return ($TRUE, 'LDAP connect, bind and search successful');
}

=head2 _unresolvable_hosts

The configured hosts that are not IP addresses and can't be used because of
their name, using the same resolver as _connect: the hosts that can't be
resolved (arrayref), and with the connector the hosts whose addresses aren't
in any network of the connector (hashref host => addresses)

=cut

sub _unresolvable_hosts {
  my ($self) = @_;
  my (@unresolved, %outside);
  foreach my $host (@{$self->{'host'} // []}) {
    next if valid_ip($host);
    if ($self->use_connector) {
      require pf::factory::connector;
      next if defined(pf::factory::connector->resolve($host));
      # resolve fails when the name can't be resolved or when none of its
      # addresses is in a network of the connector, tell them apart
      my ($ips) = pf::factory::connector::resolve_dns_with_custom_resolver($host =~ /\.$/ ? $host : "$host.", $Config{pfdns_connector}{pfdns_connector_server});
      if ($ips && @$ips) {
        $outside{$host} = $ips;
      } else {
        push @unresolved, $host;
      }
    } else {
      push @unresolved, $host unless @{ resolve($host) // [] };
    }
  }
  return (\@unresolved, \%outside);
}

=head2 ldap_filter_for_conditions

This function is used to generate an LDAP filter based on conditions
from a rule.

In case of a catch all, there's no condition and we only check
for the usernameattribute - to match it in the source.

=cut

sub ldap_filter_for_conditions {
  my ($self, $conditions, $match, $usernameattribute, $params) = @_;
  my $timer_stat_prefix = called() . "." .  $self->{'id'};
  my $timer = pf::StatsD::Timer->new({ 'stat' => "${timer_stat_prefix}",  level => 7});
  if (my $filter = firstval { $_->operator eq $Conditions::MATCH_FILTER } @{$conditions // []}) {
       return $self->update_template($filter->value, $params);
  }
  my $basedn;

  my (@ldap_conditions, $expression);

  if ($params->{'username'}) {
      $expression = $self->_makefilter($params->{'username'});
  } elsif ($params->{'email'}) {
      my $email = escape_filter_value($params->{'email'});
      $expression = '(|(' . $self->{'email_attribute'} . '=' . $email . ')(proxyAddresses=smtp:' . $email . ')(mailLocalAddress=' . $email . ')(mailAlternateAddress=' . $email . '))';
  }

  if ($expression) {
      my $logical_op = ($match eq $Rules::ANY) ? '|' :   '&';
      foreach my $condition (@{$conditions}) {
          my $str;
          my $operator = $condition->{'operator'};
          my $attribute = $condition->{'attribute'};
          if ($attribute eq "basedn") {
              $basedn = $condition->{'value'};
              next;
          }

          my $value = escape_filter_value($condition->{'value'});
          if ($operator eq $Conditions::EQUALS) {
              $str = "${attribute}=${value}";
          } elsif ($operator eq $Conditions::NOT_EQUALS) {
              $str = "!(${attribute}=${value})";
          } elsif ($operator eq $Conditions::NOT_CONTAINS) {
              $str = "!(${attribute}=*${value}*)";
          } elsif ($operator eq $Conditions::CONTAINS) {
              $str = "${attribute}=*${value}*";
          } elsif ($operator eq $Conditions::STARTS) {
              $str = "${attribute}=${value}*";
          } elsif ($operator eq $Conditions::ENDS) {
              $str = "${attribute}=*${value}";
          } elsif ($operator eq $Conditions::HAS_BIT) {
              $str = "${attribute}:1.2.840.113556.1.4.803:=${value}";
          } elsif ($operator eq $Conditions::NOT_HAS_BIT) {
              $str = "!(${attribute}:1.2.840.113556.1.4.803:=${value})";
          }

          if ($str) {
              push(@ldap_conditions, $str);
          }
      }
      if (@ldap_conditions) {
          my $subexpressions = join('', map { "($_)" } @ldap_conditions);
          if (@ldap_conditions > 1) {
              $subexpressions = "(${logical_op}${subexpressions})";
          }
          $expression = "(&${expression}${subexpressions})";
      }
  }

  return ($expression, $basedn);
}

sub replaceVar {
    my ($name, $params) = @_;
    return escape_filter_value(exists $params->{$name} ? $params->{$name} : '');
}

sub update_template {
    my ($self, $template, $params) = @_;
    $template =~ s/\$\{([a-zA-Z0-9]+([._-][a-zA-Z0-9]+)*)\}/replaceVar($1, $params)/ge;
    return $template;
}

=head2 search based on a attribute

=cut

sub search_attributes_in_subclass {
    my ($self, $username) = @_;
    my $timer_stat_prefix = called() . "." .  $self->{'id'};
    my $timer = pf::StatsD::Timer->new({ 'stat' => "${timer_stat_prefix}",  level => 6});
    my ($connection, $LDAPServer, $LDAPServerPort ) = $self->_connect();
    if (!defined($connection)) {
      return $FALSE;
    }

    my $escaped = escape_filter_value($username);
    my $searchresult = $connection->search(
                  base => $self->{'basedn'},
                  filter => "($self->{'usernameattribute'}=$escaped)"
    );
    if ($searchresult->is_error()) {
      $logger->error("Unable to locate user '$username'");
      return $FALSE;
    }
    if ($searchresult->count == 0) {
      $logger->error("Unable to locate user '$username'");
      return $FALSE;
    }
    my $entry = $searchresult->entry();

    $logger->info("User: '$username' found in the directory");

    my $info = {};
    foreach my $attrs (keys %ATTRIBUTES_MAP){
        foreach my $attr (split('\|',$ATTRIBUTES_MAP{$attrs})) {
            if(defined($entry->get_value($attr))){
                $info->{$attrs} = $entry->get_value($attr);
            }
        }
    }
    return $info;
}

=head2 postMatchProcessing

Tear down any resources created in preMatchProcessing

=cut

sub postMatchProcessing {
    my ($self) = @_;
    my $cached_connection = $self->_cached_connection;
    if($cached_connection) {
        my ( $connection, $LDAPServer, $LDAPServerPort ) = @$cached_connection;
        $self->_cached_connection(undef);
    }
    $self->_search_memo(undef);
}

=head2 preMatchProcessing

Start a fresh search memo for the rules of this match() call

=cut

sub preMatchProcessing {
    my ($self) = @_;
    $self->_search_memo({});
}

=head2 _makefilter

Create the filter to search for the dn

=cut

sub _makefilter {
    my ($self,$username) = @_;
    # Escape once here so every caller is safe by construction and we never
    # interpolate an attacker-controlled username into an LDAP filter.
    my $escaped = escape_filter_value($username);
    my $append_search = defined($self->{'append_to_searchattributes'}) ? $self->{'append_to_searchattributes'} : '';
    $append_search =~ s/{username}/$escaped/gi;

    if (@{$self->{'searchattributes'} // []}) {
        my $search = join ("", map { "($_=$escaped)" } uniq($self->{'usernameattribute'}, @{$self->{'searchattributes'}}));
        return "(&(|$search)".$append_search.")";
    }

    if($append_search eq '') {
        return '(' . "$self->{'usernameattribute'}=$escaped" . ')';
    }

    return "(&($self->{'usernameattribute'}=$escaped)" . $append_search . ")";
}

sub lookupRole {
    my ($self, $rule, $role_info, $params, $extra, $entry, $attributes) = @_;
    if (ref($entry) eq '') {
        return undef;
    }
    foreach my $attr ( $entry->attributes ) {
        $$attributes->{"ldap_attribute"}->{$attr} = $entry->get_value( $attr, asref => 1) ;
    }
    if (ref($entry) && (my $action = firstval { $_->type eq $Actions::SET_ROLE_FROM_SOURCE } @{$rule->{actions} // []})) {
        return scalar $entry->get_value($action->value);
    }

    return undef;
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

__PACKAGE__->meta->make_immutable unless $ENV{"PF_SKIP_MAKE_IMMUTABLE"};

1;

# vim: set shiftwidth=4:
# vim: set expandtab:
# vim: set backspace=indent,eol,start:
