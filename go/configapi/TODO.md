# Config API in Go: what is not ported yet

What `configapi` and `configstore` still lack compared with the Perl config API
(`pf::UnifiedApi::Controller::Config`, `pf::ConfigStore`, the pfappserver forms).
See `docs/developer/go_config_api.asciidoc` for how the packages work.

The counts are how many of the 39 Perl config controllers, the 47 config stores
or the config forms use a feature: they tell what the next resources will need.

## Endpoints and resources

- [ ] The other config resources: floating devices, maintenance tasks, SSL
      certificates, RADIUS OCSP profiles, clouds, domains connectors, RADIUS
      FAST, TLS, TEAP and EAP profiles, template switches, DNS connectors,
      event loggers, MFAs, syslog forwarders, billing tiers, PKI providers,
      realms, self services, event handlers, network behavior policies,
      admin roles, scans, the DHCP, DNS, RADIUS, VLAN, switch and
      provisioning filters, the routed networks, the firewalls and the
      security events are served in Go (the `dry_run` of the event handlers
      is left to Perl), the other 7 config controllers are still served by
      Perl. Domains is left for later: its controller joins the domains
      (Active Directory), and reads the connectors and redis.
      `addons/dev-helpers/gen-go-config-controller.pl --summary` ranks them by
      what is left to port by hand.
- [ ] The sub-actions, such as `POST maintenance_task/:id/run`: left to Perl.
- [x] `POST <collection>/bulk_import`, with its async mode and its options.
- [ ] Test the async `bulk_import` against the real pfqueue redis and
      `/api/v1/pfqueue/task/<task_id>/status` on a server.

`checkup` and `fix_permissions` already return 410 in Perl: nothing to port.

## Controller hooks

`Resource.Hooks` (`hooks.go`) has the hooks marked done.

- [x] `form_parameters` and the `Subtype` forms: `Hooks.SchemaFor` and
      `Resource.Types` (`TypedSchemas`). `cached_form_key` is not needed.
- [ ] The `section` form parameter of `Bases` and `FingerbankSettings`: a
      `SchemaFor` with a schema per section, their fields come from the
      documentation.
- [x] `fields_to_mask` (6): fields other than `password` masked in the audit log.
- [ ] `validate_item` (5): custom validation.
- [ ] Whole actions replaced: `get` (5), `update` (4), `create` (2), `remove` (1).
- [x] `post_create` (3), `post_update` (4), `post_remove` (3), `pre_remove` (1):
      side effects of a change, such as a service restart or another file.
- [x] `cleanupItemForGet`, `cleanupItemForCreate`, `cleanupItemForUpdate`,
      `cleanupItemForReplace`, `cleanupItemForValidate`,
      `cleanupItemForBulkUpdate` (1 or 2 each).
- [ ] `cleanup_item` (3) overridden: the formatting of the items.
- [x] `item_shown` (2): items hidden from list and search.
- [ ] `cleanup_options` (2): changes to the OPTIONS output.
- [x] `can_delete` (1).
- [ ] `mergeUpdate`, `defaultSearchInfo` (1 each).
- [x] `id_field_default`: a `SchemaFor` setting the default of the id when it
      has no item (the OPTIONS of the collection), see `securityEventHooks`.
- [ ] The options restricted by the admin roles of the user
      (`pfappserver::Base::Form::Role::AllowedOptions`, the
      `X-PacketFence-Admin-Roles` header): the access durations of the
      security events list all the choices of pf.conf.
- [ ] The form warnings: Perl returns a `warnings` list in the create and update
      responses.
- [x] `additional_create_out` / `update_response`: Perl returns the values of the
      `Path` fields in the create and update responses (`Field.Path`); the
      `PathUpload` fields are `noupdate`.
- [ ] GET `?skip_inheritance=1` (`readWithoutInherited`).

## Store

- [ ] `cleanupBeforeDelete` hook (1 store). `CleanupAfterRead` and
      `CleanupBeforeCommit` exist.
- [ ] Overridden store methods: `canDelete` (10), `remove` (5), `commit` (5),
      `parentSections` (2), `_formatSectionName`, `_cleanupId`, `validId` (1 each).
- [ ] The list helpers the cleanup hooks of about 23 stores use: `split_list`,
      `join_list`, `expand_list`, `flatten_list`, `flatten_to_ordered_array`,
      `expand_ordered_array`, `join_list_cr`, `flatten_list_cr`.
- [ ] `copy`, `renameItem`, `update_or_create`, `remove_always`.
- [x] `readInherited` (`ReadInherited`, the resource OPTIONS placeholders).
- [ ] `readWithoutInherited` (needed by `skip_inheritance`).
- [ ] The git storage commit (`commitGitStorage`): a TODO in `DefaultSyncer`.

## Schema: field types

Done: Text, `TextArea` (as Text), `Hidden` (as Text), `MACAddress`,
`IPAddress`, `Integer`, `PosInteger`, `Checkbox`, `Toggle`, `Duration`
(without `with_operator` and `with_time_only`), and the types of
`field_types.go` (checked field by field in `testdata/fields`): `IP6Address`,
`IPAddresses`, `CIDR`, `SwitchID`, `Regex`, `RE2`, `JSON`, `IPAssigned`,
`PSKLength`, `Path`, `DatePicker`, `TimePicker`, `Uneditable`, pf `Text` and
`Password`, `Float`, `Email`, `Money`, `IntRange`, `Country`,
`SelectSuggested`.

- [ ] `Select` (about 140 uses): done for a single value (`Field.Options`,
      `StaticOptions`, an options function for `options_method`) and
      `multiple` (`Field.Multiple`); not done: option groups, `allow_custom`.
- [x] `ObfuscatedText` (30): `Field.Obfuscated`.
- [x] `PathUpload`, `file` (about 50): `Field.Upload` (`uploads.go`). `Path`
      is done.
- [ ] The git storage commit of the uploaded files.
- [x] `Compound` and `Repeatable`: `Field.Fields`, `Field.Contains`,
      `Inflate`/`Deflate`/`Check` (`schema_nested.go`). `Duration` and the
      `RadiusAttribute` lists are built on them (`DurationField`,
      `RadiusAttributesField`).
- [x] The compound types of pfappserver (`compound_types.go`): `UserPass`,
      `NameVal`, `EnvVar`, `ApiAction`, `SwitchParam`, `DHCPAnswer`,
      `RadiusAnswer`, `PersonMapping`, `ProfileFilter`, `PortalModuleAction`,
      `DateTimePicker`, and the `DynamicList` and `DynamicTable` lists.
- [ ] `ProfileFilter`: the validators of the `switch`, `switch_port`,
      `node_role`, `time` (Time::Period), `advanced` (condition parser) and
      `uri` filters, given by the Profiles resource.
- [ ] `ExtendedDuration` (`pf.conf`, a `no_value` helper of the admin UI):
      with the `Config::Pf` resource. Its `duration_inflate` sets
      `duration.interval` keys, a stored `1D` reads as null in Perl.
- [x] `Port` (20): `PosIntegerActions()` with `RangeStart`/`RangeEnd` 1 to
      65535, the generator emits it.
- [x] `FingerbankSelect` (the sqlite databases, `fingerbank.go`), `Trigger`,
      `FilterCondition`, `PfdetectRegexRule` (`compound_types.go`), the
      source rules (`source_rules.go`).
- [ ] The source rules: the LDAP attributes read from the server, the actions
      filtered by the admin roles (`allowed_actions`).
- [ ] The source rules: `sourceRuleAttributeOptions` holds the
      `radius_request.<attribute>` attributes of the `radius_attributes` of
      the `pf.conf` of the server where it was generated; read them from
      `pf.conf` at runtime, as `filterEngineRadiusAttributes` does.

## Schema: field behaviour

- [x] Field defaults from a `default_method`: `Defaulted` and
      `Schema.WithDefaults`.
- [ ] The static `default` of the fields (most of the 800 uses).
- [ ] The Template Toolkit expressions of the `.defaults` files: only
      `[% ENV.env_or_default(...) %]` is rendered (`envOrDefault`).
- [x] Multi-value fields: a multiple `Select`, a `Repeatable`.
- [x] `range_start` and `range_end` (8): `Field.RangeStart`, `Field.RangeEnd`.
- [x] `required_when` (12): `Field.RequiredWhen`.
- [ ] `inactive` (7), `noupdate` (1).
- [ ] The custom `apply` actions (47) and `validate_method` (8) of the forms:
      each one is ported by hand as an `Action`.
- [x] Integers inside compound fields, the `interval` of a `Duration`.
- [ ] The select options filtered by the admin roles (`_get_allowed_options`).

## OPTIONS meta

- [ ] `allow_custom` of the select lists. `allowed`, `allowed_lookup` and the
      `allow_custom` of a lookup are done.
- [ ] `required_when` with static values (`field_required_when`); with a
      code ref, as the routed networks, Perl shows nothing.
- [ ] `implied` (always `null`).
- [ ] `max_value`, `min_length`, `max_length`.
- [x] `accept` of the file fields.
- [x] The `array` type with its `item`, the `object` type with its
      `properties`.
- [x] The placeholders inherited from the import file
      (`resourceInheritedValues`).

## Differences with Perl to decide on

- [ ] An invalid search op: 422 in Go, 500 in Perl.
- [ ] An array value: Go keeps only `Field must contain a single value`, Perl
      also runs the actions of the field on it and adds their errors.
- [ ] The params of a new section: alphabetical in Go, hash order in Perl.
- [ ] A malformed JSON body: the message after `Bad Request : ` is the one of
      the Go decoder.
- [ ] A read-only database: Perl skips the audit log entry, Go tries to insert
      it and logs the error.
- [ ] The cluster check: Go uses the cluster servers in pfconfig, Perl
      `cluster.conf` (a valid management IP, or multi zone). Not tested on a
      cluster yet.
- [ ] The pfconfig expire: Go asks the pfconfig daemon over its socket and
      answers 500 when it fails (the file is written). Perl expires in its
      own process (`pfconfig::manager->new->expire`) and ignores a failure.
      Seen on pf-dev, whose pfconfig container predates `config::Teap`: every
      Go write of a TEAP profile gave 500, Perl's 200.

- [ ] `bulk_import` writes the validated values of the keys of an item, Perl
      writes the item as sent (a `Duration` object as `HASH(0x...)`), #9940.
- [ ] A `Duration` accepts the stored form (`"2D"`) as well as the object;
      Perl dies on a string.
- [ ] The cron `schedule` must also parse with `cron.ParseStandard`, as
      pfcron does: Go rejects the 6 field specs the Perl check allows.
- [ ] SSL certificates mask `key` and `private_key_password` in the audit log
      as well as `password`: Perl logs the private key and its password.

## Perl bugs found while comparing

- [ ] `bulk_update`, `bulk_delete` and `bulk_import` commit through the store,
      not the controller `commit`: the file is not given back to `PF_UID` and
      `PF_GID`, and is left owned by root. Go keeps `pf:pf`.
- [ ] Maintenance tasks (seen on 15.x devel, see `mtDivergences` in
      `maintenance_tasks_test.go`):
  - `check_cron_spec_part` uses `all` without importing it: every cron spec
    with fields (`*/5 * * * *`) is a 500. Its regexes are also anchored on one
    side only, they would accept `61-x`.
  - Create, PUT, and a PATCH changing the type write `HASH(0x...)` for the
    `Duration` fields missing from the request.
  - `bulk_update` of every `Subtype` resource answers 422 `Unable to create
    form`: the form is built from an item without type.
  - A `Duration` string or array in a request is a 500 (HTML::FormHandler).
- [ ] The field types (see `fieldDivergences` in `schema_types_test.go`): a
      non-object `Compound` input is a 500 in Perl, `Value must be an object`
      in Go; Go keeps `Field must contain a single value` on a pf `Text`;
      `SwitchID` errors show the Perl crash text (`Can't call method "num"`),
      Go says `Value must be an IPv4 address or a mac address`; the `JSON`
      messages are Go's (Perl includes a module path); a string element of a
      list of compound types is read as a stored value, Perl writes `=` or
      `:`; a stored portal module action without arguments is a 500 in Perl,
      unset in Go.
- [ ] Template switches (see `templateSwitchesDivergences`): `bulk_import`
      writes the RADIUS attributes as `HASH(0x...)` lines (#9940), a string
      element of a list of RADIUS attributes is written as `=`, and a
      `bulk_update` without the lists rewrites every stored attribute as `=`
      (it merges the stored lines). Go reads a string element as a stored
      `<type> = <value>` line and keeps the lists.
- [ ] SSL certificates: `intermediate` is required, and `ssl.conf.defaults`
      has none for `radius`, so `radius` can only be changed with an
      `intermediate` in the request. Go does the same.
  - GET and PATCH of a task with an unknown type are 500s.
