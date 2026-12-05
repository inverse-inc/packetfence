import makeSearch from '@/store/factory/search'
import i18n from '@/utils/locale'
import { search as nodesSearch } from '@/views/Nodes/_search'
import api from '../_api'

export const useNodesSearch = makeSearch('nodes', {
  ...nodesSearch,
  useCursor: false,
  limit: 500,
  sortBy: 'mac',
  sortDesc: false,
})

export const useSearch = makeSearch('networkCommunication', {
  api,
  columns: [
    {
      key: 'selected',
      thStyle: 'text-align: center; width: 40px;', tdClass: 'text-center',
      locked: true
    },
    {
      key: 'mac',
      label: i18n.t('Device'),
      searchable: true,
      required: true,
      sortable: true,
      visible: true
    },
    {
      key: 'host',
      label: i18n.t('Host'),
      searchable: true,
      required: true,
      sortable: true,
      visible: true
    },
    {
      key: 'proto',
      label: i18n.t('Protocol'),
      searchable: true,
      required: true,
      sortable: true,
      visible: true
    },
    {
      key: 'port',
      label: i18n.t('Port'),
      searchable: true,
      required: true,
      sortable: true,
      visible: true
    },
    {
      key: 'service',
      label: i18n.t('Service'),
      searchable: true,
      sortable: true,
      visible: true
    },
    {
      key: 'count',
      label: i18n.t('Count'),
      searchable: true,
      required: true,
      sortable: true,
      visible: true
    },
    {
      key: 'source',
      label: i18n.t('Source'),
      searchable: true,
      sortable: true,
      visible: true
    },
    {
      key: 'direction',
      label: i18n.t('Direction'),
      searchable: true,
      sortable: true,
      visible: false
    },
    {
      key: 'peer',
      label: i18n.t('Host device'),
      searchable: true,
      sortable: true,
      visible: true
    },
    {
      key: 'expected',
      label: i18n.t('Expected'),
      searchable: true,
      sortable: true,
      visible: true
    },
    {
      key: 'packets',
      label: i18n.t('Packets (estimate)'),
      sortable: true,
      visible: false
    },
    {
      key: 'last_seen',
      label: i18n.t('Last seen'),
      sortable: true,
      visible: false
    },
    {
      key: 'buttons',
      thStyle: 'width: 40px;',
      class: 'text-right p-0',
      locked: true
    },
  ],
  sortBy: null // use natural order
})
