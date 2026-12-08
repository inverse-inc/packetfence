/**
* "$_admin_roles" store module
*/
import Vue from 'vue'
import { computed } from '@vue/composition-api'
import store, { types } from '@/store'
import i18n from '@/utils/locale'
import apiCall from '@/utils/api-perl'
import api from './_api'

// The actions the admin UI plugins name in their manifests that core does not
// have are offered after the core actions of the meta, one group for the
// plugins that name the same actions. Without them (no plugin, an error) only
// the core actions are. They are asked for while the options are, not after:
// the editor does not wait for one, then the other.
const withPluginActions = request => {
  const pluginActions = api.pluginActions().catch(() => [])
  return request.then(options => {
    const { meta: { actions: { item: { allowed } = {} } = {} } = {} } = options
    if (!Array.isArray(allowed))
      return options
    return pluginActions.then(items => {
      const groups = {}
      items.forEach(({ action, plugins = [] }) => {
        const names = plugins.join(', ')
        groups[names] = [ ...(groups[names] || []), { value: action, text: action } ]
      })
      Object.keys(groups).sort().forEach(names => {
        allowed.push({ group: i18n.t('Plugins: {names}', { names }), options: groups[names] })
      })
      return options
    }).catch(() => options)
  })
}

export const useStore = $store => {
  return {
    isLoading: computed(() => $store.getters['$_admin_roles/isLoading']),
    getList: () => $store.dispatch('$_admin_roles/all'),
    getListOptions: () => $store.dispatch('$_admin_roles/options'),
    createItem: params => $store.dispatch('$_admin_roles/createAdminRole', params),
    getItem: params => $store.dispatch('$_admin_roles/getAdminRole', params.id).then(item => {
      return (params.isClone)
        ? { ...item, id: `${item.id}-${i18n.t('copy')}`, not_deletable: false }
        : item
    }),
    getItemOptions: params => $store.dispatch('$_admin_roles/options', params.id),
    updateItem: params => $store.dispatch('$_admin_roles/updateAdminRole', params),
    deleteItem: params => $store.dispatch('$_admin_roles/deleteAdminRole', params.id),
  }
}

// Default values
const state = () => {
  return {
    cache: {}, // items details
    message: '',
    itemStatus: ''
  }
}

const getters = {
  isWaiting: state => [types.LOADING, types.DELETING].includes(state.itemStatus),
  isLoading: state => state.itemStatus === types.LOADING
}

const actions = {
  all: () => {
    const params = {
      sort: 'id',
      fields: ['id'].join(',')
    }
    return apiCall.getAll('config/admin_roles', params).then(response => {
      return response.data.items.filter(({ id }) => !['NONE', 'ALL', 'ALL_PF_ONLY'].includes(id))
    })
  },
  options: ({ commit }, id) => {
    commit('ITEM_REQUEST')
    if (id) {
      return withPluginActions(api.itemOptions(id)).then(response => {
        commit('ITEM_SUCCESS')
        return response
      }).catch((err) => {
        commit('ITEM_ERROR', err.response)
        throw err
      })
    } else {
      return withPluginActions(api.listOptions()).then(response => {
        commit('ITEM_SUCCESS')
        return response
      }).catch((err) => {
        commit('ITEM_ERROR', err.response)
        throw err
      })
    }
  },
  getAdminRole: ({ state, commit }, id) => {
    if (state.cache[id]) {
      return Promise.resolve(state.cache[id]).then(cache => JSON.parse(JSON.stringify(cache)))
    }
    commit('ITEM_REQUEST')
    return api.item(id).then(item => {
      commit('ITEM_REPLACED', item)
      return JSON.parse(JSON.stringify(item))
    }).catch((err) => {
      commit('ITEM_ERROR', err.response)
      throw err
    })
  },
  createAdminRole: ({ commit }, data) => {
    commit('ITEM_REQUEST')
    return api.create(data).then(response => {
      commit('ITEM_REPLACED', data)
      store.dispatch('config/resetAdminRoles')
      return response
    }).catch(err => {
      commit('ITEM_ERROR', err.response)
      throw err
    })
  },
  updateAdminRole: ({ commit }, data) => {
    commit('ITEM_REQUEST')
    return api.update(data).then(response => {
      commit('ITEM_REPLACED', data)
      store.dispatch('config/resetAdminRoles')
      return response
    }).catch(err => {
      commit('ITEM_ERROR', err.response)
      throw err
    })
  },
  deleteAdminRole: ({ commit }, id) => {
    commit('ITEM_REQUEST', types.DELETING)
    return api.delete(id).then(response => {
      commit('ITEM_DESTROYED', id)
      store.dispatch('config/resetAdminRoles')
      return response
    }).catch(err => {
      commit('ITEM_ERROR', err.response)
      throw err
    })
  }
}

const mutations = {
  ITEM_REQUEST: (state, type) => {
    state.itemStatus = type || types.LOADING
    state.message = ''
  },
  ITEM_REPLACED: (state, data) => {
    state.itemStatus = types.SUCCESS
    Vue.set(state.cache, data.id, JSON.parse(JSON.stringify(data)))
  },
  ITEM_DESTROYED: (state, id) => {
    state.itemStatus = types.SUCCESS
    Vue.set(state.cache, id, null)
  },
  ITEM_ERROR: (state, response) => {
    state.itemStatus = types.ERROR
    if (response && response.data) {
      state.message = response.data.message
    }
  },
  ITEM_SUCCESS: (state) => {
    state.itemStatus = types.SUCCESS
  }
}

export default {
  namespaced: true,
  state,
  getters,
  actions,
  mutations
}
