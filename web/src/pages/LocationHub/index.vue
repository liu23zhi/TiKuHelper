<template>
  <div class="console-page location-hub-page">
    <ConsolePageHeading
      title="归属地与 IP 段管理"
      description="统一维护 IP 归属地缓存、IP 段归属表与手机号归属地缓存；导入或同步 IP 段后可直接切页签核验。"
    />
    <ConsolePageTabs
      :model-value="activeTab"
      :tabs="tabs"
      aria-label="归属地与 IP 段管理页签"
      @update:model-value="setActiveTab"
    />
    <div v-if="visited.ip" v-show="activeTab === 'ip'" role="tabpanel" class="location-hub-panel">
      <LocationCache kind-override="ip" embedded />
    </div>
    <div v-if="visited.segments" v-show="activeTab === 'segments'" role="tabpanel" class="location-hub-panel">
      <IpSegment embedded />
    </div>
    <div v-if="visited.phone" v-show="activeTab === 'phone'" role="tabpanel" class="location-hub-panel">
      <LocationCache kind-override="phone" embedded />
    </div>
  </div>
</template>

<script>
import { defineComponent, reactive, watch } from 'vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePageTabs from '@/components/ConsolePageTabs.vue'
import { useQuerySyncedTab } from '@/composables/useQuerySyncedTab.mjs'
import LocationCache from '@/pages/LocationCache/index.vue'
import IpSegment from '@/pages/IpSegment/index.vue'

const TAB_KEYS = ['ip', 'segments', 'phone']

export default defineComponent({
  name: 'LocationHubPage',
  components: { ConsolePageHeading, ConsolePageTabs, LocationCache, IpSegment },
  setup() {
    const { activeTab, setActiveTab } = useQuerySyncedTab({
      validTabs: TAB_KEYS,
      defaultTab: 'ip',
    })
    const visited = reactive({
      ip: activeTab.value === 'ip',
      segments: activeTab.value === 'segments',
      phone: activeTab.value === 'phone',
    })
    watch(activeTab, (tab) => {
      if (tab && Object.hasOwn(visited, tab)) visited[tab] = true
    }, { immediate: true })

    const tabs = [
      { key: 'ip', label: 'IP 归属地缓存' },
      { key: 'segments', label: 'IP 段归属管理' },
      { key: 'phone', label: '手机号归属地缓存' },
    ]
    return { activeTab, setActiveTab, visited, tabs }
  },
})
</script>

<style scoped>
.location-hub-panel :deep(.console-page) {
  padding: 0;
}
.location-hub-panel :deep(.embedded-actions-bar) {
  display: flex;
  justify-content: flex-end;
  margin-bottom: 12px;
}
</style>
