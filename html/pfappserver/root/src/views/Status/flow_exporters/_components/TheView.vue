<template>
  <b-card no-body>
    <b-card-header>
      <h4 class="d-inline" v-t="'Flow Exporters'"></h4>
      <p class="mt-3 mb-0" v-t="'The switches PacketFence received flows (sFlow, NetFlow, IPFIX) from, as processed by the pfflow maintenance task with Store network communications enabled. Source: Kafka (through the Fingerbank collector) or PacketFence\'s own receiver (sFlow / NetFlow listen addresses of pfflow).'"></p>
    </b-card-header>
    <div class="card-body">
      <b-alert v-if="error" variant="danger" show>{{ error }}</b-alert>
      <b-table
        :fields="fields"
        :items="items"
        :sort-by="sortBy"
        :sort-desc="sortDesc"
        :hover="items.length > 0"
        show-empty
        responsive
        sort-icon-left
        striped
      >
        <template v-slot:cell(switch_id)="{ item }">
          <router-link :to="{ name: 'switch', params: { id: item.switch_id } }">{{ item.switch_id }}</router-link>
        </template>
        <template v-slot:cell(source)="{ item }">
          {{ sourceLabel(item.source) }}
        </template>
        <template v-slot:empty>
          <base-table-empty :is-loading="isLoading" text="">{{ $t('No flows received yet: enable the pfflow maintenance task and its Store network communications setting, and export flows from the switches.') }}</base-table-empty>
        </template>
      </b-table>
    </div>
  </b-card>
</template>

<script>
import {
  BaseTableEmpty
} from '@/components/new/'

const components = {
  BaseTableEmpty
}

import { computed, onBeforeUnmount, onMounted, ref } from '@vue/composition-api'
import i18n from '@/utils/locale'
import api from '../_api'

const flowTypes = {
  sflow: 'sFlow',
  netflow5: 'NetFlow v5',
  netflow9: 'NetFlow v9',
  ipfix: 'IPFIX'
}

const setup = () => {

  const fields = computed(() => ([
    { key: 'switch_id', label: i18n.t('Exporter'), sortable: true },
    { key: 'flow_type', label: i18n.t('Type'), sortable: true, formatter: value => flowTypes[value] || value },
    { key: 'source', label: i18n.t('Source'), sortable: true },
    { key: 'last_seen', label: i18n.t('Last flows'), sortable: true },
    { key: 'first_seen', label: i18n.t('First flows'), sortable: true },
    { key: 'messages', label: i18n.t('Datagrams'), sortable: true, class: 'text-right' },
    { key: 'flows', label: i18n.t('Flows'), sortable: true, class: 'text-right' },
    { key: 'errors', label: i18n.t('Undecoded'), sortable: true, class: 'text-right' },
    { key: 'switch_seen', label: i18n.t('Switch last seen'), sortable: true, formatter: value => value || '-' }
  ]))

  const sourceLabel = source => {
    switch (source) {
      case 'kafka':
        return i18n.t('Kafka (Fingerbank collector)')
      case 'listener':
        return i18n.t('PacketFence receiver')
      default:
        return source
    }
  }

  const items = ref([])
  const isLoading = ref(false)
  const error = ref(null)
  const sortBy = ref('last_seen')
  const sortDesc = ref(true)

  const refresh = () => {
    isLoading.value = true
    return api.list().then(list => {
      items.value = list || []
      error.value = null
    }).catch(err => {
      const { response: { data: { message } = {} } = {} } = err
      error.value = message || i18n.t('Unable to load the flow exporters.')
    }).finally(() => {
      isLoading.value = false
    })
  }

  let interval = false
  onMounted(() => {
    refresh()
    interval = setInterval(refresh, 30 * 1E3) // 30s
  })

  onBeforeUnmount(() => {
    if (interval)
      clearInterval(interval)
  })

  return {
    fields,
    items,
    isLoading,
    error,
    sortBy,
    sortDesc,
    sourceLabel
  }
}

// @vue/component
export default {
  name: 'the-view',
  components,
  setup
}
</script>
