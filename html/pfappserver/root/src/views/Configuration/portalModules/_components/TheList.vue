<template>
  <b-card no-body ref="container" class="h-100">
    <b-card-header>
      <h4 class="mb-0">
        {{ $t('Portal Modules') }}
        <base-button-help class="text-black-50 ml-1" url="PacketFence_Installation_Guide.html#_portal_modules" />
      </h4>
    </b-card-header>
    <!-- Visual representation of portal modules -->
    <b-tabs class="flex-grow-1" :class="{ minimize: minimize }" v-scroll100 v-model="tabIndex" card>
      <b-tab v-for="rootModule in rootModules" :key="rootModule.id">
        <template v-slot:title>
          <small>
            {{ rootModule.description }}
            <b-badge variant="light">
              <icon :style="{ color: getColorByType(rootModule.type) }" name="circle" class="mr-1" /> {{ getModuleTypeName(rootModule.type) }}
            </b-badge>
          </small>
        </template>
        <b-form-row class="justify-content-end">
          <b-button variant="link" @click="minimize = !minimize"><icon :name="minimize ? 'expand' : 'compress'"></icon></b-button>
          <b-form @submit.prevent="onSave(rootModule)">
            <base-button-save class="mr-1" type="submit" :isLoading="isLoading" :disabled="!isMutated">
              {{ $t('Save') }}
            </base-button-save>
          </b-form>
          <b-button variant="outline-secondary" class="mr-1" @click="onReset" :disabled="!isMutated">{{ $t('Reset') }}</b-button>
          <base-button-confirm
            variant="danger" class="mr-1" reverse
            :disabled="isLoading"
            :confirm="$t('Delete Module?')"
            @click="onRemove(rootModule.id)"
          >{{ $t('Delete') }}</base-button-confirm>
        </b-form-row>
        <div class="position-relative">
          <div class="steps-row">
            <template v-for="step in stepsCount(rootModule.id)">
              <icon class="card-bg" name="caret-right" :key="`${step}-icon`" v-show="!minimize"><!-- force proper spacing --></icon>
              <div class="step-col" :key="`${step}-div`">
                <div class="step">
                  <div class="float-right py-1 pr-2 text-secondary small"><span v-show="!minimize" v-t="'step'"></span> {{ step }}</div>
                </div>
              </div>
            </template>
          </div>
          <b-row align-v="center" class="pt-5 pl-3 row-nowrap">
            <icon class="connector-circle" name="circle"></icon>
            <portal-module :index="0" :id="rootModule.id" :modules="items" :minimize="minimize" @update="onUpdate" />
          </b-row>
        </div>
      </b-tab>
      <template v-slot:tabs-end>
        <b-dropdown variant="outline-primary" class="nav-item text-nowrap pr-3 ml-3 mb-1">
          <template v-slot:button-content>
            <span class="mr-1">{{ $t('New Root Module') }}</span>
          </template>
          <b-dropdown-header class="text-secondary px-2">Root</b-dropdown-header>
          <b-dropdown-item :to="{ name: 'newPortalModule', params: { moduleType: 'Root' } }"><icon :style="{ color: 'black' }" class="mb-1" name="circle" scale=".5" /> Root</b-dropdown-item>
          <b-dropdown-item :to="{ name: 'newPortalModule', params: { moduleType: 'RootSSO' } }"><icon :style="{ color: 'black' }" class="mb-1" name="circle" scale=".5" /> RootSSO</b-dropdown-item>
          <b-dropdown-item :to="{ name: 'newPortalModule', params: { moduleType: 'SponsorSSO' } }"><icon :style="{ color: 'black' }" class="mb-1" name="circle" scale=".5" /> SponsorSSO</b-dropdown-item>
          <b-dropdown-item :to="{ name: 'newPortalModule', params: { moduleType: 'StatusSSO' } }"><icon :style="{ color: 'black' }" class="mb-1" name="circle" scale=".5" /> StatusSSO</b-dropdown-item>
        </b-dropdown>
        <!--
        <b-button class="nav-item ml-3 mb-1" variant="outline-primary" :to="{ name: 'newPortalModule', params: { moduleType: 'Root' } }">{{ $t('New Root Module') }}</b-button>
        -->
      </template>
      <!-- Loading progress indicator -->
      <b-container class="my-5" v-if="isLoading && !items.length">
        <b-row class="justify-content-md-center text-secondary">
          <b-col cols="12" md="auto">
            <icon name="circle-notch" scale="1.5" spin></icon>
          </b-col>
        </b-row>
      </b-container>
    </b-tabs>
    <!-- All portal modules grouped by type -->
    <b-card-footer class="card-footer-fixed disconnect">
      <b-tabs small card>
        <b-tab title-link-class="text-nowrap" v-for="(moduleType, moduleIndex) in activeModuleTypes" :key="`${moduleType.name}-${moduleIndex}`">
          <template v-slot:title><icon :style="{ color: getColorByType(moduleType) }" name="circle" scale=".5"></icon> {{ getModuleTypeName(moduleType) }}</template>
          <draggable tag="b-row" :list="getModulesByType(moduleType)" :move="validateMove"
            :group="{ name: 'portal-module', pull: 'clone', revertClone: true, put: false }"
            ghost-class="portal-module-row-ghost" drag-class="portal-module-row-drag">
            <portal-module v-for="(mid, i) in getModulesByType(moduleType)" :key="mid"
              @update="onUpdate" @delete="onDelete"
              :index="i" :id="mid" :module="getModule(mid)" :modules="items" v-show="mid" is-root />
          </draggable>
        </b-tab>
        <template v-slot:tabs-end>
          <b-dropdown :text="$t('New Module')" class="nav-item text-nowrap pr-3 ml-3 mb-1" size="sm" variant="outline-primary" :boundary="$refs.container">
            <template v-for="(group, groupIndex) in moduleTypes">
              <b-dropdown-header class="text-secondary px-2" :key="`${group.name}-${groupIndex}`">{{ $t(group.name) }}</b-dropdown-header>
              <b-dropdown-item v-for="(moduleType, moduleIndex) in group.types" :key="`${moduleType.name}-${moduleIndex}`" :to="{ name: 'newPortalModule', params: { moduleType: moduleType.type } }">
                <icon :style="{ color: moduleType.color }" class="mb-1" name="circle" scale=".5"></icon> {{ moduleType.name }}
              </b-dropdown-item>
              <b-dropdown-divider :key="group.name"></b-dropdown-divider>
            </template>
          </b-dropdown>
        </template>
      </b-tabs>
    </b-card-footer>
  </b-card>
</template>

<script>
const draggable = () => import(/* webpackChunkName: "Libs" */ 'vuedraggable')
import {
  BaseButtonConfirm,
  BaseButtonHelp,
  BaseButtonSave
} from '@/components/new/'
import PortalModule from './PortalModule'
const components = {
  draggable,
  BaseButtonConfirm,
  BaseButtonHelp,
  BaseButtonSave,
  PortalModule
}

import { scroll100 } from '@/directives/'
const directives = {
  scroll100
}

import {
  moduleTypes as getModuleTypes,
  moduleTypeName as getModuleTypeName
} from '../config'

import { computed, ref, toRefs, watch } from '@vue/composition-api'
import i18n from '@/utils/locale'
import { useSearch, useStore } from '../_composables/useCollection'
const setup = (props, context) => {

  const { root: { $store } = {}, root: $root } = context
  const {
    updateItem,
    deleteItem
  } = useStore($store)

  const search = useSearch()
  const {
    doReset,
    reSearch
  } = search
  const {
    items,
    isLoading
  } = toRefs(search)

  // automatically search (default)
  doReset()

  const moduleTypes = ref(getModuleTypes())
  const tabIndex = ref(0)
  const minimize = ref(false)

  const mutableItems = ref([])
  watch(items, () => {
    // copy, so the changes made in the editor are detected (isMutated)
    mutableItems.value = JSON.parse(JSON.stringify(items.value))
  }, { deep: true, immediate: true })

  // ignore the color added for display by getModule
  const withoutColor = (key, value) => (key === 'color') ? undefined : value
  const isMutated = computed(() => JSON.stringify(items.value, withoutColor) !== JSON.stringify(mutableItems.value, withoutColor))

  const rootModules = computed(() => mutableItems.value
    .filter(module => ['Root', 'RootSSO', 'SponsorSSO', 'StatusSSO'].includes(module.type))
    .sort((a, b) => (a.type === b.type) ? a.id.localeCompare(b.id) : a.type.localeCompare(b.type))
  )
  const activeModuleTypes = computed(() => {
    let types = {}
    let sortedTypes = []
    mutableItems.value.forEach(module => {
      if (module.type !== 'Root')
        types[module.type] = true
    })
    moduleTypes.value.forEach(group => {
      group.types.forEach(item => {
        if (types[item.type])
          sortedTypes.push(item.type)
      })
    })
    return sortedTypes
  })

  const getModule = id => {
    let module = mutableItems.value.find(module => module.id === id)
    if (module)
      module.color = getColorByType(module.type)
    return module
  }

  const getModulesByType = type => {
    const modules = mutableItems.value.filter(module => module.type === type).map(module => module.id)
    return [undefined, ...modules]
  }

  const getColorByType = type => {
    let moduleType
    moduleTypes.value.some(group => {
      moduleType = group.types.find(item => {
        return item.type === type
      })
      return moduleType
    })
    if (moduleType)
      return moduleType.color
    else
      return 'black'
  }

  const stepsCount = rootId => {
    let count = 0
    let rootModule = getModule(rootId)
    let _module = (id, level) => {
      let module = getModule(id)
      if (module) {
        let modules = module.modules
        let mlevel = level
        const isChained = (module.type === 'Chained')
        if (!isChained)
          mlevel++
        if (mlevel > count)
          count = mlevel
        let maxLevel = mlevel
        if (modules) {
          modules.forEach(mid => {
            if (isChained) {
              maxLevel = _module(mid, maxLevel)
            } else {
              maxLevel = Math.max(maxLevel, _module(mid, mlevel))
            }
          })
        }
        return maxLevel
      }
      return level
    }
    if (rootModule)
      _module(rootModule.id, 0)
    return count
  }

  const validateMove = event => {
    // Validate destination list when dragging a module:
    // - Don't allow duplicated modules;
    // - Don't allow a module to be its own grandchild
    if (event.draggedContext && event.relatedContext) {
      const mid = event.draggedContext.element
      const destinationList = event.relatedContext.list
      const destinationComponent = event.relatedContext.component // draggable component
      let parents = []
      if (destinationComponent.$children) {
        let [firstModule] = destinationComponent.$children
        if (firstModule && firstModule.parents) {
          parents = firstModule.parents
        }
      }
      return !destinationList.find(id => id === mid) && !parents.find(id => id === mid)
    }
    return false
  }

  const onSave = (module, isRoot = true) => {
    let promises = []
    promises.push(updateItem(module))
    if (module.modules) {
        module.modules.forEach(mid => {
        const childModule = {
          ...getModule(mid),
          ...{ quiet: true }
        }
        promises.push(onSave(childModule, false))
      })
    }
    return Promise.all(promises)
      .finally(() => {
        if (isRoot)
          reSearch()
      })
  }

  const onRemove = id => {
    const index = mutableItems.value.findIndex(module => module.id === id)
    if (index >= 0) {
      deleteItem({ id })
        .then(() => reSearch())
    }
  }

  const onDelete = id => {
    const { description } = getModule(id) || {}
    const h = $root.$createElement
    // the list is reloaded after the delete, which drops the changes not saved in the tree
    const message = h('div', [
      h('p', { class: 'mb-0' }, description || id),
      isMutated.value && h('p', { class: 'mt-2 mb-0 text-warning' }, i18n.t('The unsaved changes of the portal modules will be lost.'))
    ])
    $root.$bvModal.msgBoxConfirm(message, {
      title: i18n.t('Delete Module?'),
      okVariant: 'danger',
      okTitle: i18n.t('Delete'),
      cancelTitle: i18n.t('Cancel'),
      centered: true
    }).then(confirmed => {
      if (confirmed)
        deleteItem({ id }).then(() => reSearch())
    })
  }

  const onReset = () => {
    reSearch()
  }

  const onUpdate = data => {
    const { id, ...rest } = data
    mutableItems.value = mutableItems.value.map(item => {
      if (item.id === id)
        item = { ...item, ...rest }
      return item
    })
  }

  return {
    isLoading,
    items: mutableItems,
    isMutated,
    moduleTypes,
    getModuleTypeName,
    tabIndex,
    minimize,
    rootModules,
    activeModuleTypes,
    getModule,
    getModulesByType,
    getColorByType,
    stepsCount,
    validateMove,
    onSave,
    onRemove,
    onDelete,
    onReset,
    onUpdate,
  }
}

// @vue/component
export default {
  name: 'the-list',
  components,
  directives,
  setup
}
</script>

<style lang="scss">
.card-bg {
  color: $card-bg;
}
.steps-row {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  left: 0;
  display: flex;

  .step-col {
    min-width: $portal-module-width + $portal-module-connector-margin * 2;
    transition: all 300ms ease;
    .step {
      height: 100%;
      border-radius: $border-radius;
      margin: 1rem;
      box-shadow: .25rem .25rem 1rem rgba(0,0,0,.15)!important;
      background-color: $body-bg;
      opacity: .6;
    }
  }
}

/* Dense version */
.minimize .steps-row .step-col {
  min-width: $portal-module-width/2 + $portal-module-connector-margin * 2;
}

.card-footer-fixed {
  overflow: auto;
  overflow-y: hidden;
  height: 20vh;
  min-height: 12rem;
  padding: 0;
  .card-header-tabs {
    // TODO: switch to icon-only when viewport is too small
    flex-wrap: nowrap;
  }
  // keep the tabs visible and scroll the modules of the active tab when they don't fit
  > .tabs {
    display: flex;
    flex-direction: column;
    height: 100%;
    > .tab-content {
      flex: 1 1 auto;
      min-height: 0;
      overflow-y: auto;
    }
  }
}
</style>
