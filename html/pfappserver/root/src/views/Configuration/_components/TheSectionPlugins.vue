<template>
    <b-container>
        <h4>
            <icon class="mr-2" name="plug" scale="1.5"></icon>
            {{ $t('Plugins') }}
        </h4>
        <p v-t="'Plugins are packages installed on top of PacketFence. Each adds its own configuration here:'"></p>
        <dl>
            <template v-for="plugin in plugins">
                <dt :key="`dt-${plugin.id}`">
                    <icon v-if="plugin.icon" class="mr-1" :name="plugin.icon"></icon>
                    <router-link :to="plugin.path">{{ plugin.title }}</router-link>
                    <b-button v-if="canErase" class="ml-2 py-0" size="sm" variant="outline-danger"
                        :disabled="erasing === plugin.id" @click="erase(plugin)">{{ $t('Erase stored data') }}</b-button>
                </dt>
                <dd :key="`dd-${plugin.id}`">{{ plugin.description }}</dd>
            </template>
        </dl>
    </b-container>
</template>
<script>
/**
 * The Plugins section of Configuration: every plugin of the area the admin
 * may open (also the ones with a second sidebar link in another section, their
 * menu.section), with the icon, title and description of their manifest.
 *
 * An admin who may update the system can erase what a plugin stored in
 * PacketFence (DELETE /api/v1/plugins/<id>/data): removing a plugin never
 * does it.
 */
import apiCall from '@/utils/api'
import acl from '@/utils/acl'
import i18n from '@/utils/locale'
import { sectionPlugins } from '@/plugins'

export default {
  name: 'the-section-plugins',
  data: () => ({
    erasing: null
  }),
  computed: {
    plugins: () => sectionPlugins(),
    canErase: () => acl.$can('update', 'system')
  },
  methods: {
    erase (plugin) {
      const { id, title } = plugin
      this.$bvModal.msgBoxConfirm(i18n.t('Everything the plugin "{title}" stored in PacketFence is deleted. This cannot be undone.', { title }), {
        title: i18n.t('Erase stored data?'),
        okVariant: 'danger',
        okTitle: i18n.t('Erase'),
        cancelTitle: i18n.t('Cancel'),
        centered: true
      }).then(confirmed => {
        if (!confirmed)
          return
        this.erasing = id
        // a plugin that stored a lot is erased in several calls
        const erase = () => apiCall.delete(['plugins', id, 'data'])
          .then(response => ((response.data && response.data.complete === false) ? erase() : response))
        return erase()
          .then(() => this.$store.dispatch('notification/info', { message: i18n.t('The stored data of the plugin "{title}" is erased.', { title }) }))
          .finally(() => { this.erasing = null })
      }).catch(() => {}) // a failed call is shown by the API client
    }
  }
}
</script>
