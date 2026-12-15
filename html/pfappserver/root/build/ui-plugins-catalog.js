#!/usr/bin/env node
/**
 * Admin UI plugins catalog (see the Developers Guide, "Admin UI plugins").
 *
 * src/plugins/catalog.json lists what a plugin manifest may use. This script
 * generates from it go/uiplugins/catalog.json, embedded in the API (manifest
 * validation), and checks that src/plugins/registry.js has a loader for every
 * component and a builder for every validator.
 *
 * Usage: node build/ui-plugins-catalog.js [--check]
 *   --check  fail if the generated file is not current, writes nothing
 */
const fs = require('fs')
const path = require('path')

const root = path.resolve(__dirname, '..')
const repo = path.resolve(root, '../../..')
const catalogFile = path.join(root, 'src/plugins/catalog.json')
const registryFile = path.join(root, 'src/plugins/registry.js')
const goCatalogFile = path.join(repo, 'go/uiplugins/catalog.json')

const catalog = JSON.parse(fs.readFileSync(catalogFile, 'utf8'))
const { $comment, ...data } = catalog

const outputs = {
  [goCatalogFile]: JSON.stringify(data, null, 2) + '\n'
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
