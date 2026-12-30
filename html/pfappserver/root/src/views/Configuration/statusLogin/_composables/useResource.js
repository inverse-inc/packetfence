import { computed } from '@vue/composition-api'
import i18n from '@/utils/locale'

export const useTitle = () => i18n.t('Self-Service Login')

export const useStore = $store => {
  return {
    isLoading: computed(() => $store.getters['$_bases/isLoading']),
    getItem: () => $store.dispatch('$_bases/getStatusLogin'),
    getItemOptions: () => $store.dispatch('$_bases/optionsStatusLogin'),
    updateItem: params => $store.dispatch('$_bases/updateStatusLogin', params)
  }
}
