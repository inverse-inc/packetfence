/**
* "$_fingerbank_communication" store module
*/
import { createDebouncer } from 'promised-debounce'
import usePreference from '@/composables/usePreference'
import api from '@/views/Nodes/_api'
import i18n from '@/utils/locale'
import { decorateDevice, decorateProtocol, serviceName, splitHost, splitProtocol } from './_composables/useCommunication'

const sourceLabels = {
  collector: () => i18n.t('Fingerbank collector'),
  kafka: () => i18n.t('Flows (Fingerbank collector)'),
  listener: () => i18n.t('Flows (PacketFence)')
}

// the details the admin API adds to an entry (flow_details), as table columns
const decorateDetails = (detail = {}) => {
  const { sources = [], direction, peer_mac, peer_device_type, peer_device_class, expected, profile_status, packets = 0, last_seen } = detail || {}
  let expectedLabel = ''
  if (expected === true)
    expectedLabel = i18n.t('expected')
  else if (expected === false)
    expectedLabel = i18n.t('unexpected')
  else if (profile_status)
    expectedLabel = i18n.t('no profile')
  return {
    source: sources.map(s => (sourceLabels[s] ? sourceLabels[s]() : s)).join(', '),
    direction: direction === 'out' ? i18n.t('outbound') : (direction === 'in' ? i18n.t('inbound') : ''),
    peer: [peer_device_type || peer_device_class, peer_mac].filter(v => v).join(' - '),
    expected: expectedLabel,
    expectedValue: expected,
    profileStatus: profile_status || '',
    packets: packets || '',
    last_seen: last_seen || ''
  }
}

// Default values
const state = () => {
  return {
    cache: {}, // communication details
    message: '',
    status: '',
    selectedDevices: usePreference('vizsec::filters', 'devices', []),
    selectedHosts: usePreference('vizsec::filters', 'hosts', []),
    selectedProtocols: usePreference('vizsec::filters', 'protocols', [])
  }
}

let debouncer

const getters = {
  isLoading: state => state.status === 'loading',
  tabular: state => {
    const selectedHosts = state.selectedHosts.value
    const selectedProtocols = state.selectedProtocols.value
    return Object.entries(state.cache).reduce((tabular, [device, data]) => {
      // all_hosts_cache / flow_details are null for a node without data (not replaced by a default value)
      const { all_hosts_cache, flow_details } = data || {}
      const mac = decorateDevice(device)
      const hosts_cache = Object.entries(all_hosts_cache || {})
      for (let h = 0; h < hosts_cache.length; h++) {
        const [host, device_cache] = hosts_cache[h]
        const protocols = Object.entries(device_cache)
        for (let p = 0; p < protocols.length; p++) {
          const [_protocol, count] = protocols[p]
          const protocol = decorateProtocol(_protocol)
          const details = decorateDetails(((flow_details || {})[host] || {})[_protocol])
          if (
            (selectedHosts.length === 0 && selectedProtocols.length === 0)
            || (selectedHosts.length > 0 && selectedHosts.findIndex(selected => {
              return selected.toLowerCase() === host.toLowerCase() || RegExp(`.${selected}$`, 'i').test(host) || RegExp(`^${selected}:[0-9]{1,5}$`, 'i').test(host)
            }) > -1)
            || (selectedProtocols.length > 0 && selectedProtocols.findIndex(selected => {
              return selected.toLowerCase() === protocol.toLowerCase() || RegExp(`^${selected}:`, 'i').test(protocol)
            }) > -1)
          ) {
            tabular.push({ mac, device, host, protocol, service: serviceName(protocol), count, ...details, ...splitHost(host), ...splitProtocol(protocol) })
          }
        }
      }
      return tabular
    }, [])
  },
  byDevice: (state, getters) => {
    return getters.tabular.reduce((devices, item) => {
      const { mac, host, protocol, count } = item
      if (!(mac in devices)) {
        devices[mac] = { hosts: {}, protocols: { }}
      }
      devices[mac]['count'] = (devices[mac]['count'] || 0) + count
      devices[mac]['hosts'][host] = (devices[mac]['hosts'][host] || 0) + count
      devices[mac]['protocols'][protocol] = (devices[mac]['protocols'][protocol] || 0) + count
      return devices
    }, {})
  }
}

const actions = {
  get: ({ commit }, params) => {
    let { nodes } = params
    return new Promise((resolve, reject) => {
      if (!nodes.length) {
        resolve(false)
      }
      else {
        commit('REQUEST')
        api.fingerbankCommunications({
          nodes: nodes.map(mac => mac.replace(/[^0-9A-F]/gi, ''))
        }).then(response => {
          commit('RESPONSE', response)
          resolve(true)
        }).catch(err => {
          commit('ERROR', err)
          reject(err)
        })
      }
    })
  },
  getDebounced: ({ dispatch }, params) => {
    if (!debouncer) {
      debouncer = createDebouncer()
    }
    debouncer({
      handler: () => dispatch('get', params),
      time: 100 // 100ms
    })
  },
  toggleDevice: ({ state, commit }, device) => {
    return new Promise(resolve => {
      const i = state.selectedDevices.value.findIndex(selected => selected === device)
      if (i > -1) {
        commit('DEVICE_DESELECT', device)
        resolve(false)
      }
      else {
        // select device
        commit('DEVICE_SELECT', device)
        resolve(true)
      }
    })
  },
  deselectDevices: ({ state, commit }, devices = []) => {
    return new Promise(resolve => {
      devices.forEach(device => {
        if (state.selectedDevices.value.indexOf(device) > -1) {
          commit('DEVICE_DESELECT', device)
        }
      })
      resolve()
    })
  },
  selectDevices: ({ state, commit }, devices = []) => {
    return new Promise(resolve => {
      devices.forEach(device => {
        if (state.selectedDevices.value.indexOf(device) === -1) {
          commit('DEVICE_SELECT', device)
        }
      })
      resolve()
    })
  },
  invertDevices: ({ state, commit }, devices = []) => {
    return new Promise(resolve => {
      devices.forEach(device => {
        if (state.selectedDevices.value.indexOf(device) === -1) {
          commit('DEVICE_SELECT', device)
        }
        else {
          commit('DEVICE_DESELECT', device)
        }
      })
      resolve()
    })
  },
  toggleHost: ({ state, commit }, host) => {
    return new Promise(resolve => {
      const i = state.selectedHosts.value.findIndex(selected => selected === host)
      if (i > -1) {
        commit('HOST_DESELECT', host)
        resolve(false)
      }
      else {
        // deselect all subdomains
        state.selectedHosts.value.forEach(selectedHost => {
          if (RegExp(`.${host}$`, 'i').test(selectedHost)) {
            commit('HOST_DESELECT', selectedHost)
          }
        })
        // select host
        commit('HOST_SELECT', host)
        resolve(true)
      }
    })
  },
  deselectHosts: ({ state, commit }, hosts = []) => {
    return new Promise(resolve => {
      hosts.forEach(host => {
        if (state.selectedHosts.value.indexOf(host) > -1) {
          commit('HOST_DESELECT', host)
        }
      })
      resolve()
    })
  },
  selectHosts: ({ state, commit }, hosts = []) => {
    return new Promise(resolve => {
      hosts.forEach(host => {
        if (state.selectedHosts.value.indexOf(host) === -1) {
          commit('HOST_SELECT', host)
        }
      })
      resolve()
    })
  },
  invertHosts: ({ state, commit }, hosts = []) => {
    return new Promise(resolve => {
      hosts.forEach(host => {
        if (state.selectedHosts.value.indexOf(host) === -1) {
          commit('HOST_SELECT', host)
        }
        else {
          commit('HOST_DESELECT', host)
        }
      })
      resolve()
    })
  },
  toggleProtocol: ({ state, commit }, protocol) => {
    return new Promise(resolve => {
      const i = state.selectedProtocols.value.findIndex(selected => selected === protocol)
      if (i > -1) {
        commit('PROTOCOL_DESELECT', protocol)
        resolve(false)
      }
      else {
        // deselect all subdomains
        state.selectedProtocols.value.forEach(selectedProtocol => {
          if (RegExp(`^${protocol}:`, 'i').test(selectedProtocol)) {
            commit('PROTOCOL_DESELECT', selectedProtocol)
          }
        })
        // select host
        commit('PROTOCOL_SELECT', protocol)
        resolve(true)
      }
    })
  },
  deselectProtocols: ({ state, commit }, protocols = []) => {
    return new Promise(resolve => {
      protocols.forEach(protocol => {
        if (state.selectedProtocols.value.indexOf(protocol) > -1) {
          commit('PROTOCOL_DESELECT', protocol)
        }
      })
      resolve()
    })
  },
  selectProtocols: ({ state, commit }, protocols = []) => {
    return new Promise(resolve => {
      protocols.forEach(protocol => {
        if (state.selectedProtocols.value.indexOf(protocol) === -1) {
          commit('PROTOCOL_SELECT', protocol)
        }
      })
      resolve()
    })
  },
  invertProtocols: ({ state, commit }, protocols = []) => {
    return new Promise(resolve => {
      protocols.forEach(protocol => {
        if (state.selectedProtocols.value.indexOf(protocol) === -1) {
          commit('PROTOCOL_SELECT', protocol)
        }
        else {
          commit('PROTOCOL_DESELECT', protocol)
        }
      })
      resolve()
    })
  },
}

const mutations = {
  REQUEST: (state) => {
    state.status = 'loading'
    state.message = ''
  },
  RESPONSE: (state, response) => {
    state.status = 'success'
    // skip empty
    state.cache = Object.entries(response).reduce((items, [device, data]) => {
      const { all_hosts_cache } = data || {}
      if (Object.values(all_hosts_cache || {}).length > 0) {
        items[device] = data
      }
      return items
    }, {})
  },
  ERROR: (state, response) => {
    state.status = 'error'
    if (response && response.data) {
      state.message = response.data.message
    }
  },
  DEVICE_DESELECT: (state, device) => {
    state.selectedDevices.value = [ ...state.selectedDevices.value.filter(selected => selected !== device) ]
  },
  DEVICE_SELECT: (state, device) => {
    state.selectedDevices.value.push(device)
  },
  HOST_DESELECT: (state, host) => {
    state.selectedHosts.value = [ ...state.selectedHosts.value.filter(selected => selected !== host) ]
  },
  HOST_SELECT: (state, host) => {
    state.selectedHosts.value.push(host)
  },
  PROTOCOL_DESELECT: (state, protocol) => {
    state.selectedProtocols.value = [ ...state.selectedProtocols.value.filter(selected => selected !== protocol) ]
  },
  PROTOCOL_SELECT: (state, protocol) => {
    state.selectedProtocols.value.push(protocol)
  },
}

export default {
  namespaced: true,
  state,
  getters,
  actions,
  mutations
}
