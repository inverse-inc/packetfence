import apiCall from '@/utils/api'

export default {
  list: () => {
    return apiCall.getQuiet('flow_exporters').then(response => {
      return response.data.items
    })
  }
}
