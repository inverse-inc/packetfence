package pf::fingerbank;

=head1 NAME

pf::fingerbank

=head1 DESCRIPTION

Methods to interact with Fingerbank librairy

=cut

use strict;
use warnings;

use JSON::MaybeXS;

use fingerbank::Model::DHCP_Fingerprint;
use fingerbank::Model::DHCP_Vendor;
use fingerbank::Model::MAC_Vendor;
use fingerbank::Query;
use fingerbank::FilePath;
use fingerbank::Model::Endpoint;
use fingerbank::Util;
use pf::cluster;
use pf::constants;
use pf::constants::fingerbank qw($RATE_LIMIT $RETRY_DELAY $MAX_RETRIES $RETRY_PERIOD);
use pf::api::queue;
use pf::error qw(is_success);
use pf::file_paths qw($network_behavior_policy_config_file);

use pf::node;
use pf::client;
use pf::error qw(is_error);
use pf::CHI;
use pf::log;
use pf::node qw(node_modify node_attributes);
use pf::dal::node;
use pf::StatsD::Timer;
use fingerbank::Config;
use fingerbank::Collector;
use pf::AtFork;
use DateTime;
use DateTime::Format::RFC3339;
use Date::Parse qw(str2time);
use pf::config qw(%Config);
use pf::util qw(isdisabled isenabled valid_mac);
use pf::locationlog qw(locationlog_view_open_mac);
use pf::factory::connector;

# Do not remove, even if its not explicitely used. When taking collector requests out of the cache, this must be imported.
use URI::http;

our @fingerbank_based_security_event_triggers = ('Device', 'DHCP_Fingerprint', 'DHCP_Vendor', 'MAC_Vendor');

our %ACTION_MAP = (
    "update-upstream-db" => sub {
        pf::fingerbank::_update_fingerbank_component("Upstream database", sub{
            my ($status, $status_msg) = fingerbank::DB::update_upstream();
            # The upstream SQLite file was replaced: the model and combination
            # ids cached in the fingerbank CHI namespace refer to the old
            # database, so clear them instead of serving them for up to 24h
            clear_cache() if fingerbank::Util::is_success($status);
            return ($status, $status_msg);
        });
    },
);

our %ACTION_MAP_CONDITION = (
    "update-upstream-db" => sub {
        return $TRUE;
    },
);

our %RECORD_RESULT_ATTR_MAP = (
    most_accurate_user_agent => "user_agent",
    hostname => "computername",
    map { $_ => $_ } qw(dhcp_fingerprint dhcp_vendor dhcp6_fingerprint dhcp6_enterprise),
);

use fingerbank::Config;
$fingerbank::Config::CACHE = cache();

# The configured (clustered) collector and its LWP client.
my $local_collector;
my $local_collector_ua;

# Collectors co-located with a pfconnector, keyed by connector id:
# { collector => ..., ua => ..., expires_at => ... }. A collector of undef records that the
# connector has no reachable dedicated collector, so the configured one is used.
my %connector_collectors;

# How long, in seconds, a connector's collector is trusted before it is resolved again.
# The pfconnector-server hands out the collectors' reverse ports in memory: a tunnel going
# down removes one and a pfconnector-server restart can give it to another connector.
our $CONNECTOR_COLLECTOR_TTL = 60;
my $api_client;

=head1 METHODS

=head2 process

=cut

sub process {
    my $timer = pf::StatsD::Timer->new();
    my ( $mac, $force, $overrides, %options ) = @_;
    my $logger = pf::log::get_logger;

    # pfqueue resets the log context before each task and nothing in the
    # DHCP->fingerbank chain repopulates it, so without this every fingerbank
    # log line from a queue task reads [mac:unknown]
    Log::Log4perl::MDC->put('mac', $mac) if defined $mac;

    unless(fingerbank::Config::is_api_key_configured()) {
        $logger->debug("Skipping Fingerbank processing because no API key is configured");
        return $FALSE;
    }

    # e.g. a portal request from an IP address without a known MAC address (pf::ip4log::ip2mac returns 0)
    unless(valid_mac($mac)) {
        $logger->debug("Skipping Fingerbank processing of an invalid MAC address '" . ($mac // 'undef') . "'");
        return $FALSE;
    }

    $force //= $FALSE;
    # A retry scheduled after a failed lookup runs even without new data from the collector
    if ($options{retry}) {
        $force = $TRUE;
        cache()->remove(_retry_pending_cache_key($mac));
    }
    
    my $node_before = node_attributes($mac);

    my $cache = cache();
    my $cache_key = "pf::fingerbank::process($mac)";

    my $process_timestamp = $cache->compute($cache_key, sub {
        $force = $TRUE;
        return DateTime->now(time_zone => "local");
    });

    # A node deleted then recreated after this MAC was last processed has no device type
    # and the collector may have no newer data: profile it again. A node that Fingerbank
    # can't classify keeps being processed only on new data.
    if (!$force && $node_before && !$node_before->{device_type} && $node_before->{detect_date}) {
        my $detected = str2time($node_before->{detect_date});
        if (defined($detected) && $detected > $process_timestamp->epoch) {
            $logger->debug("$mac has no device type and was detected after it was last processed, profiling it again");
            $force = $TRUE;
        }
    }

    # Querying for a resultset
    my $query_args = endpoint_attributes($mac);

    unless(defined($query_args)) {
        $logger->error("Unable to fetch query arguments for Fingerbank query. Aborting.");
        _retry_later($mac, $overrides, $options{retry});
        return $FALSE;
    }

    $query_args->{mac} = $mac;

    # Overlay attributes parsed directly from the live DHCP packet (passed in by
    # pf::dhcp::processor) over what the collector returned. The collector
    # aggregates endpoint data asynchronously and may not yet hold the option-12
    # hostname (or the latest fingerprint) that PF already parsed, so prefer the
    # in-hand values when recording the result below.
    if (ref($overrides) eq 'HASH') {
        for my $attr (keys %$overrides) {
            my $val = $overrides->{$attr};
            next unless defined($val) && length($val);
            $query_args->{$attr} = $val;
        }

        # Persist the freshly-parsed hostname right away, independent of whether
        # the Fingerbank query below runs (it can be skipped by the freshness
        # guard or fail upstream). This guarantees the machine name lands on the
        # first DHCP packet that carries it rather than waiting for a later
        # collector-backed re-process.
        my $hostname = $overrides->{hostname};
        if (defined($hostname) && length($hostname)
                && (!defined($node_before->{computername}) || $node_before->{computername} ne $hostname)) {
            pf::dal::node->update_items(
                -set   => { computername => $hostname },
                -where => { mac => $mac },
            );
        }
    }

    if(!$force && $query_args->{last_updated}->epoch <= $process_timestamp->epoch) {
        $logger->debug("No recent data found for $mac, will not trigger device profiling. Was last updated at $query_args->{last_updated} and last process timestamp is $process_timestamp");
        return $TRUE;
    }
    else {
        $cache->set($cache_key, DateTime->now(time_zone => "local"));
        my $query_success = $TRUE;

        # Rate limit the queries based on the query parameters: back-to-back
        # lookups carrying the same profiling attributes (RADIUS interim
        # updates, DHCP renews, ...) share the cached result for $RATE_LIMIT
        # seconds instead of each interrogating the collector. The cache lives
        # in the Redis-backed fingerbank namespace so the limit applies across
        # all processes (pfqueue workers, RADIUS, portal).
        my $query_cache_key = "fingerbank::_query-" . _query_cache_key($query_args);
        # Only a retry replaces the failed lookup kept by the rate limiting cache, the other callers
        # (RADIUS accounting, DHCP, portal) keep being served the cached result
        $cache->remove($query_cache_key) if $options{retry};
        my $query_result = $cache->compute_with_undef($query_cache_key, sub {
            return _query($query_args);
        }, {expires_in => $RATE_LIMIT});

        unless(defined($query_result)) {
            $logger->warn("Unable to perform a Fingerbank lookup for device with MAC address '$mac'");
            $query_success = $FALSE;
            _retry_later($mac, $overrides, $options{retry});
        }

        if($query_success) {
            # Processing the device class based on it's parents
            my ( $top_level_parent, $parents ) = _parse_parents($query_result);
            $query_result->{device_class} = find_device_class($top_level_parent, $query_result->{'device'}{'name'});

            if(!defined($query_result->{device_class})) {
                $logger->error("Issue figuring out device class.");
                $query_success = $FALSE;
            }
            $query_result->{parents} = $parents;

            record_result($mac, $query_args, $query_result);
            $cache->remove(_retry_cache_key($mac));
            $cache->remove(_retry_pending_cache_key($mac));
        }
    
        my $node_after = node_attributes($mac);

        check_device_class_change($node_before, $node_after);
        _trigger_new_dhcp_security_event($mac);
        return $query_success;
    }
}

=head2 _retry_cache_key

The cache key holding the number of retries done for a device

=cut

sub _retry_cache_key {
    my ($mac) = @_;
    return "pf::fingerbank::retry($mac)";
}

=head2 _retry_pending_cache_key

The cache key marking that a retry is queued for a device

=cut

sub _retry_pending_cache_key {
    my ($mac) = @_;
    return "pf::fingerbank::retry_pending($mac)";
}

=head2 _retry_later

After a failed lookup, process the device again later instead of waiting for
new data from the collector (which may never come for a device that sent a
single DHCP request)

At most $MAX_RETRIES retries are scheduled for a device: the count is kept for
an hour after giving up and is cleared by a successful lookup. A device has at
most one retry queued: the other failures in the meantime don't queue one, and
a failed retry queues the next one

=cut

sub _retry_later {
    my ($mac, $overrides, $from_retry) = @_;
    my $logger = pf::log::get_logger;
    my $cache = cache();

    # The lookups that fail while a retry is queued (DHCP, RADIUS accounting and the
    # portal within a few seconds, or calls served the cached failure) don't queue
    # another one: the queued retry schedules the next one if it fails too, so the
    # retries stay spread out
    my $pending_key = _retry_pending_cache_key($mac);
    if (!$from_retry && $cache->get($pending_key)) {
        $logger->debug("A Fingerbank retry is already queued for $mac");
        return;
    }

    my $retry_key = _retry_cache_key($mac);
    my $retries = $cache->get($retry_key) // 0;
    if ($retries >= $MAX_RETRIES) {
        if ($retries == $MAX_RETRIES) {
            $logger->warn("Fingerbank lookup for $mac failed after $MAX_RETRIES retries, not retrying for the next hour");
            $cache->set($retry_key, $retries + 1, {expires_in => $RETRY_PERIOD});
        }
        return;
    }
    $cache->set($retry_key, $retries + 1, {expires_in => $RETRY_PERIOD});
    # Expires a minute after the retry is due, in case the queued task is lost
    $cache->set($pending_key, 1, {expires_in => int($RETRY_DELAY / 1000) + 60});
    $logger->info("Will retry the Fingerbank lookup for $mac in " . ($RETRY_DELAY / 1000) . " seconds");
    eval {
        pf::api::queue->new(queue => 'general')->notify_delayed($RETRY_DELAY, 'fingerbank_process_retry', $mac, $overrides);
    };
    if ($@) {
        $logger->error("Error submitting the Fingerbank retry to the queue: $@");
        $cache->remove($pending_key);
    }
}

=head2 _refresh_collector_auth

Set the current Fingerbank API key as the C<Authorization> header on a collector request.

The built request is cached (see L</endpoint_attributes> and L</update_collector_endpoint_data>)
in the Redis-backed C<fingerbank> CHI namespace (24 hour default expiration), so the auth header
baked in by C<fingerbank::Collector::build_request> would otherwise become stale when the API key
is rotated, causing C<401 Unauthorized> from the collector until the cached request expires.
Refreshing the header at request time keeps it in sync with C<fingerbank.conf> (which
C<fingerbank::Config> reloads on file mtime change).

=cut

sub _refresh_collector_auth {
    my ($req) = @_;
    $req->header(Authorization => "Token ".fingerbank::Config::get_config('upstream', 'api_key'));
    return $req;
}

=head2 endpoint_attributes

Given a MAC address, collect all the latest known data profiling attributes.

Currently done via a call to the Fingerbank collector

=cut

=head2 _collector_for_mac

Given a MAC address, resolve the fingerbank collector that should be queried for it.

When the device is behind a pfconnector (determined from its open locationlog entry's
switch IP), this returns a collector pointing at the collector co-located with that
pfconnector so we only query the relevant collector instead of fanning out across all
of them. Otherwise (no open session, local device, tunnel down or any error) it falls
back to the configured/clustered collector.

Returns a list of ($collector, $collector_ua, $suffix), the suffix being "local" or the
connector id whose collector is returned.

=cut

sub _collector_for_mac {
    my ($mac) = @_;

    my $connector_id = _collector_suffix_for_mac($mac);
    return _local_collector() if $connector_id eq "local";

    my $entry = $connector_collectors{$connector_id};
    if (!$entry || $entry->{expires_at} <= time) {
        my $collector = _build_connector_collector($connector_id);
        $entry = $connector_collectors{$connector_id} = {
            collector  => $collector,
            ua         => ($collector ? $collector->get_lwp_client() : undef),
            expires_at => time + $CONNECTOR_COLLECTOR_TTL,
        };
    }

    # No dedicated collector for this connector (tunnel down, lookup failure): fall back to local
    return _local_collector() unless $entry->{collector};

    return ($entry->{collector}, $entry->{ua}, $connector_id);
}

=head2 _local_collector

The configured (clustered) collector, its LWP client and the "local" suffix.

=cut

sub _local_collector {
    $local_collector //= fingerbank::Collector->new_from_config;
    $local_collector_ua //= $local_collector->get_lwp_client();
    return ($local_collector, $local_collector_ua, "local");
}

=head2 _collector_request

Send a request for a MAC's endpoint data to the collector resolved for it. A dedicated
(per-connector) collector that fails is retried once on the configured collector; when
it could not be reached at all, the connector is marked as having no dedicated collector
for $CONNECTOR_COLLECTOR_TTL seconds so the following lookups go straight to the
configured collector instead of failing on it again.

Reads and writes go to the same collector: a collector only applies a PATCH to its own
copy of the endpoint, so writing elsewhere than where the data is read would leave the
written attributes invisible to the next read.

=cut

sub _collector_request {
    my ($name, $method, $mac, $content) = @_;

    my ($collector, $collector_ua, $suffix) = _collector_for_mac($mac);
    my $res = _send_collector_request($collector, $collector_ua, $name, $method, $mac, $content);
    return $res if ($res->is_success || $suffix eq "local");

    get_logger->warn("Dedicated fingerbank collector for connector '$suffix' failed for $mac (".$res->status_line."). Retrying on the configured collector.");
    if ($res->is_server_error) {
        $connector_collectors{$suffix} = { collector => undef, ua => undef, expires_at => time + $CONNECTOR_COLLECTOR_TTL };
    }

    ($collector, $collector_ua) = _local_collector();
    return _send_collector_request($collector, $collector_ua, $name, $method, $mac, $content);
}

=head2 _send_collector_request

Send a request to a given collector. The built HTTP::Request is cached keyed by the
collector's host and port, which it embeds, so it can never be replayed against
another collector.

=cut

sub _send_collector_request {
    my ($collector, $collector_ua, $name, $method, $mac, $content) = @_;

    my $target = $collector->host.":".$collector->port;
    my $req = cache()->compute("pf::fingerbank::${name}::request::${target}::$mac", sub {
        $collector->build_request($method, "/endpoint_data/$mac");
    });
    _refresh_collector_auth($req);
    $req->content($content) if defined $content;

    return $collector_ua->request($req);
}

=head2 _collector_suffix_for_mac

Determine the collector suffix ("local" or a connector id) for a MAC based on its open
locationlog entry and the connector that handles its switch IP.

=cut

sub _collector_suffix_for_mac {
    my ($mac) = @_;

    # Without a connector that has networks, every device is on the local connector:
    # don't pay for a locationlog lookup on every fingerprint.
    return "local" unless(eval { pf::factory::connector->has_remote_connectors });

    my $entry = eval { locationlog_view_open_mac($mac) };
    return "local" unless($entry);

    my $switch_ip = $entry->{switch_ip} || $entry->{switch};
    return "local" unless($switch_ip);

    my $connector = eval { pf::factory::connector->for_ip($switch_ip) };
    return "local" unless($connector && $connector->id && $connector->id ne "local_connector");

    return $connector->id;
}

=head2 _build_connector_collector

Build a fingerbank::Collector pointing at the collector co-located with the pfconnector
identified by the given connector id. Returns undef on any failure so the caller falls
back to the configured collector.

=cut

sub _build_connector_collector {
    my ($connector_id) = @_;
    my $logger = pf::log::get_logger;

    my $connector = eval { pf::factory::connector->new($connector_id) };
    unless($connector) {
        $logger->debug("Unable to instantiate connector '$connector_id' for fingerbank collector lookup: $@");
        return undef;
    }

    my $uri = eval { $connector->fingerbank_collector_endpoint };
    unless($uri) {
        $logger->debug("Unable to obtain a dedicated fingerbank collector endpoint for connector '$connector_id'. Falling back to the configured collector. ".($@ // ""));
        return undef;
    }

    my $host = $uri->host;
    $logger->debug("Using dedicated fingerbank collector $host:".$uri->port." for connector '$connector_id'");

    return fingerbank::Collector->new(
        cache     => $fingerbank::Config::CACHE,
        host      => $host,
        port      => $uri->port,
        use_https => ($uri->scheme eq 'https' ? 'enabled' : 'disabled'),
    );
}

sub endpoint_attributes {
    my ($mac) = @_;
    my $timer = pf::StatsD::Timer->new({level => 7});

    return undef unless(valid_mac($mac));

    my $res = _collector_request("endpoint_attributes", "GET", $mac);
    if ($res->is_success) {
        my $data = decode_json($res->decoded_content);
        # Change the last_updated into a DateTime
        my $f = DateTime::Format::RFC3339->new();
        $data->{last_updated} = $f->parse_datetime( $data->{last_updated} );
        return $data;
    }
    else {
        get_logger->error("Error while communicating with the Fingerbank collector. ".$res->status_line);
        return undef;
    }
}

=head2 record_result

Given a MAC address, the endpoint attributes (from the collector) and the Fingerbank result, record the necessary attributes in the database.

=cut

sub record_result {
    my ($mac, $attributes, $query_result) = @_;
    my $timer = pf::StatsD::Timer->new({level => 7});
    my %set = (
        'device_type'   => $query_result->{'device'}{'name'},
        'device_class'  => $query_result->{device_class},
        'device_version' => $query_result->{'version'},
        'device_score' => $query_result->{'score'},
        'device_manufacturer' => $query_result->{'manufacturer'}->{'name'} // "",
        map { $RECORD_RESULT_ATTR_MAP{$_} => $attributes->{$_} } grep { my $v = $attributes->{$_}; defined $v && length($v) } keys(%RECORD_RESULT_ATTR_MAP),
    );
    pf::dal::node->update_items(
        -set => \%set,
        -where => {
            mac => $mac,
        },
    );
}

=head2 update_collector_endpoint_data

Updates the endpoint data in the collector for a specific MAC address

=cut

sub update_collector_endpoint_data {
    my ($mac, $data) = @_;
    my $timer = pf::StatsD::Timer->new({level => 7});

    return undef unless(valid_mac($mac));

    my $res = _collector_request("update_collector_endpoint_data", "PATCH", $mac, encode_json($data));
    if ($res->is_success) {
        return decode_json($res->decoded_content);
    }
    else {
        get_logger->error("Error while communicating with the Fingerbank collector. ".$res->status_line);
        return undef;
    }
}

=head2 _query_cache_key

Build a cache key from the profiling-relevant query parameters (the ones
consumed by L<fingerbank::Query>) so that repeated lookups with identical
parameters can share a cached result. The remaining endpoint attributes
returned by the collector (counters, timestamps, ...) change with almost any
traffic and must not be part of the key.

=cut

sub _query_cache_key {
    my ($query_args) = @_;
    my %params = map { my $k = lc($_); ($k => $query_args->{$k}) } @fingerbank::Constant::QUERY_PARAMETERS;
    $params{mac} = $query_args->{mac};
    return JSON::MaybeXS->new->canonical->encode(\%params);
}

=head2 _query

=cut

sub _query {
    my $timer = pf::StatsD::Timer->new({level => 7});
    my ( $args ) = @_;
    my $logger = pf::log::get_logger;

    my $fingerbank = fingerbank::Query->new(cache => cache());
    return $fingerbank->match($args);
}

=head2 _trigger_security_events

=cut

sub _trigger_new_dhcp_security_event {
    my $timer = pf::StatsD::Timer->new({level => 7});
    my ( $mac ) = @_;
    my $logger = pf::log::get_logger;

    my $apiclient = pf::client::getClient;

    my $security_event_data = {
        'mac'   => $mac,
        'tid'   => 'new_dhcp_info',
        'type'  => 'internal',
    };

    $apiclient->notify('trigger_security_event', %$security_event_data);

    my $cache = pf::CHI->new( namespace => 'trigger_security_event' );

    $security_event_data = $cache->get($mac);

    if ($security_event_data) {
        $apiclient->notify('trigger_security_event', %$security_event_data);
        $cache->remove($mac);
    }
}

=head2 _parse_parents

Parsing the parents into an array of IDs to be able to trigger security_events based on them.

Also, looking at the top-level parent to determine the device class

=cut

sub _parse_parents {
    my ( $args ) = @_;
    my $timer = pf::StatsD::Timer->new({level => 7});
    my $logger = pf::log::get_logger;

    my $class;
    my @parents = ();

    # It is possible that a device doesn't have any parent. We need to handle that case first
    if ( !defined($args->{'device'}{'parents'}) || !@{ $args->{'device'}{'parents'} } ) {
        $class = $args->{'device'}{'name'};
        $logger->debug("Device doesn't have any parent. We use the device name '$class' as class.");
        return ( $class, \@parents );
    }

    foreach my $parent ( @{ $args->{'device'}{'parents'} } ) {
        push @parents, $parent->{'id'};
        next if $parent->{'parent_id'};
        $class = $parent->{'name'};
        $logger->debug("Device does have parent(s). Returning top-level parent name '$class' as class");
    }

    return ( $class, \@parents );
}

=head2 find_device_class

Given a device, find its device class

If the device is one of %fingerbank::Constant::DEVICE_CLASS_IDS, then that will be the device class.

Otherwise, the top level parent will be the device class

=cut

sub find_device_class {
    my ($top_level_parent, $device_name) = @_;
    my $timer = pf::StatsD::Timer->new({level => 7});

    my $logger = get_logger;

    # Check if we have a rate limit flag in cache
    my $rate_limit_key = "pf::fingerbank::rate_limited";
    my $is_rate_limited = cache()->get($rate_limit_key);

    # Use shorter cache time (1 hour) if rate limited, otherwise use default (24h)
    my $cache_options = $is_rate_limited ? { expires_in => '1h' } : {};

    my $result = cache()->compute("pf::fingerbank::find_device_class($top_level_parent,$device_name)", $cache_options, sub {
        my $timer = pf::StatsD::Timer->new({level => 7, stat => "pf::fingerbank::find_device_class::cache-compute"});
        foreach my $k (@fingerbank::Constant::DEVICE_CLASS_LOOKUP_ORDER) {
            my $other_device_id = $fingerbank::Constant::DEVICE_CLASS_IDS{$k};
            $logger->debug("Checking if device $device_name is a $other_device_id");
            my $is_a = fingerbank::Model::Device->is_a($device_name, $other_device_id);
            if(!defined($is_a)) {
                $logger->error("Didn't get a valid result when checking if $device_name is a $other_device_id. Setting reduced cache timeout (1h) to avoid API pressure.");
                # Set rate limit flag when API errors occur (including 429)
                # This reduces cache time from 24h to 1h for future queries
                cache()->set($rate_limit_key, 1, '1h');
                return undef;
            }
            elsif($is_a) {
                # Clear rate limit flag on successful API response
                if ($is_rate_limited) {
                    $logger->info("API responding normally again, clearing rate limit flag");
                    cache()->remove($rate_limit_key);
                }
                my $other_device_name = fingerbank::Model::Device->read($other_device_id)->name; 
                $logger->info("Device $device_name is a $other_device_name");
                return $other_device_name;
            }
        }
        # Clear rate limit flag on successful API response (even if no match found)
        if ($is_rate_limited) {
            $logger->info("API responding normally again, clearing rate limit flag");
            cache()->remove($rate_limit_key);
        }
        $logger->debug("Device $device_name is not part of any special OS class, taking top level parent $top_level_parent");
        return $top_level_parent;
    });
    return $result;
}

sub sync_configuration {
    pf::cluster::sync_files([$fingerbank::FilePath::CONF_FILE]);
}

sub sync_upstream_db {
    pf::cluster::sync_files([$fingerbank::FilePath::UPSTREAM_DB_FILE], async => $TRUE, no_total_timeout => $TRUE);
    clear_cache();
}

sub sync_nba_conf {
    pf::cluster::sync_files([$network_behavior_policy_config_file]);
}

sub clear_cache {
    pf::cluster::notify_each_server('chi_cache_clear', 'fingerbank');
}

=head2 mac_vendor_from_mac

=cut

sub mac_vendor_from_mac {
    my $timer = pf::StatsD::Timer->new({level => 8});
    my ($mac) = @_;
    my $mac_oui = $mac;
    $mac_oui =~ s/[:|\s|-]//g;          # Removing separators
    $mac_oui = lc($mac_oui);            # Lowercasing
    $mac_oui = substr($mac_oui, 0, 6);  # Only keep first 6 characters (OUI)
    my $trigger_query;
    $trigger_query->{'mac'} = $mac_oui;
    my ( $status, $result ) = "fingerbank::Model::MAC_Vendor"->find([$trigger_query, { columns => ['id'] }]);
    return undef if is_error($status);

    ( $status, $result ) = "fingerbank::Model::MAC_Vendor"->read($result->id);
    return $result;
}

=head2 _update_fingerbank_component

Update a Fingerbank component and validate that it succeeds

=cut

sub _update_fingerbank_component {
    my ($name, $sub) = @_;
    my $logger = get_logger;

    my ($status, $status_msg) = $sub->();

    if(fingerbank::Util::is_success($status)){
        $logger->info("Successfully updated $name");
    }
    else {
        my $msg = "Couldn't update $name, code : $status";
        $msg .= ", msg : $status_msg" if(defined($status_msg));
        $logger->error($msg);
    }
    return ($status, $status_msg);
}

sub cache {
    return pf::CHI->new( namespace => 'fingerbank' );
}

=head2 device_name_to_device_id

Find the device ID given its name
Also makes use of the cache

=cut

sub device_name_to_device_id {
    my ($device_name) = @_;
    my $timer = pf::StatsD::Timer->new({level => 7});

    my $id = cache()->compute_with_undef("device_name_to_device_id-$device_name", sub {
        my $timer = pf::StatsD::Timer->new({level => 7, stat => "pf::fingerbank::device_name_to_device_id::cache-compute"});
        my ($status, $fbdevice) = fingerbank::Model::Device->find([{name => $device_name}]);
        if(is_success($status)) {
            return $fbdevice->id;
        }
        else {
            return undef;
        }
    });
    return $id;
}

=head2 check_device_class_change

Check for a device class change and trigger any security_event if necessary

=cut

sub check_device_class_change {
    my ($node_before, $node_after) = @_;
    
    my $logger = pf::log::get_logger;

    my $allowed = device_class_transition_allowed($node_before->{device_class}, $node_before->{device_type}, $node_after->{device_class}, $node_after->{device_type});
    if(!defined($allowed)) {
        $logger->warn("Invalid result when checking for device class transition");
    }
    elsif(!$allowed) {
        $logger->info("Endpoint has changed device class, triggering internal::fingerbank_device_change");
        my $apiclient = pf::client::getClient;

        my %security_event_data = (
            'mac'   => $node_before->{mac},
            'tid'   => 'fingerbank_device_change',
            'type'  => 'internal',
            'notes' => "Previous device detected: ".$node_before->{device_class},
        );

        $apiclient->notify('trigger_security_event', %security_event_data);
    }
    else {
        my $before = $node_before->{device_class} // "Unknown";
        my $after = $node_after->{device_class} // "Unknown";
        $logger->debug("Endpoint has made a valid device class transition from $before to $after");
    }
}

=head2 device_class_transition_allowed

Checks if a device class transition is allowed according to the configuration

=cut

sub device_class_transition_allowed {
    my ($previous_device_class, $previous_device_type, $new_device_class, $new_device_type) = @_;

    my $config = $Config{fingerbank_device_change};

    my $logger = pf::log::get_logger;
    
    if(isdisabled($config->{enable})) {
        $logger->trace("Not checking Fingerbank device change because its disabled");
        return $TRUE;
    }

    # Check if going from nothing to something or the opposite
    if(!$previous_device_class || !$new_device_class) {
        $logger->info("One of the two device class is empty in the transition. Not evaluating it.");
        return $TRUE;
    }

    my $previous_device_class_id = device_name_to_device_id($previous_device_class);
    return undef unless(defined($previous_device_class_id));
    my $new_device_class_id = device_name_to_device_id($new_device_class);
    return undef unless(defined($new_device_class_id));

    if($previous_device_class_id eq $fingerbank::Constant::HARDWARE_MANUFACTURER_ID) {
        $logger->info("The device is going from Hardware Manufacturer to another device. Not evaluating it.");
        return $TRUE;
    }

    # Check for manual triggers
    foreach my $transition (@{$config->{triggers}}) {
        my $from = $transition->{from};
        my $to = $transition->{to};

        # Handle wildcard transitions
        if($from eq "*") {
            $from = $previous_device_class_id;
        }

        if($to eq "*") {
            $to = $new_device_class_id;
        }

        if($previous_device_class_id eq $from && $new_device_class_id eq $to) {
            $logger->info("Transition from $previous_device_class to $new_device_class is not allowed in configuration.");
            return $FALSE;
        }
    }
    
    # Check if device class change is enabled
    if(isdisabled($config->{trigger_on_device_class_change})) {
        $logger->trace("Not checking device class change because its disabled");
        return $TRUE;
    }

    # Check if both device classes are the same
    return $TRUE if($previous_device_class eq $new_device_class);

    ## Check if device is_a the previous device class 
    # Was disabled, shouldn't be necessary, but leaving this in place in the event we need to perform derivation analysis to reduce the amount of false positives
    # jsemaan@inverse.ca
    #my $is_a = fingerbank::Model::Device->is_a($new_device_type, $previous_device_class);
    #if(!defined($is_a)) {
    #    $logger->error("Didn't get a valid result when checking if $new_device_type is a $previous_device_class");
    #    return undef;
    #}
    #elsif($is_a) {
    #    $logger->debug("Device $new_device_type is a $previous_device_class");
    #    return $TRUE;
    #}

    ## Check if device is_a the previous device type 
    #$is_a = fingerbank::Model::Device->is_a($new_device_type, $previous_device_type);
    #if(!defined($is_a)) {
    #    $logger->error("Didn't get a valid result when checking if $new_device_type is a $previous_device_type");
    #    return undef;
    #}
    #elsif($is_a) {
    #    $logger->debug("Device $new_device_type is a $previous_device_type");
    #    return $TRUE;
    #}

    # Check if the transition is whitelisted
    foreach my $transition (@{$config->{device_class_whitelist}}) {
        my $from = $transition->{from};
        my $to = $transition->{to};

        # Handle wildcard transitions
        if($from eq "*") {
            $from = $previous_device_class_id;
        }

        if($to eq "*") {
            $to = $new_device_class_id;
        }

        if($previous_device_class_id eq $from && $new_device_class_id eq $to) {
            $logger->info("Transition from $previous_device_class to $new_device_class is allowed in configuration.");
            return $TRUE;
        }
    }

    # Check if the transition goes from a device class to another
    if($previous_device_class ne $new_device_class) {
        $logger->info("Detected device class transition from $previous_device_class to $new_device_class.");
        return $FALSE;
    }
}

sub get_hosts_ports {
    my ($mac) = @_;

    my $logger = get_logger;

    $api_client //= fingerbank::API->new_from_config;

    my $node = node_view($mac);
    my $device_type = $node->{device_type};

    unless(defined($device_type)) {
        $logger->error("Unable to compute hosts/ports for device because we don't have the Fingerbank device profiling information for it.");
        return;
    }

    my $device_id = device_name_to_device_id($device_type);

    if(!defined($device_id)) {
        $logger->error("Unable to find device ID for $mac. Unable to obtain hosts and ports it should communicate with through Fingerbank.");
        return;
    }

    my $rules = cache()->compute_with_undef("get_hosts_ports-$device_id", sub {
        return $api_client->device_outbound_communications($device_id);
    });
    
    return $rules;
}

=head2 update_device_communication_profiles

Fetch from the Fingerbank cloud the expected outbound communications
("host:port" entries, see fingerbank_dynamic_acl in pf::Switch) of the device
types that show up in the communications stored by pfflow
(network_communication), into device_communication_profile. The admin API marks
the communications that the profile of the device doesn't expect.

The cloud refuses this resource to accounts without the right permission: the
answer is then stored as the status of the device type, without entries.

Returns the number of device types fetched, undef without an API key

=cut

sub update_device_communication_profiles {
    my $logger = get_logger;
    unless (fingerbank::Config::is_api_key_configured()) {
        $logger->info("No Fingerbank API key: the device communication profiles are not fetched");
        return undef;
    }

    my ($status, $sth) = pf::dal->db_execute(
        "SELECT DISTINCT node.device_type FROM node JOIN ("
        . "SELECT src_mac AS mac FROM network_communication WHERE src_mac != '' "
        . "UNION SELECT dst_mac FROM network_communication WHERE dst_mac != '') AS c ON c.mac = node.mac "
        . "WHERE node.device_type IS NOT NULL AND node.device_type != ''"
    );
    if (is_error($status)) {
        $logger->error("Unable to read the device types of the stored communications");
        return 0;
    }
    my @device_types = map { $_->[0] } @{ $sth->fetchall_arrayref };
    $sth->finish;

    $api_client //= fingerbank::API->new_from_config;
    my $fetched = 0;
    for my $device_type (@device_types) {
        my $device_id = device_name_to_device_id($device_type);
        my ($result_status, $entries);
        if (!defined($device_id)) {
            $result_status = "unknown device type";
        } else {
            my ($code, $result) = @{ cache()->compute_with_undef("device_outbound_communications-$device_id", sub {
                return [ $api_client->device_outbound_communications($device_id) ];
            }, { expires_in => '6h' }) || [] };
            if (defined($code) && $code == 200 && ref($result) eq 'ARRAY') {
                $result_status = "ok";
                $entries = encode_json([ grep { defined && !ref } @$result ]);
            } else {
                my $message = ref($result) ? encode_json($result) : ($result // '');
                $result_status = substr("error " . ($code // '') . ": $message", 0, 255);
            }
        }
        my ($upsert_status) = pf::dal->db_execute(
            "INSERT INTO device_communication_profile (device_type, device_id, status, entries, fetched_at) VALUES (?, ?, ?, ?, NOW()) "
            . "ON DUPLICATE KEY UPDATE device_id = VALUES(device_id), status = VALUES(status), entries = VALUES(entries), fetched_at = VALUES(fetched_at)",
            $device_type, $device_id, $result_status, $entries,
        );
        if (is_error($upsert_status)) {
            $logger->error("Unable to store the communication profile of $device_type");
            next;
        }
        $logger->info("Communication profile of $device_type: $result_status");
        $fetched++;
    }
    return $fetched;
}

=head2 CLONE

Clear the cache in a thread environment

=cut

sub CLONE {
    $local_collector_ua = undef;
    $local_collector = undef;
    %connector_collectors = ();
    $api_client = undef;
}

pf::AtFork->add_to_child(\&CLONE);

=head1 AUTHOR

Inverse inc. <info@inverse.ca>

=head1 COPYRIGHT

Copyright (C) 2005-2026 Inverse inc.

=head1 LICENSE

This program is free software; you can redistribute it and::or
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
