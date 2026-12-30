#!/usr/bin/perl

=head1 NAME

gen-go-config-controller.pl - generate the Go port of a config API controller

=head1 SYNOPSIS

  gen-go-config-controller.pl [--out DIR] [--force] [--dry-run] Config::SSLCertificates
  gen-go-config-controller.pl --summary

=head1 DESCRIPTION

Generates the starting point of the Go port (go/configapi) of a
pf::UnifiedApi::Controller::Config controller, and a report of what could not
be ported automatically, for a developer or an agent to pick up.

It loads the Perl classes of the repository it is in (lib, html/pfappserver/lib)
and inspects the live objects: the controller, its config store, its forms and
their fields, and the OPTIONS meta Perl gives for each field. It needs a
PacketFence server: the CPAN modules of /usr/local/pf/lib_perl and pfconfig
(the forms build their options from it). Copy the repository on the server and
run it there, then copy the generated files back.

Written, under --out (go/configapi of the repository by default):

=over

=item <name>.go

the Resource: paths, store, schema (or the schemas of each type), hooks

=item <name>_test.go

the replay of the fixtures (replayScenarios)

=item testdata/<name>/scenarios.json

starting scenarios: reads, create, update, replace, delete, bulk actions

=item testdata/<name>/<import file>

the .defaults file of the store, when it has one

=item testdata/<name>/PORTING.md

the report: the next steps, and every Perl behaviour that was not ported, with
where it is and its source

=back

The existing files are kept unless --force. --dry-run prints the report and
writes nothing. --summary prints, for each config controller, how much would
be left to port by hand.

=cut

use strict;
use warnings;

use Cwd qw(abs_path);
use File::Basename qw(basename dirname);
use FindBin;

our $ROOT;
BEGIN { $ROOT = abs_path("$FindBin::Bin/../..") }
# the fingerbank library is a symlink of /usr/local/pf/lib, not in the repository
use lib "$ROOT/lib", "$ROOT/html/pfappserver/lib", "$ROOT/html/captive-portal/lib", '/usr/local/pf/lib_perl/lib/perl5', '/usr/local/fingerbank/lib';

use B ();
use Data::Dumper ();
use File::Copy qw(copy);
use File::Path qw(make_path);
use Getopt::Long;
use JSON::PP ();
use Scalar::Util qw(blessed reftype);
use mro;
# the API loads pf::api before the forms: some field types (DHCPAnswer)
# call pf::api::attributes::updateAllowedAsActions when they load
use pf::api ();

my %opt = (out => "$ROOT/go/configapi");
GetOptions(\%opt, 'out=s', 'force', 'dry-run', 'summary', 'help')
  or usage();
usage() if $opt{help} || (!$opt{summary} && @ARGV != 1);

my $JSON = JSON::PP->new->canonical->allow_nonref->allow_blessed->convert_blessed;
my $SCRIPT = 'addons/dev-helpers/gen-go-config-controller.pl';
my $PREFIX = '/api/v1/config';
my $TEST_ID = 'configapi_test';

# the field classes the Go Schema supports, by their exact class
my %KINDS = (
    'HTML::FormHandler::Field::Text'       => 'string',
    'pfappserver::Form::Field::Text'       => 'string',
    'HTML::FormHandler::Field::TextArea'   => 'string',
    'HTML::FormHandler::Field::Hidden'     => 'string',
    'HTML::FormHandler::Field::Integer'    => 'integer',
    'HTML::FormHandler::Field::PosInteger' => 'posinteger',
    # a PosInteger of 1 to 65535 (range_start, range_end)
    'pfappserver::Form::Field::Port'       => 'posinteger',
    'HTML::FormHandler::Field::Checkbox'   => 'checkbox',
    'pfappserver::Form::Field::Toggle'     => 'toggle',
    'pfappserver::Form::Field::Duration'   => 'duration',
    'pfappserver::Form::Field::MACAddress' => 'mac',
    'pfappserver::Form::Field::IPAddress'  => 'ip',
    'pfappserver::Form::Field::ObfuscatedText' => 'obfuscated',
    'HTML::FormHandler::Field::Select'     => 'select',
    # nested fields (schema_nested.go)
    'HTML::FormHandler::Field::Compound'   => 'compound',
    # the element of a Repeatable declared with its sub-fields (X.contains.y)
    'HTML::FormHandler::Field::Repeatable::Instance' => 'compound',
    'HTML::FormHandler::Field::Repeatable' => 'repeatable',
    # Repeatables with their own rendering only
    'pfappserver::Form::Field::DynamicList'  => 'repeatable',
    'pfappserver::Form::Field::DynamicTable' => 'repeatable',
    # the simple types (field_types.go)
    'pfappserver::Form::Field::IP6Address'  => 'ip6',
    'pfappserver::Form::Field::IPAddresses' => 'ips',
    'pfappserver::Form::Field::CIDR'        => 'cidr',
    'pfappserver::Form::Field::SwitchID'    => 'switchid',
    'pfappserver::Form::Field::Regex'       => 'regex',
    'pfappserver::Form::Field::RE2'         => 're2',
    'pfappserver::Form::Field::JSON'        => 'json',
    'pfappserver::Form::Field::IPAssigned'  => 'ipassigned',
    'pfappserver::Form::Field::PSKLength'   => 'psklength',
    'pfappserver::Form::Field::Path'        => 'path',
    'pfappserver::Form::Field::DatePicker'  => 'datepicker',
    'pfappserver::Form::Field::TimePicker'  => 'string',
    'pfappserver::Form::Field::Uneditable'  => 'string',
    'pfappserver::Form::Field::Password'    => 'string',
    'HTML::FormHandler::Field::Float'       => 'float',
    'HTML::FormHandler::Field::Email'       => 'email',
    'HTML::FormHandler::Field::Money'       => 'money',
    'HTML::FormHandler::Field::IntRange'    => 'intrange',
    'pfappserver::Form::Field::Country'     => 'country',
    'pfappserver::Form::Field::SelectSuggested' => 'select',
    'pfappserver::Form::Field::FingerbankSelect' => 'fingerbank',
    'pfappserver::Form::Field::PathUpload'  => 'upload',
    'HTML::FormHandler::Field::Nested'      => 'nested',
);

# the compound types of pfappserver (compound_types.go): their constructor,
# and what is left to port
my %COMPOUND_TYPES = (
    'pfappserver::Form::Field::UserPass'      => ['UserPassField(%s)'],
    'pfappserver::Form::Field::NameVal'       => ['NameValField(%s)'],
    'pfappserver::Form::Field::EnvVar'        => ['EnvVarField(%s)'],
    'pfappserver::Form::Field::ApiAction'     => ['ApiActionField(%s)'],
    'pfappserver::Form::Field::SwitchParam'   => ['SwitchParamField(%s)'],
    'pfappserver::Form::Field::DHCPAnswer'    => ['DHCPAnswerField(%s)'],
    'pfappserver::Form::Field::RadiusAnswer'  => ['RadiusAnswerField(%s)'],
    'pfappserver::Form::Field::PersonMapping' => ['PersonMappingField(%s)'],
    'pfappserver::Form::Field::DateTimePicker' => ['DateTimePickerField(%s)'],
    'pfappserver::Form::Field::ProfileFilter' => ['ProfileFilterField(%s, nil)',
        'the profile filter types switch, switch_port, node_role, time, advanced and uri are not checked: give their ProfileFilterValidator (pf::validation::profile_filters)'],
    'pfappserver::Form::Field::PortalModuleAction' => ['PortalModuleActionField(%s, nil)',
        'the options of the type are the actions of the module (for_module->available_actions, the roles of set_role): give them to PortalModuleActionField'],
    'pfappserver::Form::Field::FilterCondition' => ['FilterConditionField(%s, nil)',
        'the options of field are the options_field of the form: give them to FilterConditionField'],
    'pfappserver::Form::Field::PfdetectRegexRule' => ['PfdetectRegexRuleField(%s)'],
    'pfappserver::Form::Field::Trigger' => ['TriggerField(%s, nil, nil, nil)',
        'give the options of role (the roles), switch (%ConfigSwitchesList) and switch_group (%ConfigSwitchesGroup) to TriggerField'],
    # with the source type and the rule class
    'pfappserver::Form::Field::SourceRule' => ['SourceRuleField(%s, %s, %s, nil)',
        'give the roles to SourceRuleField (the set_role check); an LDAP source also has the ldap_attributes of pf.conf and its usernameattribute as attributes'],
);

# the Go models of the fingerbank::Model classes (fingerbank.go)
my %FINGERBANK_MODELS = (
    Device => 'FingerbankDevice', DHCP_Fingerprint => 'FingerbankDHCPFingerprint', DHCP6_Fingerprint => 'FingerbankDHCP6Fingerprint',
    DHCP6_Enterprise => 'FingerbankDHCP6Enterprise', DHCP_Vendor => 'FingerbankDHCPVendor', MAC_Vendor => 'FingerbankMACVendor',
    User_Agent => 'FingerbankUserAgent',
);

# the actions of the simple types without attributes
my %TYPE_ACTIONS = (
    regex      => 'RegexActions()',
    re2        => 'RE2Actions()',
    json       => 'JSONActions()',
    ipassigned => 'IPAssignedActions()',
    psklength  => 'PSKLengthActions()',
    datepicker => 'DatePickerActions()',
    email      => 'EmailActions()',
    money      => 'MoneyActions()',
);

# the simple types with an accept list
my %ACCEPT_ACTIONS = (
    ip6      => 'IP6AddressActions',
    ips      => 'IPAddressesActions',
    cidr     => 'CIDRActions',
    switchid => 'SwitchIDActions',
);

# the controller methods and the Go mechanism that replaces them
my %CONTROLLER_HOOKS = (
    item_shown               => 'Hooks.ItemShown',
    fields_to_mask           => 'Hooks.FieldsToMask (generated from its value)',
    can_delete               => 'Hooks.CanDelete',
    cleanupItemForGet        => 'Hooks.CleanupItemForGet',
    cleanupItemForCreate     => 'Hooks.CleanupItemForCreate',
    cleanupItemForValidate   => 'Hooks.CleanupItemForValidate',
    cleanupItemForReplace    => 'Hooks.CleanupItemForReplace',
    cleanupItemForUpdate     => 'Hooks.CleanupItemForUpdate',
    cleanupItemForBulkUpdate => 'Hooks.CleanupItemForBulkUpdate',
    pre_remove               => 'Hooks.PreRemove',
    post_create              => 'Hooks.PostCreate',
    post_update              => 'Hooks.PostUpdate',
    post_remove              => 'Hooks.PostRemove',
    form_parameters          => 'Hooks.SchemaFor (see maintenanceTaskHooks)',
    form                     => 'Hooks.SchemaFor',
    type_lookup              => 'Resource.Types (generated)',
);

# controller methods handled by the generation itself
my %CONTROLLER_DONE = (fields_to_mask => 1, type_lookup => 1);

# controller attributes read by the generation
my %CONTROLLER_ATTRIBUTES = map { $_ => 1 } qw(
  config_store_class form_class primary_key openapi_generator_class
  search_builder_class
);

my %STORE_HOOKS = (
    cleanupAfterRead    => 'configstore.Store.CleanupAfterRead',
    cleanupBeforeCommit => 'configstore.Store.CleanupBeforeCommit',
    canDelete           => 'Hooks.CanDelete',
);

# store methods read by the generation
my %STORE_DONE = map { $_ => 1 } qw(
  configFile importConfigFile pfconfigNamespace default_section
  _buildCachedConfig _fields_expanded
);

my %FORM_ROLES_IGNORED = map { $_ => 1 } qw(pfappserver::Base::Form::Role::Help);

if ($opt{summary}) {
    summary();
    exit 0;
}

my $controller = $ARGV[0];
$controller =~ s/^pf::UnifiedApi::Controller:://;
$controller = "Config::$controller" unless $controller =~ /^Config::/;
my $info = analyze($controller);
my $report = render_report($info);
if ($opt{'dry-run'}) {
    print $report;
    exit 0;
}

write_files($info, $report);
exit 0;

sub usage {
    print STDERR <<"EOT";
usage: $0 [--out DIR] [--force] [--dry-run] Config::<Controller>
       $0 --summary
EOT
    exit 2;
}

# routes are the config routes of lib/pf/UnifiedApi.pm, by controller
sub routes {
    my $src = slurp("$ROOT/lib/pf/UnifiedApi.pm");
    my %routes;
    while ($src =~ /setup_api_v1_std_config_routes\(\s*\$(\w+),\s*"(Config::[\w:]+)",\s*"([^"]+)",\s*"([^"]+)"(?:,\s*"([^"]+)")?/g) {
        my ($root, $ctrl, $collection, $item, $name) = ($1, $2, $3, $4, $5);
        my $pos = $-[0];
        my $start = rindex($src, "\nsub ", $pos);
        my $end = index($src, "\n}\n", $pos);
        my $body = substr($src, $start, $end - $start);
        my ($sub) = $body =~ /^\nsub\s+(\w+)/;
        # the routes under another route of the sub: my $radiusd_route = $root->any("/radiusd")
        my $prefix = '';
        my %parents;
        while ($body =~ /my\s+\$(\w+)\s*=\s*\$(\w+)->any\(\s*"([^"]+)"\s*\)/g) {
            $parents{$1} = [$2, $3];
        }

        my $var = $root;
        while ($var ne 'root' && $parents{$var}) {
            $prefix = $parents{$var}[1] . $prefix;
            $var = $parents{$var}[0];
        }

        my @extra;
        for my $line (split /\n/, $body) {
            next if $line =~ /my\s+\$(\w+)\s*=\s*\$\w+->any\(\s*"[^"]+"\s*\)/ && $parents{$1};
            push @extra, trim($line)
              if $line =~ /register_sub_action|->(?:any|get|post|put|patch|delete|options|under)\(/
              && $line !~ /setup_api_v1_std_config_routes/;
        }

        my $line_no = () = substr($src, 0, $pos) =~ /\n/g;
        $routes{$ctrl} = {
            collection => $collection,
            item       => $item,
            prefix     => $prefix,
            name       => $name,
            sub        => $sub,
            extra      => \@extra,
            line       => $line_no + 1,
        };
    }

    return \%routes;
}

sub summary {
    my $routes = routes();
    my @rows;
    for my $ctrl (sort keys %$routes) {
        my $info = eval { analyze($ctrl, $routes) };
        if (!$info) {
            my $err = $@ || 'unknown error';
            $err =~ s/\n.*//s;
            push @rows, [999, $ctrl, "analysis failed: $err"];
            next;
        }

        my @issues = grouped_issues($info);
        my %count;
        $count{ $_->{cat} }++ for @issues;
        my $fields = 0;
        $fields += @{ $_->{fields} } for values %{ $info->{schemas} };
        my $total = @issues;
        push @rows, [$total, $ctrl, sprintf("%3d issues: %s; %d types, %d fields", $total,
            join(', ', map { "$_ $count{$_}" } sort keys %count) || 'none',
            scalar(keys %{ $info->{schemas} }), $fields)];
    }

    printf "%-40s %s\n", $_->[1], $_->[2] for sort { $a->[0] <=> $b->[0] || $a->[1] cmp $b->[1] } @rows;
}

sub analyze {
    my ($ctrl, $routes) = @_;
    $routes ||= routes();
    my $route = $routes->{$ctrl} or die "$ctrl: no setup_api_v1_std_config_routes call in lib/pf/UnifiedApi.pm\n";
    my $class = "pf::UnifiedApi::Controller::$ctrl";
    load($class);
    my $c = $class->new;
    my (@issues, %info);
    my $issue = sub { push @issues, {@_} };
    (my $short = $ctrl) =~ s/^Config:://;
    $short =~ s/:://g;
    %info = (
        controller => $class,
        short      => $short,
        route      => $route,
        issues     => \@issues,
    );

    # paths
    my ($coll) = $route->{collection} =~ m{^/(\w+)$};
    my ($item, @params) = $route->{item} =~ m{^/(\w+)/#(\w+)$};
    if (!$coll || !$item) {
        $issue->(cat => 'route', what => "paths $route->{collection} and $route->{item}: not a /<things> and /<thing>/#<id> pair, the paths of the Resource must be written by hand", src => "lib/pf/UnifiedApi.pm:$route->{line}");
        ($coll) = $route->{collection} =~ m{(\w+)$};
        ($item) = $route->{item} =~ m{^/(\w+)};
    }

    $info{name} = $coll;
    $info{collection} = "$PREFIX$route->{prefix}/$coll";
    $info{item} = "$PREFIX$route->{prefix}/$item";
    $info{audit} = $route->{name};
    if (!defined $route->{name}) {
        $issue->(cat => 'route', what => "no route name in setup_api_v1_std_config_routes: Perl makes one with make_name_from_controller, set Resource.Name to the controller part of it", src => "lib/pf/UnifiedApi.pm:$route->{line}");
        $info{audit} = "api.v1.$ctrl";
    }

    ($info{resource_name} = $info{audit}) =~ s/^api\.v1\.Config\.//;
    for my $extra (@{ $route->{extra} }) {
        $issue->(cat => 'route', what => "extra route `$extra` (in $route->{sub}): not served by Go, it falls through to the Perl API; port it as a route of its own or leave it to Perl", src => "lib/pf/UnifiedApi.pm:$route->{line}");
    }

    # controller
    $info{subtype} = $class->isa('pf::UnifiedApi::Controller::Config::Subtype') ? 1 : 0;
    my @stop = qw(pf::UnifiedApi::Controller::Config::Subtype pf::UnifiedApi::Controller::Config);
    my ($subs, $attributes) = class_subs($class, @stop);
    for my $s (@$subs) {
        next if $CONTROLLER_DONE{ $s->{name} };
        my $go = $CONTROLLER_HOOKS{ $s->{name} } || 'nothing in Go yet: a new hook or a change of Resource';
        $issue->(cat => 'controller', what => "`$s->{name}` overridden in $s->{pkg}: port it to $go", src => $s->{src}, code => $s->{code});
    }

    for my $a (@$attributes) {
        next if $CONTROLLER_ATTRIBUTES{$a};
        my $v = eval { $c->$a };
        $issue->(cat => 'controller', what => "attribute `$a` (" . short_dump($v) . "): check what uses it");
    }

    my @mask = eval { $c->fields_to_mask };
    $info{mask} = [grep { defined } @mask];

    # store
    my $store_class = $c->config_store_class or die "$class: no config_store_class\n";
    load($store_class);
    my $store = $store_class->new;
    my %store = (class => $store_class);
    $store{file} = $store->configFile;
    $store{import} = eval { $store->importConfigFile };
    $store{default_section} = eval { $store->default_section };
    $store{namespace} = $store->pfconfigNamespace;
    $info{store} = \%store;
    ($subs) = class_subs($store_class, 'pf::ConfigStore');
    for my $s (@$subs) {
        next if $STORE_DONE{ $s->{name} };
        my $go = $STORE_HOOKS{ $s->{name} } || 'nothing in Go yet: a change of go/configstore';
        $issue->(cat => 'store', what => "`$s->{name}` overridden in $s->{pkg}: port it to $go", src => $s->{src}, code => $s->{code});
    }

    if (my $f = eval { [$store->_fields_expanded] }) {
        $issue->(cat => 'store', what => "_fields_expanded: " . join(', ', @$f) . ": the list fields of cleanupAfterRead/cleanupBeforeCommit (split_list, join_list, ...): expand_list and flatten_list are expandLists and flattenLists") if @$f;
    }

    for my $file (grep { defined && length } @store{qw(file import)}) {
        my ($const) = go_path($file);
        $issue->(cat => 'store', what => "no constant for $file in go/file_paths/paths.go: add one, the generated code uses the literal path")
          unless $const;
    }

    # forms
    my %schemas;
    my %form_classes;
    if ($info{subtype}) {
        my $lookup = $c->type_lookup;
        %form_classes = %$lookup;
        $issue->(cat => 'controller', what => 'type_lookup is empty: no type to generate') unless %form_classes;
    }
    else {
        $form_classes{''} = $c->form_class or die "$class: no form_class\n";
    }

    # the methods and attributes of the forms, once: the forms of the types
    # often share a base class
    my (%form_seen, %form_subs);
    for my $type (sort keys %form_classes) {
        my $form_class = $form_classes{$type};
        my $where = $type eq '' ? '' : "type `$type`: ";
        my $form = eval {
            load($form_class);
            my $params = $c->form_parameters($info{subtype} ? { type => $type } : undef);
            $form_class->new(@{ $params || [] }, user_roles => []);
        };
        if (!$form) {
            my $err = $@ || 'unknown error';
            $issue->(cat => 'form', what => "${where}cannot build $form_class: $err");
            next;
        }

        {
            push @{ $form_subs{ $_->{name} } }, $_ for grep { !$form_seen{"$_->{pkg}::$_->{name}"}++ } form_subs($form_class);

            for my $a (grep { !$form_seen{"attribute $_"}++ } form_attributes($form_class)) {
                $issue->(cat => 'form', what => "form attribute `$a` of $form_class (" . short_dump(eval { $form->$a }) . "): check what sets it (form_parameters) and uses it");
            }
        }

        my @fields;
        for my $f ($form->fields) {
            push @fields, analyze_field($c, $form, $f, $where, $issue);
        }

        $schemas{$type} = { form_class => $form_class, fields => \@fields };
    }

    # a method defined in several forms (one per type) is one item
    for my $name (sort keys %form_subs) {
        my @subs = @{ $form_subs{$name} };
        # default_type gives the field its type name: generated as its Default
        next if $name eq 'default_type'
          && !grep { !defined $_->{default} } grep { $_->{name} eq 'type' } map { @{ $_->{fields} } } values %schemas;
        my $go = $name eq 'validate' ? 'Schema.CrossValidate'
          : $name =~ /^validate_/ ? 'the Actions of the field'
          : $name =~ /^default_/ ? 'Field.Defaulted and Hooks.SchemaFor'
          : $name =~ /^options_/ ? 'the Options function of its Select field'
          : 'nothing in Go yet';
        my $in = @subs == 1 ? $subs[0]{pkg} : scalar(@subs) . " forms (" . join(', ', map { $_->{pkg} } @subs) . "), the first one shown";
        $issue->(cat => 'form', what => "`$name` of $in: port it to $go", src => $subs[0]{src}, code => $subs[0]{code});
    }

    $info{schemas} = \%schemas;

    # the encrypted fields are masked in the audit log too, Perl only masks
    # the fields of fields_to_mask
    my %mask = map { $_ => 1 } @{ $info{mask} };
    my @secrets = sort grep { !$mask{$_}++ } map { $_->{name} } grep { $_->{obfuscated} } map { @{ $_->{fields} } } values %schemas;
    if (@secrets) {
        push @{ $info{mask} }, @secrets;
        $issue->(cat => 'controller', what => "the ObfuscatedText fields " . join(', ', map { "`$_`" } @secrets)
          . " are masked in the audit log by the generated FieldsToMask, Perl logs them in clear: say so in NEWS");
    }

    return \%info;
}

sub analyze_field {
    my ($c, $form, $f, $where, $issue) = @_;
    my $name = $f->name;
    my $fclass = field_class($f);
    my $kind = $KINDS{$fclass};
    my $at = "${where}field `$name`";
    my %gf = (name => $name, class => $fclass);
    my $perl = eval { normalize_json($c->field_meta($f, {}, undef)) };
    if (!$perl) {
        $issue->(cat => 'field', what => "$at: Perl field_meta died: " . ($@ || 'unknown error'));
        $perl = {};
    }

    # without defaults, the placeholder is the static one of the field
    # (element_attr, defaults tag), a password field has its own
    my $placeholder = delete $perl->{placeholder};
    if (defined $placeholder && !ref $placeholder && ($f->type_attr // '') ne 'password') {
        $gf{placeholder} = $placeholder;
    }

    $gf{type} = $perl->{type} // 'string';
    $gf{required} = $f->required ? 1 : 0;
    my $default_label = ucfirst(join(' ', split /_/, $name));
    $gf{label} = $f->label if defined $f->label && $f->label ne $default_label && $f->label ne '';
    if (my $msg = eval { $f->_has_field_message('required') && $f->_get_field_message('required') }) {
        $gf{required_message} = $msg;
    }

    # a Repeatable of RadiusAttribute is a RadiusAttributesField
    if ($fclass eq 'HTML::FormHandler::Field::Repeatable'
        && (eval { field_class($f->contains) } // '') eq 'pfappserver::Form::Field::RadiusAttribute') {
        $kind = 'radius_attributes';
    }

    $kind = 'string' if $fclass eq 'pfappserver::Form::Field::Text';
    $kind = 'compound_type' if $COMPOUND_TYPES{$fclass};

    if (!$kind) {
        $gf{unsupported} = 1;
        my $extra = '';
        if ($f->can('options')) {
            my @o = eval { @{ $f->options } };
            $extra .= sprintf(' %d options', scalar @o);
            $extra .= ' from options_method' if eval { $f->has_options_method };
            $extra .= ', multiple' if eval { $f->multiple };
        }

        if ($f->can('fields') && eval { scalar $f->fields }) {
            $extra .= ' sub-fields: ' . join(', ', map { $_->name . ' (' . field_class($_) . ')' } $f->fields);
        }

        $issue->(cat => 'field', what => "$at: $fclass is not supported by the Go Schema$extra; generated as a plain $gf{type} field", src => class_src($fclass));
    }
    elsif ($kind eq 'integer') {
        @gf{qw(integer actions)} = (1, 'IntegerActions()');
    }
    elsif ($kind eq 'posinteger') {
        @gf{qw(integer actions min_value)} = (1, 'PosIntegerActions()', 0);
    }
    elsif ($kind eq 'checkbox') {
        $gf{checkbox} = 1;
        my $without = $f->input_without_param;
        if (!defined $without || ref $without) {
            $issue->(cat => 'field', what => "$at: Checkbox input_without_param is " . short_dump($without) . ', Go writes "0" when the field is missing');
        }
        elsif ($without ne '0') {
            $gf{input_without_param} = $without;
        }
    }
    elsif ($kind eq 'toggle') {
        my $on = $f->checkbox_value;
        # a number (checkbox_value => 1), before anything stringifies it
        my $flags = B::svref_2object(\$on)->FLAGS;
        my $numeric = ($flags & (B::SVp_IOK | B::SVp_NOK)) && !($flags & B::SVp_POK) ? 1 : 0;
        $gf{toggle} = [$on, $f->unchecked_value, $numeric];
    }
    elsif ($kind eq 'duration') {
        @gf{qw(duration constructor)} = (1, 'DurationField(' . go_str($name) . ')');
        $gf{constructor} .= '.With(DurationTimeOnly)' if $f->with_time_only;
        $issue->(cat => 'field', what => "$at: Duration with_operator is not supported in Go") if $f->with_operator;
    }
    elsif ($kind eq 'obfuscated') {
        $gf{obfuscated} = 1;
    }
    elsif ($kind eq 'radius_attributes') {
        @gf{qw(radius_attributes constructor)} = (1, 'RadiusAttributesField(' . go_str($name) . ')');
        $issue->(cat => 'store', what => "$at: a list of RADIUS attributes: the store must list its value (cleanupAfterRead), listifyRadiusAttributes (radius_attributes.go)");
    }
    elsif ($kind eq 'select') {
        my @options = eval { $f->_load_options; @{ $f->options || [] } };
        $gf{multiple} = 1 if $f->multiple;
        $gf{suggested} = 1 if $fclass eq 'pfappserver::Form::Field::SelectSuggested';
        $gf{no_option_validation} = 1 if !$gf{suggested} && $f->no_option_validation;
        if (grep { exists $_->{group} || exists $_->{options} } @options) {
            $gf{unsupported} = 1;
            $issue->(cat => 'field', what => "$at: a Select with option groups is not supported by the Go Schema; generated as a plain $gf{type} field");
        }
        elsif (eval { $f->has_options_method }) {
            # the options are computed: a stub to port
            $gf{options_func} = 1;
            $issue->(cat => 'field', what => "$at: its options are computed (options_method, see the options_ method of the form): port them to the generated options function, it returns no option");
        }
        else {
            $gf{options} = [map { [$_->{value} // '', $_->{label} // ''] } @options];
            $issue->(cat => 'field', what => "$at: an option has no label, Go gives it an empty text") if grep { !defined $_->{label} } @options;
        }

        $issue->(cat => 'field', what => "$at: allow_custom is not supported in Go") if $f->get_tag('allow_custom');
    }
    elsif ($kind eq 'mac') {
        $gf{actions} = 'MACAddressActions()';
    }
    elsif ($kind eq 'compound_type') {
        # the element of a Repeatable has no name
        my $element = $name =~ /_temp$/ && eval { $f->parent->isa('HTML::FormHandler::Field::Repeatable') };
        my ($ctor, $todo) = @{ $COMPOUND_TYPES{$fclass} };
        my @args = ($element ? '""' : go_str($name));
        if ($fclass eq 'pfappserver::Form::Field::SourceRule') {
            push @args, go_str(eval { $form->source_type } // ''), go_str($f->rule_class // '');
        }

        @gf{qw(nested constructor)} = (1, sprintf($ctor, @args));
        $issue->(cat => 'field', what => "$at: $todo") if $todo;
    }
    elsif ($kind eq 'fingerbank') {
        my ($model) = ($f->fingerbank_model // '') =~ /::(\w+)$/;
        my $go = $FINGERBANK_MODELS{$model // ''};
        if ($go) {
            $gf{constructor} = sprintf('FingerbankSelectField(%s, %s, %s, %s)', go_str($name), $go, ($f->multiple ? 'true' : 'false'), ($f->no_options ? 'true' : 'false'));
        }
        else {
            $gf{unsupported} = 1;
            $issue->(cat => 'field', what => "$at: the fingerbank model " . ($f->fingerbank_model // 'undef') . " has no Go FingerbankModel (fingerbank.go)");
        }
    }
    elsif ($kind eq 'upload') {
        $gf{upload} = [$f->upload_namespace, $f->config_prefix];
    }
    elsif ($kind eq 'nested') {
        $gf{nested_text} = 1;
    }
    elsif ($kind eq 'compound') {
        # its sub-fields, checked as the fields of the form
        $gf{nested} = 1;
        $gf{fields} = [map { analyze_field($c, $form, $_, "$at > ", $issue) } grep { !$_->inactive } $f->fields];
    }
    elsif ($kind eq 'repeatable') {
        # its element, as field_meta_array_items gives it
        $gf{nested} = 1;
        my $element = eval { $f->init_state; $f->clone_element($name . '_temp') };
        if ($element) {
            $gf{contains} = analyze_field($c, $form, $element, "$at > element: ", $issue);
        }
        else {
            $issue->(cat => 'field', what => "$at: cannot build the element of the Repeatable: " . ($@ || 'unknown error'));
        }
    }
    elsif ($ACCEPT_ACTIONS{$kind}) {
        my @accept = @{ (eval { $f->accept }) || [] };
        $gf{actions} = "$ACCEPT_ACTIONS{$kind}(" . join(', ', map { go_str($_) } @accept) . ')';
    }
    elsif ($TYPE_ACTIONS{$kind}) {
        $gf{actions} = $TYPE_ACTIONS{$kind};
        $issue->(cat => 'field', what => "$at: email_valid_params or preserve_case are not supported in Go")
          if $kind eq 'email' && (eval { $f->email_valid_params } || eval { $f->preserve_case });
        $issue->(cat => 'field', what => "$at: a currency_symbol other than \$ or allow_commas are not supported in Go")
          if $kind eq 'money' && ((eval { $f->currency_symbol } // '$') ne '$' || eval { $f->allow_commas });
    }
    elsif ($kind eq 'path') {
        $gf{actions} = 'PathActions(' . go_str(eval { $f->file_type } // '') . ')';
        # in the create and update responses (additional_create_out)
        $gf{path} = 1 unless eval { $f->noupdate };
    }
    elsif ($kind eq 'float') {
        $gf{actions} = sprintf('FloatActions(%d, %d)', eval { $f->size } // 0, eval { $f->precision } // 0);
        $issue->(cat => 'field', what => "$at: a decimal_symbol other than '.' is not supported in Go")
          if (eval { $f->decimal_symbol } // '.') ne '.' || (eval { $f->decimal_symbol_for_db } // '.') ne '.';
    }
    elsif ($kind eq 'intrange') {
        $gf{constructor} = sprintf('IntRangeField(%s, %d, %d)', go_str($name), $f->range_start, $f->range_end);
        $gf{intrange} = 1;
        $issue->(cat => 'field', what => "$at: an IntRange label_format other than %d is not supported in Go")
          if (eval { $f->label_format } // '%d') ne '%d';
    }
    elsif ($kind eq 'country') {
        $gf{options_func} = 'CountryOptions';
        $gf{named_options} = 1;
    }
    elsif ($kind eq 'ip') {
        my @accept = @{ $f->accept || [] };
        $gf{actions} = 'IPAddressActions(' . join(', ', map { go_str($_) } @accept) . ')';
    }

    # range_start and range_end (test_ranges), not checked on a Select
    if (!$f->can('options') && !$gf{constructor}) {
        for my $r (qw(range_start range_end)) {
            my $v = eval { $f->$r };
            $gf{$r} = $v if defined $v;
        }
    }

    if (!$gf{obfuscated} && eval { $f->type_attr eq 'password' }) {
        # field_placeholder of a password field
        $gf{placeholder} = '**************';
    }

    $gf{pattern} = $perl->{pattern} if ref $perl->{pattern} eq 'HASH';
    my $default_method = $f->can('has_default_method') && $f->has_default_method
      ? eval { B::svref_2object($f->default_method)->GV->NAME } // '__ANON__' : '';
    # HTML::FormHandler wraps the default_<field> method of the form
    $default_method = 'default_' . $f->name
      if $default_method eq '__ANON__' && eval { $f->form->can('default_' . $f->name) };
    if ($default_method eq 'default_type' && defined(my $type = eval { $f->get_default_value })) {
        # the default_type of a typed form: the name of its type
        @gf{qw(defaulted default)} = (1, "$type");
    }
    elsif ($default_method) {
        $gf{defaulted} = 1;
        $issue->(cat => 'field', what => "$at: default_method: Go needs Field.Defaulted and a Hooks.SchemaFor that sets the defaults (Schema.WithDefaults), see maintenanceTaskHooks");
    }
    elsif (defined(my $d = $f->default)) {
        if (ref $d eq 'HASH' && $gf{duration} && defined $d->{interval} && defined $d->{unit}) {
            # the static default of a Duration: stored as <interval><unit>,
            # the OPTIONS default is the hash as is
            @gf{qw(defaulted default)} = (1, "$d->{interval}$d->{unit}");
            $gf{static_default} = 'map[string]any{' . join(', ', map { go_str($_) . ': ' . ($d->{$_} =~ /^\d+$/ ? $d->{$_} : go_str($d->{$_})) } sort keys %$d) . '}';
        }
        elsif (ref $d) {
            $issue->(cat => 'field', what => "$at: static default " . short_dump($d) . " is not a string: set it by hand");
        }
        else {
            # a Perl number (default => 514) is a number in the OPTIONS:
            # checked before the stringification sets its string flag
            my $flags = B::svref_2object(\$d)->FLAGS;
            $gf{default_number} = 1 if ($flags & (B::SVf_IOK | B::SVf_NOK)) && !($flags & B::SVf_POK);
            @gf{qw(defaulted default)} = (1, "$d");
            $issue->(cat => 'field', what => "$at: static default " . go_str("$d") . " generated as Defaulted/Default: check the GET and OPTIONS against Perl");
        }
    }

    if ($f->inactive) {
        $gf{inactive} = 1;
        $issue->(cat => 'field', what => "$at: inactive: generated as FormatOnly, check whether Perl activates it (form_process_parameters_for_cleanup) or drops it");
    }

    # an empty upload keeps the stored file: the Go Upload does the same
    $issue->(cat => 'field', what => "$at: noupdate is not supported in Go") if $kind ne 'upload' && eval { $f->noupdate };
    $issue->(cat => 'field', what => "$at: required_when " . short_dump($f->required_when) . ": port it to Field.RequiredWhen (the OPTIONS of static values are not supported in Go)")
      if eval { $f->has_required_when };
    # HTML::FormHandler::Field builds a validate_method calling the
    # validate_<field> method of the form: only a method given to the field is
    # reported
    if (ref $f->{validate_method} eq 'CODE' && B::svref_2object($f->{validate_method})->STASH->NAME ne 'HTML::FormHandler::Field') {
        $issue->(cat => 'field', what => "$at: validate_method: port it to the Actions of the field", code => dump_code($f->{validate_method}));
    }

    # the validate_<field> methods of the form are reported with its methods
    my @apply = field_actions($f);
    # the actions of the class: built with the required attributes of the field
    my %required = map { my $a = $_->name; ($a => $f->$a) } grep { $_->is_required && $_->name ne 'name' } eval { $fclass->meta->get_all_attributes };
    my $base = eval { scalar(field_actions($fclass->new(name => $name, %required))) } // 0;
    # pfappserver::Base::Form::id_validator: IDValidatorActions
    if (@apply == $base + 1 && !$gf{actions} && ref $apply[-1] eq 'HASH' && ($apply[-1]{message} // '') =~ /^The (.+) is invalid\. The \1 can only contain alphanumeric characters, dashes, period and underscores\.$/) {
        $gf{actions} = 'IDValidatorActions(' . go_str($1) . ')';
        pop @apply;
    }
    if (@apply > $base) {
        $issue->(cat => 'field', what => "$at: " . (@apply - $base) . " custom apply action(s): port them to the Actions of the field", code => dump_code([@apply[$base .. $#apply]]));
    }

    # the OPTIONS meta of the generated field against the Perl one, Perl
    # leaves the inactive fields out of the OPTIONS
    my $go = go_meta(\%gf);
    for my $k ($gf{inactive} ? () : sort keys %{ { %$perl, %$go } }) {
        next if $gf{duration} && ($k eq 'properties' || $k eq 'default');
        # the sub-fields and the element are checked on their own
        next if ($gf{nested} || $gf{radius_attributes}) && ($k eq 'properties' || $k eq 'item');
        # checked by TestFieldTypesGolden
        next if ($gf{named_options} || $gf{intrange}) && ($k eq 'allowed' || $k eq 'allow_custom' || $k eq 'min_value' || $k eq 'max_value');
        next if $gf{defaulted} && !defined $gf{default} && $k eq 'default';
        next if $gf{options_func} && ($k eq 'allowed' || $k eq 'allow_custom' || ($gf{multiple} && $k eq 'item'));
        my ($p, $g) = map { $JSON->encode($_) } $perl->{$k}, $go->{$k};
        next if $p eq $g;
        $issue->(cat => 'meta', what => "$at: OPTIONS `$k` is $p in Perl, $g with the generated field");
    }

    $gf{perl_meta} = $perl;
    return \%gf;
}

# field_actions are the apply actions of a field (its actions attribute)
sub field_actions {
    my ($f) = @_;
    for my $m (qw(actions apply)) {
        return @{ $f->$m || [] } if $f->can($m);
    }

    return;
}

# go_meta is the OPTIONS meta Schema.Meta gives for a generated field
sub go_meta {
    my ($gf) = @_;
    return {} if $gf->{inactive};
    my %m = (
        type     => $gf->{type},
        required => $gf->{required} ? JSON::PP::true : JSON::PP::false,
        default  => undef,
        implied  => undef,
    );
    if ($gf->{defaulted} && defined $gf->{default}) {
        $m{default} = $gf->{toggle} ? ($gf->{default} =~ /^\s*(?:y|yes|true|enabled?|1)\s*$/i ? $gf->{toggle}[0] : $gf->{toggle}[1]) : $gf->{default};
        $m{default} += 0 if $gf->{default_number};
    }
    elsif ($gf->{toggle} && $gf->{defaulted}) {
        $m{default} = $gf->{toggle}[1];
    }

    $m{min_value} = $gf->{min_value} if defined $gf->{min_value};
    if ($gf->{integer}) {
        # field_integer_meta: the range of the field
        $m{min_value} = $gf->{range_start} if defined $gf->{range_start};
        $m{max_value} = $gf->{range_end} if defined $gf->{range_end};
    }
    $m{pattern} = $gf->{pattern} if $gf->{pattern};
    if ($gf->{toggle}) {
        $m{allowed} = [map { { text => $_, value => $_ } } @{ $gf->{toggle} }];
        $m{allow_custom} = JSON::PP::false;
    }

    if ($gf->{options} || $gf->{options_func}) {
        my @allowed = map { { text => $_->[1], value => $_->[0] } } grep { !($gf->{required} && $_->[0] eq '') } @{ $gf->{options} || [] };
        if ($gf->{multiple}) {
            $m{type} = 'array';
            $m{default} = [];
            $m{item} = {
                type => 'string', required => JSON::PP::false, default => undef, implied => undef, placeholder => undef,
                allowed => \@allowed, allow_custom => JSON::PP::false,
            };
        }
        elsif ($gf->{options}) {
            $m{allowed} = \@allowed;
            $m{allow_custom} = JSON::PP::false;
        }
    }

    $m{type} = 'object' if $gf->{duration} || $gf->{fields};
    if ($gf->{radius_attributes} || $gf->{contains}) {
        $m{type} = 'array';
        $m{default} = [];
    }

    $m{type} = 'integer' if $gf->{intrange};
    if ($gf->{upload}) {
        $m{type} = 'file';
        $m{accept} = { default => '*/*', type => 'String' };
    }

    return normalize_json(\%m);
}

# class_subs gives the methods a class defines over the stop classes, with
# their source, and the names of its attributes (accessors of Mojo::Base, Moo)
sub class_subs {
    my ($class, @stop) = @_;
    my %stop = map { $_ => 1 } @stop;
    my (@subs, %attributes, %seen);
    for my $pkg (@{ mro::get_linear_isa($class) }) {
        last if $stop{$pkg};
        no strict 'refs';
        for my $name (sort keys %{"${pkg}::"}) {
            next if $seen{$name};
            my $code = *{"${pkg}::$name"}{CODE} or next;
            my $cv = B::svref_2object($code);
            next unless $cv->can('GV') && $cv->GV->can('STASH');
            my $origin = $cv->GV->STASH->NAME;
            my $file = $cv->FILE // '';
            if ($origin eq $pkg) {
                if ($file ne module_file($pkg)) {
                    # the accessors Mojo::Base (has) and Moo generate, not
                    # the imported functions and constants
                    $attributes{$name} = 1 if $file =~ m{Mojo/(?:Base|Util)\.pm$|^\(eval}
                      && $name !~ /^(?:meta|BUILD|DEMOLISH|new|does|DOES|after|before|around|has|with|extends)$/;
                    next;
                }
            }
            elsif (!is_role($origin) || $file ne module_file($origin)) {
                next;
            }

            next if $name =~ /^(?:BEGIN|END|import|unimport|__ANON__)$/;
            $seen{$name} = 1;
            push @subs, sub_info($code, $name, $origin);
        }
    }

    return (\@subs, [sort keys %attributes]);
}

# form_subs gives the methods of a Moose form class over pfappserver::Base::Form
sub form_subs {
    my ($class) = @_;
    my @subs;
    my %seen;
    for my $pkg (@{ mro::get_linear_isa($class) }) {
        last if $pkg eq 'pfappserver::Base::Form' || $pkg eq 'HTML::FormHandler';
        my $meta = eval { $pkg->meta } or next;
        for my $m (map { $meta->get_method($_) } sort $meta->get_method_list) {
            next if !$m || $seen{ $m->name }++;
            next if $m->isa('Class::MOP::Method::Accessor') || $m->isa('Class::MOP::Method::Meta')
              || $m->isa('Moose::Meta::Method::Delegation') || $m->isa('Class::MOP::Method::Wrapped');
            my $origin = $m->original_package_name;
            next if $FORM_ROLES_IGNORED{$origin};
            # the help texts of the admin UI
            next if $m->name =~ /_help_text$/;
            my $file = B::svref_2object($m->body)->FILE // '';
            next unless $file eq module_file($origin);
            push @subs, sub_info($m->body, $m->name, $origin);
        }
    }

    return @subs;
}

sub form_attributes {
    my ($class) = @_;
    my @attributes;
    for my $pkg (@{ mro::get_linear_isa($class) }) {
        last if $pkg eq 'pfappserver::Base::Form' || $pkg eq 'HTML::FormHandler';
        my $meta = eval { $pkg->meta } or next;
        push @attributes, grep { !/^(?:field_list|help)$/ } $meta->get_attribute_list;
    }

    return @attributes;
}

sub sub_info {
    my ($code, $name, $pkg) = @_;
    my $cv = B::svref_2object($code);
    my $file = $cv->FILE;
    my $line = eval { $cv->START->line } || 0;
    my ($start, $excerpt) = excerpt($file, $line, $name);
    return { name => $name, pkg => $pkg, src => rel($file) . ":$start", code => $excerpt };
}

# excerpt is the source of a named sub around a line: from its `sub` line to
# its closing brace in the first column
sub excerpt {
    my ($file, $line, $name) = @_;
    my @lines = eval { split /\n/, slurp($file) } or return ($line, undef);
    my $start = $line ? $line - 1 : 0;
    my $found;
    for my $i (reverse(($start > 40 ? $start - 40 : 0) .. ($start < @lines ? $start : $#lines))) {
        if ($lines[$i] =~ /^\s*sub\s+\Q$name\E\b/) {
            $found = $i;
            last;
        }
    }

    if (!defined $found) {
        for my $i (0 .. $#lines) {
            if ($lines[$i] =~ /^\s*sub\s+\Q$name\E\b/) {
                $found = $i;
                last;
            }
        }
    }

    return ($line, undef) unless defined $found;
    my $end = $found;
    $end++ while $end < $#lines && $end - $found < 80 && $lines[$end] !~ /^\}/ && !($end > $found && $lines[$end] =~ /^\s*sub\s+\w+/);
    my $text = join("\n", @lines[$found .. $end]);
    $text .= "\n# ... (truncated)" if $end - $found >= 80;
    return ($found + 1, $text);
}

sub class_src {
    my ($class) = @_;
    my $file = $INC{ module_path($class) } or return undef;
    return rel($file);
}

sub dump_code {
    my ($v) = @_;
    local $Data::Dumper::Deparse = 1;
    local $Data::Dumper::Indent = 1;
    local $Data::Dumper::Sortkeys = 1;
    local $Data::Dumper::Terse = 1;
    my $out = eval { Data::Dumper::Dumper($v) } // "$v";
    $out = substr($out, 0, 4000) . "\n# ... (truncated)" if length $out > 4000;
    return $out;
}

sub short_dump {
    my ($v) = @_;
    return 'undef' unless defined $v;
    return "'$v'" unless ref $v;
    my $out = eval { $JSON->encode(normalize_json($v)) } // "$v";
    return length $out > 200 ? substr($out, 0, 200) . '...' : $out;
}

# field_class is the class of a field, without the classes HTML::FormHandler
# makes to apply the widget roles (<class>::<N>, __ANON__): the first one
# with a module file
sub field_class {
    my ($f) = @_;
    for my $c (@{ mro::get_linear_isa(ref $f) }) {
        # Moose sets "(set by Moose)" for the classes it makes
        my $file = $INC{ module_path($c) };
        return $c if $file && $file !~ /^\(/;
    }

    return ref $f;
}

# normalize_json makes the booleans JSON::PP booleans and copies the structure
sub normalize_json {
    my ($v) = @_;
    return $v unless ref $v;
    if (blessed $v) {
        return $v ? JSON::PP::true : JSON::PP::false
          if $v->isa('JSON::PP::Boolean') || $v->isa('Mojo::JSON::_Bool') || ref($v) =~ /Bool/;
        my $r = reftype $v;
        return $r eq 'HASH' ? normalize_json({%$v}) : $r eq 'ARRAY' ? normalize_json([@$v]) : "$v";
    }

    return { map { $_ => normalize_json($v->{$_}) } keys %$v } if ref $v eq 'HASH';
    return [map { normalize_json($_) } @$v] if ref $v eq 'ARRAY';
    return $$v ? JSON::PP::true : JSON::PP::false if ref $v eq 'SCALAR';
    return "$v";
}

my %GO_PATHS;

# go_path gives the go/file_paths constant of a path
sub go_path {
    my ($path) = @_;
    if (!%GO_PATHS) {
        my %dirs;
        my $src = eval { slurp("$ROOT/go/file_paths/paths.go") } // '';
        ($dirs{PF_DIR}) = $src =~ /const PF_DIR = "([^"]+)"/;
        $dirs{PF_DIR} //= '/usr/local/pf';
        my @defs;
        while ($src =~ /^\s*(\w+)\s*=\s*(?:filepath\.Join\((\w+),\s*"([^"]+)"\)|(\w+)|"([^"]+)")\s*$/mg) {
            push @defs, [$1, $2, $3, $4, $5];
        }

        for (1 .. 5) {
            for my $d (@defs) {
                my ($name, $base, $rel, $alias, $lit) = @$d;
                if (defined $lit) { $dirs{$name} = $lit }
                elsif (defined $alias && defined $dirs{$alias}) { $dirs{$name} = $dirs{$alias} }
                elsif (defined $base && defined $dirs{$base}) { $dirs{$name} = "$dirs{$base}/$rel" }
            }
        }

        while (my ($name, $p) = each %dirs) {
            push @{ $GO_PATHS{$p} }, $name;
        }
    }

    my $names = $GO_PATHS{$path} or return;
    return (sort { length $a <=> length $b || $a cmp $b } @$names)[0];
}

sub go_path_expr {
    my ($path) = @_;
    my $const = go_path($path);
    return $const ? "file_paths.$const" : go_str($path);
}

sub go_str {
    my ($s) = @_;
    $s =~ s/\\/\\\\/g;
    $s =~ s/"/\\"/g;
    $s =~ s/\n/\\n/g;
    $s =~ s/\r/\\r/g;
    $s =~ s/\t/\\t/g;
    return qq{"$s"};
}

# go_ident is the lower camel case of an identifier: SSLCertificates is
# sslCertificates
sub go_ident {
    my ($s) = @_;
    return lc $s if $s =~ /^[A-Z0-9]+$/;
    $s =~ s/^([A-Z]+)(?=[A-Z][a-z])/lc $1/e or $s =~ s/^([A-Z])/lc $1/e;
    return $s;
}

# camel is the upper camel case of a name: client_secret is ClientSecret
sub camel {
    my ($s) = @_;
    return join('', map { ucfirst } split /[^A-Za-z0-9]+/, $s);
}

# go_field_expr is the Go expression of a field: a Field literal, or the
# constructor of its type with the attributes of the form set by With
sub go_field_expr {
    my ($gf) = @_;
    if (my $ctor = $gf->{constructor}) {
        my @set;
        push @set, "f.Label = " . go_str($gf->{label}) if defined $gf->{label};
        push @set, "f.Required = true" if $gf->{required};
        push @set, "f.RequiredMessage = " . go_str($gf->{required_message}) if defined $gf->{required_message};
        push @set, "f.Placeholder = strPtr(" . go_str($gf->{placeholder}) . ")" if defined $gf->{placeholder};
        push @set, "f.FormatOnly = true" if $gf->{inactive};
        push @set, "f.Defaulted = true" if $gf->{defaulted};
        push @set, "f.Default = strPtr(" . go_str($gf->{default}) . ")" if defined $gf->{default};
        push @set, "f.DefaultNumber = true" if $gf->{default_number};
        push @set, "f.StaticDefault = $gf->{static_default}" if $gf->{static_default};
        push @set, "f.Actions = $gf->{actions}" if $gf->{actions};
        return @set ? "$ctor.With(func(f *Field) { " . join('; ', @set) . " })" : $ctor;
    }

    my @parts;
    push @parts, "Name: " . go_str($gf->{name}) unless $gf->{element};
    push @parts, "Label: " . go_str($gf->{label}) if defined $gf->{label};
    push @parts, "Type: " . go_str($gf->{type});
    push @parts, "Required: true" if $gf->{required};
    push @parts, "RequiredMessage: " . go_str($gf->{required_message}) if defined $gf->{required_message};
    push @parts, "Placeholder: strPtr(" . go_str($gf->{placeholder}) . ")" if defined $gf->{placeholder};
    push @parts, "Integer: true" if $gf->{integer};
    push @parts, "MinValue: intPtr($gf->{min_value})" if defined $gf->{min_value};
    if (my $p = $gf->{pattern}) {
        push @parts, "Pattern: map[string]string{" . join(', ', map { go_str($_) . ': ' . go_str($p->{$_}) } sort keys %$p) . "}";
    }

    push @parts, "Checkbox: true" if $gf->{checkbox};
    push @parts, "Path: true" if $gf->{path};
    push @parts, "InputWithoutParam: strPtr(" . go_str($gf->{input_without_param}) . ")" if defined $gf->{input_without_param};
    if (my $t = $gf->{toggle}) {
        push @parts, ($t->[0] eq 'enabled' && $t->[1] eq 'disabled')
          ? "Toggle: EnabledDisabled"
          : "Toggle: &ToggleValues{On: " . go_str($t->[0]) . ", Off: " . go_str($t->[1]) . ($t->[2] ? ", Numeric: true" : "") . "}";
    }

    push @parts, "Obfuscated: true" if $gf->{obfuscated};
    push @parts, "Nested: true" if $gf->{nested_text};
    push @parts, "Upload: &Upload{Namespace: " . go_str($gf->{upload}[0]) . ", Suffix: " . go_str($gf->{upload}[1]) . "}" if $gf->{upload};
    if ($gf->{options}) {
        push @parts, "Options: StaticOptions(" . join(', ', map { "Option{Value: " . go_str($_->[0]) . ", Label: " . go_str($_->[1]) . "}" } @{ $gf->{options} }) . ")";
    }
    elsif ($gf->{options_func}) {
        push @parts, "Options: $gf->{options_func}";
    }
    push @parts, "Multiple: true" if $gf->{multiple};
    push @parts, "Suggested: true" if $gf->{suggested};
    push @parts, "NoOptionValidation: true" if $gf->{no_option_validation};
    push @parts, "RangeStart: intPtr($gf->{range_start})" if defined $gf->{range_start};
    push @parts, "RangeEnd: intPtr($gf->{range_end})" if defined $gf->{range_end};
    push @parts, "Fields: []Field{" . join(', ', map { go_field_expr($_) } @{ $gf->{fields} }) . "}" if $gf->{fields};
    if (my $e = $gf->{contains}) {
        $e->{element} = 1;
        my $expr = go_field_expr($e);
        push @parts, "Contains: " . ($e->{constructor} ? "fieldPtr($expr)" : "&Field$expr");
    }

    push @parts, "FormatOnly: true" if $gf->{inactive};
    push @parts, "Defaulted: true" if $gf->{defaulted};
    push @parts, "Default: strPtr(" . go_str($gf->{default}) . ")" if defined $gf->{default};
    push @parts, "DefaultNumber: true" if $gf->{default_number};
    push @parts, "Actions: $gf->{actions}" if $gf->{actions};
    return "{" . join(', ', @parts) . "}";
}

sub go_field {
    my ($gf) = @_;
    my $comment = join '', map { "\t\t// TODO(gen): $_->{class} is not supported, see PORTING.md\n" } grep { $_->{unsupported} } all_fields($gf);
    return "$comment\t\t" . go_field_expr($gf) . ",\n";
}

# all_fields is a field and its nested fields
sub all_fields {
    my ($gf) = @_;
    return ($gf, (map { all_fields($_) } @{ $gf->{fields} || [] }), ($gf->{contains} ? all_fields($gf->{contains}) : ()));
}

sub render_go {
    my ($info) = @_;
    my $short = $info->{short};
    my $ident = go_ident($short);
    my $store = $info->{store};
    my $commit = commit();
    my $hooks = '';
    my @mask = @{ $info->{mask} };
    my $need_hooks = !(@mask == 1 && $mask[0] eq 'password');
    my @store_fields = ("File: " . go_path_expr($store->{file}));
    push @store_fields, "ImportFile: " . go_path_expr($store->{import}) if $store->{import};
    push @store_fields, "DefaultSection: " . go_str($store->{default_section}) if $store->{default_section};
    push @store_fields, "PfconfigNamespace: " . go_str($store->{namespace});
    my $uses_paths = grep { /file_paths\./ } @store_fields;
    # the options functions of the Select fields with computed options
    my $options_funcs = '';
    for my $type (sort keys %{ $info->{schemas} }) {
        my $s = $info->{schemas}{$type};
        for my $top (@{ $s->{fields} }) {
        for my $gf (grep { $_->{options_func} && !$_->{named_options} } all_fields($top)) {
            # a nested field is named after its top field too
            my $name = $ident . camel($type) . ($gf == $top ? '' : camel($top->{name})) . camel($gf->{name}) . 'Options';
            $gf->{options_func} = $name;
            $options_funcs .= <<"EOF2";

// $name are the options of the $gf->{name} field ($s->{form_class})
func $name() []Option {
	// TODO(gen): port the options_method of the field, see PORTING.md
	return nil
}
EOF2
        }
        }
    }

    my $schema_decl = '';
    my $schema_field;
    if ($info->{subtype}) {
        my $types = '';
        for my $type (sort keys %{ $info->{schemas} }) {
            my $s = $info->{schemas}{$type};
            $types .= "\t\t// $s->{form_class}\n\t\t" . go_str($type) . ": {Fields: []Field{\n";
            (my $fields = join('', map { go_field($_) } @{ $s->{fields} })) =~ s/^\t/\t\t/mg;
            $types .= $fields . "\t\t}},\n";
        }

        $schema_decl = <<"EOT";
// ${ident}Schemas are the schemas of the types (type_lookup)
func ${ident}Schemas() map[string]*Schema {
	return map[string]*Schema{
$types	}
}
EOT
        $schema_field = "Types: &TypedSchemas{Field: \"type\", Types: ${ident}Schemas()},";
    }
    else {
        my $s = $info->{schemas}{''};
        (my $schema_name = $s->{form_class}) =~ s/.*:://;
        $schema_name .= 'Schema';
        my $fields = join('', map { go_field($_) } @{ $s->{fields} });
        $schema_decl = <<"EOT";
// $schema_name is $s->{form_class}
var $schema_name = &Schema{
	Fields: []Field{
$fields	},
}
EOT
        $schema_field = "Schema: $schema_name,";
    }

    my $hooks_field = '';
    if ($need_hooks) {
        my $list = join(', ', map { go_str($_) } @mask);
        $hooks = <<"EOT";

type ${ident}Hooks struct {
	BaseHooks
}

// FieldsToMask is fields_to_mask
func (${ident}Hooks) FieldsToMask() []string {
	return []string{$list}
}
EOT
        $hooks_field = "\n\t\tHooks: ${ident}Hooks{},";
    }

    my $imports = join("\n", map { "\t\"$_\"" } grep { defined }
        'github.com/inverse-inc/packetfence/go/configstore',
        ($uses_paths ? 'github.com/inverse-inc/packetfence/go/file_paths' : undef),
        'gorm.io/gorm');
    my $store_lines = join("\n", map { "\t\t\t$_," } @store_fields);
    return <<"EOT";
// Generated by $SCRIPT from
// $info->{controller}$commit, then edited.
// testdata/$info->{name}/PORTING.md lists what is left to port.

package configapi

import (
$imports
)

$schema_decl$options_funcs$hooks
// New$short is $info->{controller}
// and $store->{class}
func New$short(db **gorm.DB) *Resource {
	res := &Resource{
		Name:       "$info->{resource_name}",
		Collection: "$info->{collection}",
		Item:       "$info->{item}",
		Store: &configstore.Store{
$store_lines
		},
		$schema_field$hooks_field
	}

	if db != nil {
		res.Audit = GormAuditor(db)
	}

	return res
}
EOT
}

sub render_test {
    my ($info) = @_;
    my $short = $info->{short};
    my $ident = go_ident($short);
    my $import = $info->{store}{import} ? basename($info->{store}{import}) : '';
    my $about = $import ? ", with $import of that server" : '';
    return <<"EOT";
package configapi

import "testing"

// The fixtures in testdata/$info->{name} are the responses of the Perl API
// (see replayScenarios)$about.

const ${ident}Fixtures = "testdata/$info->{name}"

func new${short}Env(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, New$short(nil), ${ident}Fixtures, "$import", content)
}

// ${ident}Divergences are the scenarios where Go does not do what Perl does,
// and why
var ${ident}Divergences = map[string]string{}

func Test${short}Scenarios(t *testing.T) {
	replayScenarios(t, ${ident}Fixtures, ${ident}Divergences, new${short}Env)
}
EOT
}

# sample is a value of a field for the scenarios: the JSON value and the value
# stored in the file
sub sample {
    my ($gf, $n) = @_;
    my $perl = $gf->{perl_meta} || {};
    if (ref $perl->{allowed} eq 'ARRAY' && @{ $perl->{allowed} }) {
        my @values = grep { defined } map { ref $_ eq 'HASH' ? $_->{value} : $_ } @{ $perl->{allowed} };
        my $v = @values ? $values[$n % @values] : 'x';
        return ($v, $v);
    }

    return ($gf->{toggle}[$n % 2], $gf->{toggle}[$n % 2]) if $gf->{toggle};
    return ([{ type => 'Reply-Message', value => "value$n" }], "Reply-Message = value$n") if $gf->{radius_attributes};
    if ($gf->{fields}) {
        # the stored form is the deflate of the type: written by hand
        return ({ map { $_->{name} => (sample($_, $n))[0] } @{ $gf->{fields} } }, undef);
    }

    if (my $e = $gf->{contains}) {
        my ($in, $stored) = sample($e, $n);
        return ([$in], $stored);
    }

    return ({ interval => $n + 1, unit => 's' }, ($n + 1) . 's') if $gf->{duration};
    return ($n + 1, $n + 1) if $gf->{integer};
    return ('yes', 'yes') if $gf->{checkbox};
    my $class = $gf->{class};
    return (sprintf('00:11:22:33:44:%02x', 0x55 + $n), sprintf('00:11:22:33:44:%02x', 0x55 + $n)) if $class =~ /MACAddress/;
    return ('192.0.2.' . ($n + 1), '192.0.2.' . ($n + 1)) if $class =~ /IPAddress/;
    return (['x', 'y'], 'x,y') if $gf->{type} eq 'array';
    my $v = $n ? "value$n" : 'value';
    return ($v, $v);
}

sub render_scenarios {
    my ($info) = @_;
    my $C = $info->{collection};
    my $R = "$info->{item}/";
    my @types = sort keys %{ $info->{schemas} };
    my $type = $types[0];
    my $fields = sub { grep { $_->{name} ne 'id' && !$_->{inactive} } @{ $info->{schemas}{ $_[0] }{fields} } };
    my $id_field = (grep { $_->{name} eq 'id' } @{ $info->{schemas}{$type}{fields} })[0];
    my $id = $id_field && $id_field->{class} =~ /MACAddress/ ? (sample($id_field, 0))[0] : $TEST_ID;
    my $id2 = $id_field && $id_field->{class} =~ /MACAddress/ ? (sample($id_field, 1))[0] : "${TEST_ID}2";
    my $item = sub {
        my ($t, $n, $id_value) = @_;
        my %body = (id => $id_value // $id);
        $body{type} = $t if $info->{subtype};
        for my $gf ($fields->($t)) {
            next if $gf->{name} eq 'type';
            ($body{ $gf->{name} }) = sample($gf, $n);
        }

        return \%body;
    };
    my $file = sub {
        my ($t, $id_value) = @_;
        my $out = "[" . ($id_value // $id) . "]\n";
        $out .= "type=$t\n" if $info->{subtype};
        for my $gf ($fields->($t)) {
            next if $gf->{name} eq 'type';
            my (undef, $stored) = sample($gf, 0);
            # a compound without a known stored form is left out of the file
            $out .= "$gf->{name}=$stored\n" if defined $stored;
        }

        return $out;
    };
    my $ITEM = $file->($type);
    my @imported = imported_sections($info);
    my %S;
    my @reads = (["GET", $C, undef], ["GET", "$C?raw=1", undef], ["OPTIONS", $C, undef]);
    if ($info->{subtype}) {
        push @reads, map { ["OPTIONS", "$C?type=$_", undef] } @types, 'nope';
    }

    push @reads, map { ["GET", "$R$_", undef] } @imported[0 .. ($#imported < 4 ? $#imported : 4)];
    push @reads, ["GET", "${R}nope", undef];
    push @reads, ["OPTIONS", "$R$imported[0]", undef] if @imported;
    push @reads, ["OPTIONS", "${R}nope", undef];
    push @reads, ["POST", "$C/search", { query => { op => 'equals', field => 'id', value => $imported[0] // $id } }];
    $S{reads} = { file => '', steps => \@reads };
    $S{custom_reads} = { file => $ITEM, steps => [
        ["GET", $C, undef], ["GET", "$C?raw=1", undef], ["GET", "$R$id", undef], ["OPTIONS", "$R$id", undef],
    ] };
    for my $t (@types) {
        my $suffix = $info->{subtype} ? "_$t" : '';
        $S{"create$suffix"} = { file => '', steps => [["POST", $C, $item->($t, 0)], ["GET", "$R$id", undef], ["GET", "$C?raw=1", undef]] };
    }

    for my $gf (grep { $_->{required} } $fields->($type)) {
        my $body = $item->($type, 0);
        delete $body->{ $gf->{name} };
        $S{"create_missing_$gf->{name}"} = { file => '', steps => [["POST", $C, $body]] };
    }

    my $no_id = $item->($type, 0);
    delete $no_id->{id};
    $S{create_no_id} = { file => '', steps => [["POST", $C, $no_id]] };
    $S{create_duplicate} = { file => $ITEM, steps => [["POST", $C, $item->($type, 0)]] };
    if ($info->{subtype}) {
        $S{create_bad_type} = { file => '', steps => [["POST", $C, { %{ $item->($type, 0) }, type => 'nope' }]] };
    }

    for my $gf ($fields->($type)) {
        next if $gf->{name} eq 'type';
        my ($value) = sample($gf, 1);
        for my $case (['value', $value], ['null', undef], ['empty', '']) {
            $S{"patch_$gf->{name}_$case->[0]"} = { file => $ITEM, steps => [
                ["PATCH", "$R$id", { $gf->{name} => $case->[1] }], ["GET", "$R$id", undef],
            ] };
        }
    }

    my $put = $item->($type, 1);
    delete $put->{id};
    $S{put} = { file => $ITEM, steps => [["PUT", "$R$id", $put], ["GET", "$R$id", undef]] };
    my %required = map { $_->{name} => $put->{ $_->{name} } } grep { $_->{required} } $fields->($type);
    $required{type} = $type if $info->{subtype};
    $S{put_required_only} = { file => $ITEM, steps => [["PUT", "$R$id", \%required], ["GET", "$R$id", undef]] };
    $S{delete} = { file => $ITEM, steps => [
        ["DELETE", "$R$id", undef], ["DELETE", "$R$id", undef],
        (@imported ? (["DELETE", "$R$imported[0]", undef]) : ()),
    ] };
    my $bulk = $item->($type, 1);
    $S{bulk_update} = { file => $ITEM, steps => [
        ["PATCH", "$C/bulk_update", { items => [$bulk, { id => 'nope', %{ $item->($type, 1) } }] }],
        ["GET", "$R$id", undef],
    ] };
    $S{bulk_delete} = { file => $ITEM, steps => [["POST", "$C/bulk_delete", { items => [$id, 'nope', @imported[0 .. ($#imported < 0 ? -1 : 0)]] }]] };
    $S{bulk_import} = { file => $ITEM, steps => [
        ["POST", "$C/bulk_import", { items => [$item->($type, 0, "${TEST_ID}_import"), { id => "${TEST_ID}_partial" }, $item->($type, 1)] }],
        ["GET", "$R${TEST_ID}_import", undef],
    ] };
    $S{sort} = { file => $ITEM . "\n" . $file->($type, $id2), steps => [
        ["PATCH", "$C/sort_items", { items => [$id2, $id] }], ["GET", "$C?fields=id", undef],
    ] };
    return JSON::PP->new->canonical->pretty->encode(\%S);
}

sub imported_sections {
    my ($info) = @_;
    my $import = $info->{store}{import} or return;
    my $file = repo_file($import);
    return unless -f $file;
    return grep { length } map { /^\s*\[\s*([^\]]+?)\s*\]/ ? $1 : () } split /\n/, slurp($file);
}

# grouped_issues merges the issues found in several types: their message is
# "type `<type>`: <message>", the merged one lists the types
sub grouped_issues {
    my ($info) = @_;
    my (@out, %index);
    my $ntypes = keys %{ $info->{schemas} };
    for my $i (@{ $info->{issues} }) {
        my ($type, $what) = $i->{what} =~ /^type `([^`]+)`: (.*)$/s;
        if (!defined $type) {
            push @out, {%$i};
            next;
        }

        my $key = join("\0", $i->{cat}, $what, $i->{src} // '', $i->{code} // '');
        if (!exists $index{$key}) {
            $index{$key} = @out;
            push @out, {%$i, what => $what, types => []};
        }

        push @{ $out[$index{$key}]{types} }, $type;
    }

    for my $i (grep { $_->{types} } @out) {
        my @types = @{ delete $i->{types} };
        $i->{in} = @types == $ntypes && $ntypes > 1 ? "all the $ntypes types" : (@types > 1 ? 'types ' : 'type ') . join(', ', map { "`$_`" } @types);
    }

    # the same message for several fields is one item listing the fields
    my (@merged, %by_message);
    for my $i (@out) {
        my ($field, $message) = $i->{what} =~ /^field `([^`]+)`: (.*)$/s;
        if (!defined $field || defined $i->{code}) {
            push @merged, $i;
            next;
        }

        my $key = join("\0", $i->{cat}, $message);
        if (!exists $by_message{$key}) {
            $by_message{$key} = @merged;
            push @merged, {%$i, message => $message, fields => []};
        }

        push @{ $merged[$by_message{$key}]{fields} }, [$field, $i->{in}];
    }

    for my $i (@merged) {
        my $fields = delete $i->{fields};
        if (!$fields) {
            $i->{what} .= " ($i->{in})" if $i->{in};
            next;
        }

        my $message = delete $i->{message};
        my @list = map { "`$_->[0]`" . ($_->[1] ? " ($_->[1])" : '') } @$fields;
        $i->{what} = (@list > 1 ? 'fields ' : 'field ') . join(', ', @list) . ": $message";
    }

    return @merged;
}

sub render_report {
    my ($info) = @_;
    my @issues = grouped_issues($info);
    my $name = $info->{name};
    my $short = $info->{short};
    my $store = $info->{store};
    my $import = $store->{import} ? basename($store->{import}) : undef;
    # the namespace expired by capture.pl after the file of each scenario
    my $capture = "$store->{file}" . (defined $store->{namespace} ? " $store->{namespace}" : '');
    my %by_cat;
    push @{ $by_cat{ $_->{cat} } }, $_ for @issues;
    my $out = "# Porting $info->{controller} to Go\n\n";
    $out .= "Generated by `$SCRIPT`" . commit() . ". The generated code is a starting point: it compiles, the rest is to port by hand.\n\n";
    $out .= "- Paths: `$info->{collection}`, `$info->{item}/:id` (audit actions `$info->{audit}.*`)\n";
    $out .= "- Store: `$store->{class}`, `$store->{file}`" . ($store->{import} ? ", imports `$store->{import}`" : '')
      . ($store->{default_section} ? ", default section `$store->{default_section}`" : '') . ", pfconfig `$store->{namespace}`\n";
    if ($info->{subtype}) {
        $out .= "- Types (Subtype): " . join(', ', map { "`$_`" } sort keys %{ $info->{schemas} }) . "\n";
    }
    else {
        $out .= "- Form: `$info->{schemas}{''}{form_class}`\n";
    }

    $out .= <<"EOT";

## Next steps

1. Fix the generated `go/configapi/$name.go` for the items below.
2. Complete `testdata/$name/scenarios.json`: it has a starting set of requests;
   add the cases of the Perl code below (each hook, each validation).
3. Capture the Perl responses on a development server, against a Perl API
   (see "Comparing with the Perl API" in docs/developer/go_config_api.asciidoc):

       cd go/configapi/testdata/$name && perl ../capture.pl http://127.0.0.1:22298 $capture

   (the namespace is expired after the file of each scenario is written, for
   the Perl code reading the items from pfconfig).
4. Run `PF_SYSTEM_INIT_KEY=\$(printf '0%.0s' {1..64}) go test ./configapi/ -run $short`
   and fix Go until it gives the Perl responses. Where Perl has a bug, do what
   Perl meant: add the scenario to the divergences of `${name}_test.go` with
   the reason, and write `overrides.json` with `WRITE_OVERRIDES=1`.
5. Register `configapi.New$short(DBP).AddToRouter(router)` in
   `go/plugin/caddy2/api/api.go`, add a NEWS entry, update `go/configapi/TODO.md`.
EOT
    $out .= "\n## Not ported\n\n";
    if (!@issues) {
        $out .= "Nothing found: the generated code should give the Perl responses as is. Check it with the scenarios.\n";
        return $out;
    }

    my %titles = (
        route      => 'Routes',
        controller => 'Controller',
        store      => 'Store',
        form       => 'Form',
        field      => 'Fields',
        meta       => 'OPTIONS meta (Perl against the generated field)',
    );
    for my $cat (qw(route controller store form field meta)) {
        my $issues = $by_cat{$cat} or next;
        $out .= "### $titles{$cat}\n\n";
        for my $i (@$issues) {
            $out .= "- [ ] $i->{what}";
            $out .= " (`$i->{src}`)" if $i->{src};
            $out .= "\n";
            if (defined $i->{code}) {
                (my $code = $i->{code}) =~ s/^/      /mg;
                $out .= "\n      ```perl\n$code\n      ```\n\n";
            }
        }

        $out .= "\n";
    }

    return $out;
}

sub write_files {
    my ($info, $report) = @_;
    my $name = $info->{name};
    my $dir = "$opt{out}/testdata/$name";
    my %files = (
        "$opt{out}/$name.go"      => render_go($info),
        "$opt{out}/${name}_test.go" => render_test($info),
        "$dir/scenarios.json"     => render_scenarios($info),
        "$dir/PORTING.md"         => $report,
    );
    my @existing = grep { -e } sort keys %files;
    die "existing files, use --force to overwrite them:\n" . join('', map { "  $_\n" } @existing) if @existing && !$opt{force};
    make_path($dir);
    for my $file (sort keys %files) {
        open(my $fh, '>:encoding(UTF-8)', $file) or die "$file: $!\n";
        print $fh $files{$file};
        close($fh) or die "$file: $!\n";
        print "wrote $file\n";
    }

    if (my $import = $info->{store}{import}) {
        my $src = repo_file($import);
        if (-f $src) {
            copy($src, "$dir/" . basename($import)) or die "copy $src: $!\n";
            print "wrote $dir/", basename($import), " (from $src)\n";
        }
    }

    if (system("gofmt -w $opt{out}/$name.go $opt{out}/${name}_test.go 2>/dev/null") != 0) {
        print "gofmt not found or failed: run gofmt -w on the generated Go files\n";
    }

    printf "%d items left to port, see %s\n", scalar(grouped_issues($info)), "$dir/PORTING.md";
}

# repo_file is the file of the repository for a path of the server
# (/usr/local/pf/conf/radiusd/ocsp.conf.defaults is conf/radiusd/ocsp.conf.defaults),
# the path itself when the repository does not have it
sub repo_file {
    my ($path) = @_;
    (my $file = $path) =~ s{^/usr/local/pf/}{$ROOT/};
    return -f $file ? $file : $path;
}

sub commit {
    my $c = `git -C '$ROOT' rev-parse --short HEAD 2>/dev/null`;
    chomp $c;
    return $c ? " (commit $c)" : '';
}

sub is_role {
    my ($pkg) = @_;
    return 1 if eval { require Role::Tiny; Role::Tiny->is_role($pkg) };
    return 1 if eval { $pkg->can('meta') && $pkg->meta->isa('Moose::Meta::Role') };
    return 0;
}

sub module_path {
    my ($pkg) = @_;
    (my $p = $pkg) =~ s{::}{/}g;
    return "$p.pm";
}

sub module_file {
    my ($pkg) = @_;
    return $INC{ module_path($pkg) } // '';
}

sub load {
    my ($class) = @_;
    return if $class->can('new') && $INC{ module_path($class) };
    eval { require(module_path($class)); 1 } or die "cannot load $class: $@";
}

sub rel {
    my ($file) = @_;
    return '' unless defined $file;
    my $abs = abs_path($file) // $file;
    $abs =~ s{^\Q$ROOT\E/}{};
    return $abs;
}

sub slurp {
    my ($file) = @_;
    open(my $fh, '<:encoding(UTF-8)', $file) or die "$file: $!\n";
    local $/;
    return scalar <$fh>;
}

sub trim {
    my ($s) = @_;
    $s =~ s/^\s+|\s+$//g;
    return $s;
}
