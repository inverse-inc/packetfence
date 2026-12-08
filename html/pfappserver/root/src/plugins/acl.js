/**
 * The ACL of a plugin manifest, the JSON form of the acl.$can, acl.$some and
 * acl.$every of the core views:
 *
 *   "read syslog"                               acl.$can('read', 'syslog')
 *   "read"                                      an action of the plugin (its manifest "actions")
 *   { "some": ["read", "read system"] }         any of them
 *   { "every": ["read syslog", "update syslog"] } all of them
 *
 * "some" and "every" can be nested. Used by menu.can (sidebar item and routes),
 * api.<create|update|delete>.can (the method is not offered) and the can of the
 * form fields and tabs (hidden), bundle.routes (enforced by the API only). The
 * API still enforces the admin roles.
 *
 * A rule that is a verb alone is an action of the plugin (PLUGIN_<ID>_<VERB>).
 * The admin holds it from an admin role or from a PacketFence action of its
 * grantedBy: the API works that out and lists the verbs held with each plugin
 * (GET /api/v1/plugins, "actions"), given here as `own`.
 *
 * The rules are checked with the $can helper vue-browser-acl installs (the same
 * rules as acl.$can): this module cannot import '@/utils/acl', which imports
 * the router this module is loaded by.
 */
import Vue from 'vue'

const $can = (verb, target) => {
  const helper = Vue.prototype.$can
  return (typeof helper === 'function') ? !!helper(verb, target) : false
}

export const can = (expression, own = []) => {
  if (expression === undefined || expression === null)
    return true
  if (typeof expression === 'string') {
    const [ verb, target ] = expression.split(' ')
    if (target === undefined) // an action of the plugin
      return Array.isArray(own) && own.includes(verb)
    return $can(verb, target)
  }
  if (Array.isArray(expression.some))
    return expression.some.some(item => can(item, own))
  if (Array.isArray(expression.every))
    return expression.every.every(item => can(item, own))
  return false // unknown form: deny
}

export default can
