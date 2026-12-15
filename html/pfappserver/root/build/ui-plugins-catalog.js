#!/usr/bin/env node
/**
 * Admin UI plugins catalog (see the Developers Guide, "Admin UI plugins").
 *
 * src/plugins/catalog.json lists what a plugin manifest may use. This script
 * generates from it:
 *  - go/uiplugins/catalog.json, embedded in the API (manifest validation)
 *  - docs/ui-plugins/manifest.schema.json, the published manifest JSON Schema
 * and checks that src/plugins/registry.js has a loader for every component and
 * a builder for every validator.
 *
 * Usage: node build/ui-plugins-catalog.js [--check]
 *   --check  fail if a generated file is not current, writes nothing
 */
const fs = require('fs')
const path = require('path')

const root = path.resolve(__dirname, '..')
const repo = path.resolve(root, '../../..')
const catalogFile = path.join(root, 'src/plugins/catalog.json')
const registryFile = path.join(root, 'src/plugins/registry.js')
const goCatalogFile = path.join(repo, 'go/uiplugins/catalog.json')
const schemaFile = path.join(repo, 'docs/ui-plugins/manifest.schema.json')

const catalog = JSON.parse(fs.readFileSync(catalogFile, 'utf8'))
const { $comment, ...data } = catalog

const text = {
  type: 'object',
  description: 'A translatable text, by language, "en" is required.',
  required: ['en'],
  propertyNames: { pattern: '^[a-z]{2}([_-][A-Za-z]{2})?$' },
  additionalProperties: { type: 'string' },
  properties: { en: { type: 'string', minLength: 1 } }
}
const namespace = {
  type: 'string',
  pattern: '^[A-Za-z_][A-Za-z0-9_]*(\\.[A-Za-z_][A-Za-z0-9_]*)*$',
  not: { pattern: '(^|\\.)(__proto__|constructor|prototype)(\\.|$)' },
  description: 'A property of the item, dots for nested ones (not __proto__, constructor or prototype).'
}
const argSchema = { integer: { type: 'integer' }, string: { type: 'string' }, array: { type: 'array' } }

const apiPath = { type: 'string', pattern: '^[a-z0-9_.-]+(/([a-z0-9_.-]+|\\{id\\}))*$', description: 'A path relative to /api/v1/plugin/<id>/, proxied by the API to the plugin service, {id} is the id of the item.' }
const apiSchema = template => ({
  type: 'object',
  additionalProperties: false,
  required: ['item'],
  properties: Object.entries(data.api.methods[template]).reduce((properties, [ method, hasId ]) => {
    const path = {
      ...apiPath,
      description: `${data.api.verbs[method]} ${(hasId) ? 'path with {id}' : 'path without {id}'}`,
      ...((hasId)
        ? { pattern: apiPath.pattern, allOf: [{ pattern: '\\{id\\}' }, { not: { pattern: '\\{id\\}.*\\{id\\}' } }] }
        : { not: { pattern: '\\{id\\}' } })
    }
    properties[method] = (data.acl.methods.includes(method))
      ? {
        description: `${path.description} as { path, can }: the ACL needed to offer it, also checked by the API on every call`,
        type: 'object',
        additionalProperties: false,
        required: ['path', 'can'],
        properties: { path, can: { $ref: '#/$defs/can' } }
      }
      : path
    return properties
  }, {}),
  ...((template === 'collection') ? { anyOf: [{ required: ['list'] }, { required: ['search'] }] } : {})
})

const validatorSchemas = Object.entries(data.validators).map(([fn, { args }]) => ({
  if: { properties: { fn: { const: fn } } },
  then: {
    ...((args.length) ? { required: ['args'] } : {}),
    properties: {
      args: (args.length)
        ? { type: 'array', prefixItems: args.map(kind => ((fn === 'matches') ? { type: 'string', maxLength: 256, description: 'At most 256 characters, run by the browser RegExp (no flags). Only the syntax RE2 and JavaScript share: escapes \\d \\D \\w \\W \\s \\S \\b \\B \\n \\r \\t \\f \\v, \\xHH and an escaped non-alphanumeric character; ( and (?: groups only; no POSIX classes. A repeated group cannot hold a quantifier or an alternation: (a+)+, (a|aa)+ and (\\d+\\.?)+ are refused. See the Developers Guide, "Admin UI plugins".' } : argSchema[kind])), minItems: args.length, maxItems: args.length }
        : { type: 'array', maxItems: 0 }
    }
  }
}))

const schema = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://packetfence.org/schemas/ui-plugin-manifest.schema.json',
  title: 'PacketFence admin UI plugin manifest',
  description: 'Generated from html/pfappserver/root/src/plugins/catalog.json by html/pfappserver/root/build/ui-plugins-catalog.js, do not edit. The API also checks that every validator applies to the type of its component, that "when" references another field and that "can" is nested 3 levels at most. See the Developers Guide, "Admin UI plugins".',
  type: 'object',
  additionalProperties: false,
  required: ['manifestVersion', 'id', 'title', 'menu', 'template'],
  properties: {
    manifestVersion: { enum: data.manifestVersions },
    id: { type: 'string', pattern: '^[a-z][a-z0-9_-]{0,62}$', not: { enum: ['regular', 'brands'] }, description: 'The name the plugin service registered with (not regular nor brands, the icon namespaces of vue-awesome).' },
    name: { $ref: '#/$defs/text', description: 'The short name of the plugin: its item in the sidebar (the title when absent).' },
    title: { $ref: '#/$defs/text' },
    description: { $ref: '#/$defs/text' },
    icon: { type: 'string', pattern: '^[a-z0-9-]+(/[a-z0-9-]+)?$', description: 'A vue-awesome icon of core, or one of icons as "<id>/<name>": the plugin on the Plugins page of Configuration.' },
    icons: {
      type: 'object',
      maxProperties: 32,
      propertyNames: { pattern: '^[a-z0-9-]{1,40}$' },
      additionalProperties: {
        type: 'object',
        additionalProperties: false,
        required: ['width', 'height', 'paths'],
        properties: {
          width: { type: 'integer', minimum: 1, maximum: 4096 },
          height: { type: 'integer', minimum: 1, maximum: 4096 },
          paths: { type: 'array', minItems: 1, maxItems: 32, items: { type: 'string', maxLength: 20000, pattern: '^[MmZzLlHhVvCcSsQqTtAa0-9eE.,+\\- \\n]+$' } }
        }
      },
      description: 'The icons the plugin ships (vue-awesome data: SVG path data, no markup), registered by the admin UI as "<id>/<name>": icon, menu.icon, bundle.navbar.icon and the bundle can use them. A plugin never needs an icon added to the admin UI.'
    },
    actions: {
      type: 'object',
      maxProperties: 16,
      propertyNames: { pattern: '^[a-z][a-z0-9]{0,31}$' },
      description: 'The admin role actions the plugin ships, by verb (lowercase letters and digits). The action of the verb "read" of the plugin kit is PLUGIN_KIT_READ (the id in upper case, "-" as "_"): the admin role ALL holds it, the admin role editor offers it, and a can names it with the verb alone ("read").',
      additionalProperties: {
        type: 'object',
        additionalProperties: false,
        properties: {
          grantedBy: { type: 'array', maxItems: 16, items: { $ref: '#/$defs/rule' }, description: 'PacketFence admin role actions that also give this one: an admin holding any of them holds it, eg: ["read system"].' }
        }
      }
    },
    menu: {
      type: 'object',
      additionalProperties: false,
      required: ['area', 'can'],
      properties: {
        area: { enum: data.areas },
        section: { type: 'string', description: 'Path of an existing sidebar section of the area. In "configuration", every plugin is listed in the Plugins section (the last one, sorted by name): section adds a second link to the same page in that section, it cannot be the Plugins section itself ("/configuration/plugins"), and a section that does not exist only drops the second link. In the other areas, the item goes in that section; without it, it is a new section.' },
        group: { type: 'string', description: 'Untranslated name of a group of the section, for the item added to it (needs section). Does not apply to the Plugins section.' },
        before: { type: 'string', description: 'Path of a sidebar item to insert before, for the item added with section (or the new section of the other areas). Does not apply to the Plugins section.' },
        after: { type: 'string', description: 'Path of a sidebar item to insert after, for the item added with section (or the new section of the other areas). Does not apply to the Plugins section.' },
        icon: { type: 'string', pattern: '^[a-z0-9-]+(/[a-z0-9-]+)?$', description: 'A vue-awesome icon already used by core, for a new section.' },
        can: { $ref: '#/$defs/can', description: 'The ACL needed to see the item and its pages, and to call the plugin (checked by the API on every call), eg: "read" (an action of the plugin) or "read system".' }
      }
    },
    template: { enum: data.templates },
    bundle: {
      type: 'object',
      additionalProperties: false,
      description: 'The page is the plugin\'s own code (template "bundle"): its API is passed through, the paths and methods of its routes under /api/v1/plugin/<id>/, each to the admins who satisfy its can.',
      required: ['hostApi', 'mounts', 'routes'],
      properties: {
        hostApi: { enum: data.bundle.hostApi, description: 'The version of the host API of the admin UI the bundle is built for.' },
        mounts: { type: 'array', minItems: 1, uniqueItems: true, items: { enum: data.bundle.mounts }, description: 'Where the admin UI mounts the bundle: "page" (the route and sidebar item of menu), "navbar-panel" (a navbar button opening a panel).' },
        navbar: {
          type: 'object',
          additionalProperties: false,
          required: ['icon'],
          properties: { icon: { type: 'string', pattern: '^[a-z0-9-]+(/[a-z0-9-]+)?$', description: 'A vue-awesome icon already used by core.' } }
        },
        timeout: { type: 'integer', minimum: 1, maximum: data.bundle.maxTimeout, description: 'Seconds a call to the plugin may take (default 60).' },
        websockets: { type: 'boolean', description: 'The code may open WebSockets on /api/v1/plugin/<id>/<path>: each is a GET that needs the can of its route, from a page of the PacketFence origin. Once open it has no timeout: it is checked again every 30 seconds (the session, the can), lasts 12 hours at most, and there are at most 50 at once, 10 for an admin. On a read-only database only a route for GET (and OPTIONS) keeps one.' },
        routes: {
          type: 'array',
          minItems: 1,
          maxItems: 64,
          description: 'What of the API of the plugin is passed through, and to whom. The first route whose methods and path match a request decides: the admin needs its can. A request no route matches is refused.',
          items: {
            type: 'object',
            additionalProperties: false,
            required: ['path', 'can'],
            properties: {
              methods: { type: 'array', minItems: 1, uniqueItems: true, items: { enum: ['GET', 'OPTIONS', 'POST', 'PUT', 'PATCH', 'DELETE'] }, description: 'The HTTP methods of the route, every one without it.' },
              path: { type: 'string', pattern: '^/(?:(?!\\.{1,2}/)[A-Za-z0-9._~-]+/)*(?:(?!\\.{1,2}$)[A-Za-z0-9._~-]+|\\*)?$', description: 'The path on the plugin service, matched once decoded: exact ("/config"), or ending in "/*" for every path under it ("/write/*" is not "/write"; "/*" is every path). A request also needs the can of the routes its path gives when it is read as a lenient router reads it: case ignored, without ";parameters", without a "/" at its end, an encoded "/" kept in its part.' },
              can: { $ref: '#/$defs/can', description: 'The ACL an admin needs for the route.' }
            }
          }
        }
      },
      if: { properties: { mounts: { contains: { const: 'navbar-panel' } } }, required: ['mounts'] },
      then: { required: ['navbar'] },
      else: { not: { required: ['navbar'] } }
    },
    api: {
      type: 'object',
      description: `The API of the page, as in the _api.js of the core views: a path relative to /api/v1/plugin/<id>/ (the plugin service) by method, called with a fixed verb (${Object.entries(data.api.verbs).map(([ m, v ]) => `${m}: ${v}`).join(', ')}). A missing method is not offered by the page.`
    },
    collection: {
      type: 'object',
      additionalProperties: false,
      required: ['columns'],
      properties: {
        columns: {
          type: 'array',
          minItems: 1,
          items: {
            type: 'object',
            additionalProperties: false,
            required: ['key', 'label'],
            properties: { key: namespace, label: { $ref: '#/$defs/text' }, sortable: { type: 'boolean' } }
          }
        },
        searchFields: { type: 'array', items: namespace }
      }
    },
    form: {
      type: 'object',
      additionalProperties: false,
      oneOf: [{ required: ['fields'] }, { required: ['tabs'] }],
      properties: {
        fields: { type: 'array', minItems: 1, items: { $ref: '#/$defs/field' } },
        tabs: {
          type: 'array',
          minItems: 1,
          items: {
            type: 'object',
            additionalProperties: false,
            required: ['title', 'fields'],
            properties: { title: { $ref: '#/$defs/text' }, can: { $ref: '#/$defs/can' }, fields: { type: 'array', minItems: 1, items: { $ref: '#/$defs/field' } } }
          }
        }
      }
    }
  },
  allOf: [
    {
      if: { properties: { template: { const: 'bundle' } } },
      then: { required: ['bundle'], not: { anyOf: [{ required: ['api'] }, { required: ['form'] }, { required: ['collection'] }] } },
      else: { required: ['api', 'form'], not: { required: ['bundle'] } }
    },
    {
      if: { properties: { template: { const: 'collection' } } },
      then: { required: ['collection'], properties: { api: { $ref: '#/$defs/apiCollection' } } },
      else: { not: { required: ['collection'] }, properties: { api: { $ref: '#/$defs/apiResource' } } }
    }
  ],
  $defs: {
    text,
    rule: {
      description: 'A PacketFence admin role action as "<verb> <target>": "read syslog" is SYSLOG_READ, "access reports" is REPORTS. Not an admin role ("access all", "access all_pf_only", "access none"), nor the action of a plugin ("read plugin_kit").',
      type: 'string',
      pattern: `^(?!access (all|all_pf_only|none)$)(${data.acl.verbs.join('|')}) (?!plugin(_|$))[a-z][a-z0-9_]*$`
    },
    can: {
      description: 'The ACL an admin needs, as acl.$can, acl.$some and acl.$every: "<verb>" (an action the plugin ships, a key of actions: "read" of the plugin kit is PLUGIN_KIT_READ), "<verb> <target>" (a PacketFence admin role action: "read syslog" is SYSLOG_READ), { "some": [can, ...] } or { "every": [can, ...] }. A rule cannot be ALL, ALL_PF_ONLY or NONE ("access all"), nor name the action of a plugin with a target ("read plugin_kit").',
      oneOf: [
        { type: 'string', pattern: '^[a-z][a-z0-9]{0,31}$' },
        { $ref: '#/$defs/rule' },
        { type: 'object', additionalProperties: false, required: ['some'], properties: { some: { type: 'array', minItems: 1, maxItems: 16, items: { $ref: '#/$defs/can' } } } },
        { type: 'object', additionalProperties: false, required: ['every'], properties: { every: { type: 'array', minItems: 1, maxItems: 16, items: { $ref: '#/$defs/can' } } } }
      ]
    },
    apiCollection: apiSchema('collection'),
    apiResource: apiSchema('resource'),
    field: {
      type: 'object',
      additionalProperties: false,
      required: ['namespace', 'component'],
      properties: {
        namespace,
        component: { enum: Object.keys(data.components) },
        label: { $ref: '#/$defs/text' },
        text: { $ref: '#/$defs/text' },
        placeholder: { $ref: '#/$defs/text' },
        props: {
          type: 'object',
          description: `Other properties of the component (eg: options, enabledValue). Not ${data.forbiddenProps.join(', ')}.`,
          not: { anyOf: data.forbiddenProps.map(p => ({ required: [p] })) }
        },
        can: { $ref: '#/$defs/can', description: 'The ACL needed to see the field.' },
        when: {
          type: 'object',
          additionalProperties: false,
          required: ['field'],
          oneOf: [{ required: ['equals'] }, { required: ['notEquals'] }, { required: ['in'] }],
          properties: { field: namespace, equals: {}, notEquals: {}, in: { type: 'array', minItems: 1 } }
        },
        validators: { type: 'array', items: { $ref: '#/$defs/validator' } }
      }
    },
    validator: {
      type: 'object',
      additionalProperties: false,
      required: ['fn'],
      properties: {
        fn: { enum: Object.keys(data.validators) },
        args: { type: 'array' },
        message: { $ref: '#/$defs/text' }
      },
      allOf: validatorSchemas
    }
  }
}

const outputs = {
  [goCatalogFile]: JSON.stringify(data, null, 2) + '\n',
  [schemaFile]: JSON.stringify(schema, null, 2) + '\n'
}

const errors = []

// the registry must cover the catalog: a component named only in a manifest
// is only kept in the build by its registry loader
const registry = fs.readFileSync(registryFile, 'utf8')
for (const name of Object.keys(data.components)) {
  if (!new RegExp(`\\b${name}: \\(\\) => import\\(`).test(registry))
    errors.push(`src/plugins/registry.js: no loader for the component ${name}`)
}
for (const name of Object.keys(data.validators)) {
  if (!new RegExp(`\\b(${name}|'${name}'): \\(`).test(registry))
    errors.push(`src/plugins/registry.js: no builder for the validator ${name}`)
}

// the ACL verbs are the actions of the admin roles, as configured by src/utils/acl.js
const aclSource = fs.readFileSync(path.join(root, 'src/utils/acl.js'), 'utf8')
const actions = (aclSource.match(/ADMIN_ROLES_ACTIONS = \[([^\]]*)\]/) || [])[1]
const verbs = (actions) ? [ ...actions.matchAll(/'([a-z_]+)'/g) ].map(([ , a ]) => a.replace(/_/g, '-')).concat('access') : []
if (JSON.stringify([...verbs].sort()) !== JSON.stringify([...data.acl.verbs].sort()))
  errors.push(`src/plugins/catalog.json: acl.verbs must be ${JSON.stringify(verbs)} (src/utils/acl.js ADMIN_ROLES_ACTIONS)`)

const check = process.argv.includes('--check')
for (const [file, content] of Object.entries(outputs)) {
  const current = fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : null
  if (current === content)
    continue
  if (check)
    errors.push(`${path.relative(repo, file)} is not current, run: node html/pfappserver/root/build/ui-plugins-catalog.js`)
  else {
    fs.mkdirSync(path.dirname(file), { recursive: true })
    fs.writeFileSync(file, content)
    process.stdout.write(`wrote ${path.relative(repo, file)}\n`)
  }
}

if (errors.length) {
  process.stderr.write(errors.map(e => `[ui-plugins-catalog] ${e}\n`).join(''))
  process.exit(1)
}
