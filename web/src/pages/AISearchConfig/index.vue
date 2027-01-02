<template>
  <div :key="aiEntry.epoch" class="console-page ai-settings-page" :onInputCapture="aiEntry.guardNative" :onChangeCapture="aiEntry.guardNative" :onClickCapture="aiEntry.guardNative">
    <ConsolePageHeading title="AI 搜索配置" description="管理服务连接、执行预算和模型价格。">
      <template #actions><a-space wrap class="section-actions">
        <a-button :onClick="aiEntry.bind(handleLoad)" :loading="tabLoading">刷新</a-button>
        <a-button :disabled="!canUseConfigActions()" type="primary" :onClick="aiEntry.bind(handleSave)" :loading="saving">保存配置</a-button>
      </a-space></template>
    </ConsolePageHeading>

    <a-alert v-if="pageNeedsConfigRead" class="page-alert" type="info" show-icon
      message="页面归属已变更，请先刷新读取当前配置。"
      description="旧请求不会替当前账号完成操作；刷新不会自动调用模型或能力服务。" />
    <RequestFailureAlert v-if="configReadFailure" :failure="configReadFailure"
      message="获取 AI 搜索配置失败，请重试读取。" retryable :busy="tabLoading"
      :context-key="configReadContext" :is-current="isCurrentConfigReadFailure"
      :onRetry="aiEntry.bind(retryConfigRead)" />

    <a-alert v-if="hasUnsavedChanges" type="warning" show-icon class="page-alert"
      :message="savedConfigSnapshot === null ? '保存已完成，配置同步待确认' : '有未保存的更改'"
      description="请先保存编辑，或确认放弃后刷新。" />
    <a-alert
      type="info"
      show-icon
      class="page-alert"
      message="AI 搜索只在 use=ai 的请求模式下生效。账号余额必须大于 0；显式传入 url、key、model 时优先使用请求参数，未显式提供时才回退到这里的系统默认配置。"
    />
    <a-alert
      v-if="providerCallEnabled === false"
      type="warning"
      show-icon
      class="page-alert"
      data-ai-provider-call-disabled
      message="「默认账号配置」已关闭 AI 搜索的「允许调用」总开关"
      description="即使此处开启「是否启用」，所有 AI 搜题请求仍会被拦截。请前往「默认账号配置」开启 AI 搜索的「允许调用」开关。"
    >
      <template #action>
        <a-button size="small" type="primary" ghost :onClick="aiEntry.bind(openSearchAccountConfigPage)">
          前往默认账号配置
        </a-button>
      </template>
    </a-alert>

    <a-alert
      v-if="!pricingKnown"
      type="info"
      show-icon
      class="page-alert"
      message="模型价格待确认"
      description="价格读取尚未确认，暂不判断模型是否已定价。请在下方模型价格表刷新或重试读取。"
    />

    <a-alert
      v-else-if="pricingKnown && pricingGaps.configuredModel && !pricingGaps.configuredModelPriced"
      type="warning"
      show-icon
      class="page-alert"
      message="当前默认模型还没有配置价格"
      :description="`模型「${pricingGaps.configuredModel}」不在模型价格表中，调用时会按 0 元计费（不扣费），账单中会记录为未定价。请在下方「模型价格表」中新增该模型，并填写输入 / 缓存输入 / 输出单价。`"
    >
      <template #action>
        <a-button size="small" type="primary" ghost :onClick="aiEntry.bind(openPriceModalForConfiguredModel)">
          去设置价格
        </a-button>
      </template>
    </a-alert>

    <a-alert
      v-else-if="pricingKnown && pricingGaps.unresolvedModels.length"
      type="warning"
      show-icon
      class="page-alert"
      message="模型列表中有模型还没有配置价格"
      :description="`以下模型缺少价格，命中时会按 0 元计费：${pricingGaps.unresolvedModels.join('、')}。请在下方「模型价格表」中补充单价。`"
    />

    <ConsolePageTabs
      :model-value="activeTab"
      :tabs="aiTabs"
      aria-label="AI 搜索配置标签页"
      @update:model-value="setActiveTab"
    />

    <a-form :disabled="!canUseAIPage()" layout="vertical" class="ai-config-form" autocomplete="off">
      <div v-show="activeTab === 'connection'" role="tabpanel" class="ai-tab-panel">
        <AIConnectionModelSection
          :section-id="sectionIds.connection"
          :form-value="formState"
          :fetching-models="fetchingModels"
          :model-options="modelOptions"
          :price-rows="priceRows"
          :pricing-gaps="pricingGaps"
          :pricing-known="pricingKnown"
          v-on="{ 'update:form-value': aiEntry.bind(updateConnectionForm), 'test': aiEntry.bind(handleOpenTestDialog), 'price-for-configured-model': aiEntry.bind(openPriceModalForConfiguredModel), 'price-for-model': aiEntry.bind(openPriceModalForModel), 'fetch-models': aiEntry.bind(handleFetchModels), 'select-model': aiEntry.bind(selectModel) }"

        />
        <RequestFailureAlert v-if="modelFetchFailure" :failure="modelFetchFailure"
          message="获取 AI 模型列表失败，请核对连接后点击“获取远程模型列表”重新获取。"
          :busy="fetchingModels" :context-key="modelFetchContext"
          :is-current="isCurrentModelFetchFailure" />
      </div>

      <div v-show="activeTab === 'execution'" role="tabpanel" class="ai-tab-panel">
        <AIAdvancedSettingsSection
          mode="execution"
          :section-id="sectionIds.advanced"
          :form-value="formState"
          :limits="advancedLimits"
          :integer-parser="parseIntegerInput"
          :search-engine-loading="searchEngineLoading"
          v-on="{ 'update:form-value': aiEntry.bind(updateAdvancedForm), 'view-capability': aiEntry.bind(loadSearchEngineInfo) }"

        />

        <ConsolePanel v-if="canUseAIPage()" :key="`ocr-${aiEntry.epoch}`" title="图片 OCR 缓存" description="按图片 URL 和图片内容指纹复用成功 OCR 结果；每次请求仍会下载图片确认内容未变化。">
          <template #actions>
            <a-space wrap>
              <a-button :onClick="aiEntry.bind(openOCRCachePage)">管理缓存条目</a-button>
              <a-button :onClick="aiEntry.bind(loadAIOCRCacheStatus)" :loading="ocrCacheLoading">刷新</a-button>
            </a-space>
          </template>
          <RequestFailureAlert v-if="ocrCacheFailure" :failure="ocrCacheFailure" :message="ocrCacheError" :context-key="ocrCacheFailureContext" :is-current="isCurrentOCRFailure" :busy="ocrCacheLoading" />
          <a-alert v-else-if="ocrCacheError" type="error" show-icon :message="ocrCacheError" />
          <div class="ocr-cache-grid">
            <div class="ocr-cache-stat">
              <span class="ocr-cache-stat__label">识别服务</span>
              <a-tag :color="ocrCacheStatus?.configured ? 'green' : 'default'">
                {{ !ocrCacheStatus ? '状态待确认' : ocrCacheStatus.configured ? 'UAPI 已配置' : '未配置有效 UAPI 密钥' }}
              </a-tag>
            </div>
            <div class="ocr-cache-stat">
              <span class="ocr-cache-stat__label">缓存条目</span>
              <strong>{{ ocrCacheStatus?.entries ?? '--' }}</strong>
            </div>
            <div class="ocr-cache-stat">
              <span class="ocr-cache-stat__label">最近更新</span>
              <span>{{ formatAIOCRCacheTime(ocrCacheStatus?.latestUpdatedAt) }}</span>
            </div>
          </div>
          <div class="hint">命中缓存仍按现有搜题计费口径处理；清空只删除已持久化的 OCR 结果，不会取消正在执行的请求。</div>
        </ConsolePanel>
      </div>

      <div v-show="activeTab === 'billing'" role="tabpanel" class="ai-tab-panel">
        <AIToolPricingSection
          :section-id="`${sectionIds.advanced}-pricing`"
          :form-value="formState"
          v-on="{ 'update:form-value': aiEntry.bind(updateAdvancedForm) }"
        />

        <ConsolePanel title="单次模型调用计费策略" description="支持按模型价格表原价、旧版阶段倍率或保底分段边际递减累进（方案 B）；修改后需点击顶部「保存配置」生效，历史已入库账单不受影响。">
          <div class="billing-strategy-panel" role="region" aria-label="AI 单次模型调用计费策略">
            <div class="billing-strategy-panel__header">
              <div>
                <div class="sub-card-title">计费策略与模式</div>
                <div class="sub-card-subtitle">支持可视化表单调参或 JSON 一键导入/复制。</div>
              </div>
              <a-space wrap>
                <a-radio-group
                  size="small"
                  button-style="solid"
                  :value="billingEditorMode"
                  :name="`${sectionIds.pricing}-editor-mode`"
                  role="radiogroup"
                  aria-label="计费配置编辑模式"
                  v-on="{ 'update:value': aiEntry.bind(switchBillingEditorMode) }"
                >
                  <a-radio-button value="form">可视化表单</a-radio-button>
                  <a-radio-button value="json">JSON 模式</a-radio-button>
                </a-radio-group>
                <a-button size="small" :onClick="aiEntry.bind(copyBillingConfigJson)">复制配置 JSON</a-button>
              </a-space>
            </div>

            <div class="billing-strategy-panel__selector" role="radiogroup" aria-label="选择计费策略">
              <a-radio-group
                :value="formState.aiBillingStrategy"
                :name="`${sectionIds.pricing}-strategy`"
                :disabled="!canUseAIPage() || billingConfigJsonDirty"
                button-style="solid"
                v-on="{ 'update:value': aiEntry.bind(selectBillingStrategy) }"
              >
                <a-radio-button value="disabled">关闭（价格表原价）</a-radio-button>
                <a-radio-button value="staged">阶段倍率计费（旧版）</a-radio-button>
                <a-radio-button value="progressive">保底分段累进计费（方案 B）</a-radio-button>
              </a-radio-group>
            </div>

            <div v-if="billingEditorMode === 'json'" class="billing-json-editor">
              <div class="billing-json-editor__toolbar">
                <label :for="`${sectionIds.pricing}-billingConfigJson`" class="billing-json-editor__label">计费策略 JSON（支持粘贴完整策略对象、纯方案 B 配置或阶段倍率节点数组）</label>
                <a-space wrap>
                  <a-button size="small" :onClick="aiEntry.bind(syncBillingJsonFromForm)">{{ billingConfigJsonDirty ? '放弃 JSON 修改' : '从表单刷新' }}</a-button>
                  <a-button size="small" type="primary" :onClick="aiEntry.bind(applyBillingConfigJson)">导入并应用 JSON</a-button>
                </a-space>
              </div>
              <a-textarea
                :id="`${sectionIds.pricing}-billingConfigJson`"
                :value="billingConfigJsonText"
                :rows="12"
                spellcheck="false"
                class="billing-json-editor__textarea"
                placeholder="粘贴来自计费调参工作台的 JSON 配置后点击「导入并应用 JSON」"
                v-on="{ 'update:value': aiEntry.bind(handleBillingJsonInput) }"
              />
              <div v-if="billingConfigJsonError" class="hint hint-warning" role="alert">{{ billingConfigJsonError }}</div>
              <div v-else-if="billingConfigJsonDirty" class="hint">JSON 已修改。切换计费策略前，请先「导入并应用 JSON」或切回可视化表单。保存配置时也会自动校验并同步。</div>
              <div v-else class="hint">当前 JSON 与可视化表单保持同步；可直接一键复制备份，或粘贴新配置后导入。</div>
            </div>

            <div v-else-if="formState.aiBillingStrategy === 'progressive'" class="progressive-billing-editor">
              <div class="progressive-billing-editor__header">
                <div>
                  <div class="sub-card-title">保底起步价与分段边际递减表（方案 B）</div>
                  <div class="sub-card-subtitle">以单次模型调用基础 Token 费（已含输入/输出/缓存权重及模型行倍率）分段累进：总费 = 保底起步价 + Σ(档位基础费增量 × 边际倍率)。</div>
                </div>
                <a-space wrap>
                  <a-button size="small" :onClick="aiEntry.bind(resetProgressiveBillingConfig)">恢复默认 7 档</a-button>
                  <a-button size="small" type="primary" :onClick="aiEntry.bind(addProgressiveBillingTier)">新增档位</a-button>
                </a-space>
              </div>
              <div class="progressive-min-fee-row">
                <label :for="`${sectionIds.pricing}-progressiveMinFee`" class="progressive-min-fee-row__label">单次保底起步价（元）</label>
                <a-input-number
                  :id="`${sectionIds.pricing}-progressiveMinFee`"
                  :value="formState.progressiveBillingConfig.minFee"
                  :min="0"
                  :max="1000000"
                  :precision="6"
                  :step="0.001"
                  style="width: 180px"
                  v-on="{ 'update:value': aiEntry.bind(updateProgressiveMinFee) }"
                />
                <span class="progressive-min-fee-row__hint">仅对有实际 Token 用量且基础费 &gt; 0 的已定价模型响应生效；零用量、未定价模型及非模型工具不收取保底价。</span>
              </div>
              <div class="billing-scroll-hint">左右滚动表格可查看其余列和操作。</div>
              <ConsoleTableShell label="分段边际递减累进表"><a-table
                bordered
                size="small"
                :row-key="progressiveTierRowKey"
                :pagination="false"
                :data-source="formState.progressiveBillingConfig.tiers"
                :columns="progressiveTierColumns"
                table-layout="fixed"
                :scroll="{ x: sumTableColumnWidths(progressiveTierColumns) }"
              >
                <template #bodyCell="{ column, record, index }">
                  <a-input-number
                    v-if="column.key === 'baseAmount'"
                    :aria-label="`第 ${index + 1} 档起始基础费（元）`"
                    :value="record.baseAmount"
                    :disabled="index === 0"
                    :min="0"
                    :max="1000000"
                    :precision="6"
                    :step="0.003"
                    style="width: 150px"
                    v-on="{ 'update:value': aiEntry.bind(value => record.baseAmount = value) }"
                  />
                  <span v-else-if="column.key === 'equivTokens'" class="progressive-tier-preview">{{ formatEquivInputTokens(record.baseAmount) }}</span>
                  <a-input-number
                    v-else-if="column.key === 'marginalMultiplier'"
                    :aria-label="`第 ${index + 1} 档边际倍率`"
                    :value="record.marginalMultiplier"
                    :min="0.000001"
                    :max="1000000"
                    :precision="6"
                    :step="0.05"
                    style="width: 140px"
                    v-on="{ 'update:value': aiEntry.bind(value => record.marginalMultiplier = value) }"
                  />
                  <span v-else-if="column.key === 'startTotal'" class="progressive-tier-preview">¥ {{ formatProgressivePreviewAmount(progressiveTierStartAmounts[index]) }}</span>
                  <a-button
                    v-else-if="column.key === 'action'"
                    :aria-label="`删除第 ${index + 1} 档`"
                    type="link"
                    danger
                    :disabled="index === 0 || formState.progressiveBillingConfig.tiers.length <= 1"
                    :onClick="aiEntry.bind(removeProgressiveBillingTier, index)"
                  >删除</a-button>
                </template>
              </a-table></ConsoleTableShell>
              <div v-if="progressiveBillingError" class="hint hint-warning" role="alert">{{ progressiveBillingError }}；修正后再保存。</div>
              <div v-else class="hint">至少保留首个 0 元基础费档位；后续起始基础费必须严格递增，边际倍率必须大于 0 且单调不增，确保总费用严格递增且大 Token 增速逐步放缓。</div>
            </div>
          </div>

          <template v-if="billingEditorMode === 'form' && formState.aiBillingStrategy !== 'progressive'">
            <div class="staged-billing-settings">
              <div>
                <a-form-item label="启用阶段计费" :html-for="`${sectionIds.pricing}-enableAIStagedTokenBilling`">
                  <a-switch :id="`${sectionIds.pricing}-enableAIStagedTokenBilling`"
                    :aria-describedby="`${sectionIds.pricing}-staged-hint`"
                    :checked="formState.enableAIStagedTokenBilling" v-on="{ 'update:checked': aiEntry.bind(value => formState.enableAIStagedTokenBilling = value) }" />
                </a-form-item>
                <div :id="`${sectionIds.pricing}-staged-hint`" class="hint">按单次模型响应的总 token 数匹配下表倍率。切换到方案 B 时自动关闭。</div>
              </div>
              <div>
                <a-form-item label="平滑变化倍率" :html-for="`${sectionIds.pricing}-smoothAIStagedTokenMultiplier`">
                  <a-switch :id="`${sectionIds.pricing}-smoothAIStagedTokenMultiplier`"
                    :aria-describedby="`${sectionIds.pricing}-smooth-hint`"
                    :checked="formState.smoothAIStagedTokenMultiplier" v-on="{ 'update:checked': aiEntry.bind(value => formState.smoothAIStagedTokenMultiplier = value) }"
                    :disabled="!formState.enableAIStagedTokenBilling"
                  />
                </a-form-item>
                <div :id="`${sectionIds.pricing}-smooth-hint`" class="hint">开启后，倍率在相邻节点间线性变化。关闭阶段计费时保留此设置，不影响计费。</div>
              </div>
            </div>

            <div class="staged-points-editor">
              <div class="staged-points-editor__header">
                <div>
                  <div class="sub-card-title">阶段倍率价格表</div>
                  <div class="sub-card-subtitle">固定模式取所在区间起点的倍率，平滑模式在相邻节点之间线性插值。</div>
                </div>
                <a-space wrap>
                  <a-button size="small" :onClick="aiEntry.bind(resetStagedMultiplierPoints)">恢复默认阶段表</a-button>
                  <a-button size="small" type="primary" :onClick="aiEntry.bind(addStagedMultiplierPoint)">新增阶段</a-button>
                </a-space>
              </div>
              <div class="billing-scroll-hint">左右滚动表格可查看其余列和操作。</div>
              <ConsoleTableShell label="阶段倍率价格表"><a-table
                bordered
                size="small"
                :row-key="stagedPointRowKey"
                :pagination="false"
                :data-source="formState.stagedTokenMultiplierPoints"
                :columns="stagedPointColumns"
                table-layout="fixed"
                :scroll="{ x: sumTableColumnWidths(stagedPointColumns) }"
              >
                <template #bodyCell="{ column, record, index }">
                  <a-input v-if="column.key === 'tokens'" :value="record.tokens" v-on="{ 'update:value': aiEntry.bind(value => record.tokens = value) }" inputmode="numeric"
                    :aria-label="`第 ${index + 1} 阶段总 token 起点`" autocomplete="off" style="width: 180px" />
                  <a-input-number v-else-if="column.key === 'multiplier'" :aria-label="`第 ${index + 1} 阶段倍率`"
                    :value="record.multiplier" v-on="{ 'update:value': aiEntry.bind(value => record.multiplier = value) }" :precision="6" :step="0.1" style="width: 140px" />
                  <a-button v-else-if="column.key === 'action'" :aria-label="`删除第 ${index + 1} 阶段`"
                    type="link" danger :disabled="index === 0 || formState.stagedTokenMultiplierPoints.length <= 1" :onClick="aiEntry.bind(removeStagedMultiplierPoint, index)">删除</a-button>
                </template>
              </a-table></ConsoleTableShell>
              <div v-if="stagedPointError" class="hint hint-warning">{{ stagedPointError }}；修正后再保存。</div>
              <div v-else class="hint">至少保留首个 0 token 节点；后续阈值必须严格递增，倍率必须为有限数值且只能保持不变或递减。阈值不设业务上限，倍率推荐使用 0.3x～4x。</div>
            </div>
          </template>
        </ConsolePanel>
      </div>

      <div v-show="activeTab === 'prompt'" role="tabpanel" class="ai-tab-panel">
        <AIPromptSettingsSection
          :section-id="sectionIds.prompt"
          :form-value="formState"
          :fixed-temperature-text="fixedTemperatureText"
          :fixed-top-p-text="fixedTopPText"
          v-on="{ 'update:form-value': aiEntry.bind(updatePromptForm) }"

        />
      </div>
    </a-form>

    <AISearchCapabilityDialog
      :key="capabilitySession" :open="capabilityModalVisible" v-on="{ 'update:open': capabilityEntry.bind(value => capabilityModalVisible = value) }"
      :loading="capabilityLoading"
      :error="capabilityError"
      :detail="searchEngineDetail"
      :cards="usedCapabilityCards"
      :rows="usedUsageRows"
      :columns="usageColumns"
    />

    <div v-show="activeTab === 'pricing'" role="tabpanel" class="ai-tab-panel">
      <ConsolePanel :id="sectionIds.pricing" class="pricing-grid" :aria-labelledby="`${sectionIds.pricing}-heading`" tabindex="-1">
        <template #heading>
          <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
            <h2 :id="`${sectionIds.pricing}-heading`" class="sub-card-title">模型价格表</h2>
            <a-tag color="blue">即时保存</a-tag>
          </div>
          <p class="sub-card-subtitle">单价单位为 元 / 百万 token（人民币，无汇率换算）。本页签的新增、编辑、删除与恢复默认均立即生效，无需点击顶部「保存配置」。实际扣费 =（输入 − 缓存输入）× 输入价 + 缓存输入 × 缓存价 + 输出 × 输出价。</p>
        </template>
        <template #actions>
          <a-space wrap>
            <a-popconfirm title="确定恢复内置默认价格表吗？自定义价格会被清空。" ok-text="确定" cancel-text="取消" :onConfirm="aiEntry.bind(handleResetModelPrices)">
              <a-button :loading="priceResetting">恢复默认</a-button>
            </a-popconfirm>
            <a-button :onClick="aiEntry.bind(loadAIModelPrices)" :loading="priceLoading">刷新</a-button>
            <a-button type="primary" :onClick="aiEntry.bind(openPriceModal, null)">新增模型价格</a-button>
          </a-space>
        </template>

        <RequestFailureAlert
          v-if="priceReadFailure"
          :failure="priceReadFailure"
          message="获取模型价格表失败，请重试读取。"
          :retryable="true"
          :busy="priceLoading"
          :context-key="priceReadContext"
          :is-current="isCurrentPriceReadFailure"
          :onRetry="aiEntry.bind(retryPriceRead)"
        />

        <AIModelPriceTable
          :rows="priceRows"
          :loading="priceLoading"
          :read-failure="priceReadFailure"
          :read-confirmed="priceReadConfirmed"
          v-on="{ 'edit': aiEntry.bind(openPriceModal), 'delete': aiEntry.bind(handleDeleteModelPrice) }"

        />
      </ConsolePanel>
    </div>

    <AIModelPriceEditorModal
      :key="priceDialogSession"
      :id-prefix="`${sectionIds.pricing}-editor`"
      :open="priceModalVisible"
      :form-value="priceForm"
      :confirm-loading="priceSaving"
      :label-col="modalLabelCol"
      :wrapper-col="modalWrapperCol"




      v-on="{ 'update:open': priceDialogEntry.bind(setPriceModalOpen), 'update:form-value': priceDialogEntry.bind(updatePriceForm), submit: priceDialogEntry.bind(handleSaveModelPrice), cancel: priceDialogEntry.bind(closePriceModal) }"
    />

    <AISearchTestDialog :open="testModalVisible" :action-context="aiEntry" v-on="{ 'update:open': aiEntry.bind(value => testModalVisible = value) }" :saved-compression-order="savedCompressionOrder" :config="formState" :model-options="modelOptions" />
  </div>
</template>

<script>
import { onBeforeUnmount, watch, defineComponent, computed, onMounted, reactive, ref, shallowRef } from 'vue';
import { message, Modal } from 'ant-design-vue';
import AISearchCapabilityDialog from './AISearchCapabilityDialog.vue';
import AISearchTestDialog from './AISearchTestDialog.vue';
import ConsolePageHeading from '@/components/ConsolePageHeading.vue';
import ConsolePageTabs from '@/components/ConsolePageTabs.vue';
import ConsolePanel from '@/components/ConsolePanel.vue';
import ConsoleTableShell from '@/components/ConsoleTableShell.vue';
import RequestFailureAlert from '@/components/RequestFailureAlert.vue';
import { useQuerySyncedTab } from '@/composables/useQuerySyncedTab.mjs';
import { ensureRequestFailure, inheritRequestFailureView } from '@/utils/requestFailureView.mjs'
import { inheritTransportRequestId } from '@/utils/requestHelpers.mjs';
import { useCurrentUserDisplay, isAdminUser, getCurrentUserLogoutEpoch, getStoredCurrentUser } from '@/utils/currentUser';
import { currentUserIdentity } from '@/utils/currentUserScope';
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs';
import { buildAIContextCompressionSettings, normalizeAIContextCompressionSettingsForRead } from '@/utils/aiSearchConfigHelpers.mjs';
import {
  getAISearchConfig,
  getAISearchModels,
  updateAISearchConfig,
  getAIModelPrices,
  getUAPISearchEngines,
  getUAPIUsageStatus,
  getAIOCRCacheStatus,
  createAIModelPrice,
  updateAIModelPrice,
  deleteAIModelPrice,
  resetAIModelPrices,
} from '@/api/TikuComponentApi';
import {
  buildModelNameOptions,
  buildModelNameText,
  buildAISearchConfigSavePayload,
  buildAIModelPriceSavePayload,
  buildAIModelPricingGaps,
  isModelPriced,
  filterRemoteModelNames,
  DEFAULT_AI_STAGED_TOKEN_MULTIPLIER_POINTS,
} from '@/utils/aiSearchModelHelpers.mjs';
import {
  createStagedPointRowKey,
  getStagedMultiplierPointsError,
  insertStagedMultiplierPoint,
} from '@/utils/aiStagedMultiplierHelpers.mjs';
import {
  AI_BILLING_STRATEGY_DISABLED,
  AI_BILLING_STRATEGY_STAGED,
  AI_BILLING_STRATEGY_PROGRESSIVE,
  DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG,
  resolveAIBillingStrategy,
  cloneProgressiveBillingConfig,
  getProgressiveBillingConfigError,
  insertProgressiveBillingTier,
  createProgressiveTierRowKey,
  calculateProgressiveTierStartAmounts,
  formatProgressivePreviewAmount,
  serializeAIBillingConfigJson,
  parseAIBillingConfigJson,
} from '@/utils/aiProgressiveBillingHelpers.mjs';
import { useUnsavedDraft } from '@/utils/useUnsavedDraft'
import AIModelPriceTable from './AIModelPriceTable.vue';
import AIModelPriceEditorModal from './AIModelPriceEditorModal.vue';
import AIConnectionModelSection from './AIConnectionModelSection.vue';
import AIAdvancedSettingsSection from './AIAdvancedSettingsSection.vue';
import AIToolPricingSection from './AIToolPricingSection.vue';
import AIPromptSettingsSection from './AIPromptSettingsSection.vue';

function trimBaseUrl(url) {
  return String(url || '').trim().replace(/\/+$/, '')
}

function appendV1(url) {
  const trimmed = trimBaseUrl(url)
  if (!trimmed || trimmed.endsWith('/v1')) {
    return trimmed
  }
  return `${trimmed}/v1`
}

const DEFAULT_MAX_AI_SEARCH_MODEL_CALLS = 4
const DEFAULT_MAX_AI_SEARCHES = 3
const DEFAULT_MAX_AI_SEARCH_RETRIES = 3
const MIN_AI_SEARCH_MODEL_CALLS = 1
const MAX_AI_SEARCH_BUDGET = 20
const MIN_AI_SEARCHES = 1
const MIN_AI_SEARCH_RETRIES = 1
const MAX_AI_SEARCH_RETRIES = 10
const DEFAULT_MAX_AI_WEB_READS = 5
const MIN_AI_WEB_READS = 1
const MAX_AI_WEB_READS = 20

function parseIntegerInput(value) {
  if (value === null || value === undefined || value === '') {
    return ''
  }
  return String(value).replace(/[^0-9]/g, '')
}

function normalizeAISearchBudget(value, fallback) {
  const parsed = Number(value)
  if (!Number.isSafeInteger(parsed) || parsed < 1) {
    return fallback
  }
  return Math.min(parsed, MAX_AI_SEARCH_BUDGET)
}

function normalizeAISearchRetries(value, fallback = DEFAULT_MAX_AI_SEARCH_RETRIES) {
  const parsed = Number(value)
  if (!Number.isSafeInteger(parsed) || parsed < MIN_AI_SEARCH_RETRIES) {
    return fallback
  }
  return Math.min(parsed, MAX_AI_SEARCH_RETRIES)
}

function normalizeAIWebReads(value, fallback = DEFAULT_MAX_AI_WEB_READS) {
  const parsed = Number(value)
  if (!Number.isSafeInteger(parsed) || parsed < MIN_AI_WEB_READS) {
    return fallback
  }
  return Math.min(parsed, MAX_AI_WEB_READS)
}

function normalizeUsageRows(payload) {
  if (Array.isArray(payload?.endpoints)) {
    return payload.endpoints
      .filter(item => item && typeof item === 'object')
      .map(item => ({ path: String(item.path || ''), count: Number(item.count || 0) }))
      .filter(item => item.path)
  }
  if (payload?.path) {
    return [{ path: String(payload.path), count: Number(payload.count || 0) }]
  }
  return []
}

function projectOCRFailure(source) {
  const carrier = Object.freeze({})
  inheritTransportRequestId(carrier, source)
  return inheritRequestFailureView(carrier, source)
}

// DOM identity only: independent of configuration, user and request state.
let aiConfigSectionSequence = 0

export default defineComponent({
  name: 'AISearchConfig',
  components: { RequestFailureAlert, ConsolePageHeading, ConsolePageTabs, ConsolePanel, ConsoleTableShell, AISearchCapabilityDialog, AISearchTestDialog, AIModelPriceTable, AIModelPriceEditorModal, AIConnectionModelSection, AIAdvancedSettingsSection, AIToolPricingSection, AIPromptSettingsSection },
  setup() {
    const sectionPrefix = `ai-config-${++aiConfigSectionSequence}`
    const sectionIds = {
      connection: `${sectionPrefix}-connection`,
      advanced: `${sectionPrefix}-advanced`,
      prompt: `${sectionPrefix}-prompt`,
      pricing: `${sectionPrefix}-pricing`,
    }
    const advancedLimits = Object.freeze({
      minModelCalls: MIN_AI_SEARCH_MODEL_CALLS,
      maxBudget: MAX_AI_SEARCH_BUDGET,
      minSearches: MIN_AI_SEARCHES,
      minRetries: MIN_AI_SEARCH_RETRIES,
      maxRetries: MAX_AI_SEARCH_RETRIES,
      minWebReads: MIN_AI_WEB_READS,
      maxWebReads: MAX_AI_WEB_READS,
    })
    const tabLoading = ref(true)
    const saving = ref(false)
    const fetchingModels = ref(false)
    const modelFetchFailure = shallowRef(null)
    const modelFetchContext = ref(0)
    const searchEngineLoading = ref(false)
    const searchEngineInfo = ref(null)
    const capabilityModalVisible = ref(false)
    const capabilityError = ref('')
    const usageInfo = ref(null)
    const testModalVisible = ref(false)
    const ocrCacheLoading = ref(false)
    const ocrCacheStatus = ref(null)
    const ocrCacheError = ref('')
    const ocrCacheFailure = shallowRef(null), ocrCacheFailureContext = ref(0)
    let ocrReadVersion = 0, ocrFailureOwner = () => false
    const clearOCRFailure = () => { ocrCacheFailure.value = null; ocrCacheFailureContext.value += 1; ocrFailureOwner = () => false }
    const savedCompressionOrder = ref(buildAIContextCompressionSettings().contextCompressionOrder)
    const fixedTemperatureText = '0'
    const fixedTopPText = '0'
    const formState = reactive({
      ...buildAIContextCompressionSettings(),
      enabled: false,
      baseUrl: '',
      apiKey: '',
      model: '',
      backupModel: '',
      manualModelsText: '',
      prompt: '',
      remark: '',
      temperature: 0,
      topP: 0,
      maxAISearchModelCalls: DEFAULT_MAX_AI_SEARCH_MODEL_CALLS,
      maxAISearches: DEFAULT_MAX_AI_SEARCHES,
      maxAISearchRetries: DEFAULT_MAX_AI_SEARCH_RETRIES,
      searchPricePerCall: 0,
      maxAIWebReads: DEFAULT_MAX_AI_WEB_READS,
      webReadPricePerCall: 0,
      imageOCREnabled: false,
      imageOCRPricePerCall: 0,
      aiBillingStrategy: AI_BILLING_STRATEGY_DISABLED,
      enableAIStagedTokenBilling: false,
      smoothAIStagedTokenMultiplier: false,
      stagedTokenMultiplierPoints: DEFAULT_AI_STAGED_TOKEN_MULTIPLIER_POINTS.map(point => ({ ...point, tokens: String(point.tokens) })),
      progressiveBillingConfig: cloneProgressiveBillingConfig(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG),
    })

    const billingEditorMode = ref('form')
    const billingConfigJsonText = ref('')
    const billingConfigJsonDirty = ref(false)
    const billingConfigJsonError = ref('')

    watch(() => formState.enableAIStagedTokenBilling, enabled => {
      if (enabled) {
        if (formState.aiBillingStrategy !== AI_BILLING_STRATEGY_STAGED) {
          formState.aiBillingStrategy = AI_BILLING_STRATEGY_STAGED
        }
      } else if (formState.aiBillingStrategy === AI_BILLING_STRATEGY_STAGED) {
        formState.aiBillingStrategy = AI_BILLING_STRATEGY_DISABLED
      }
    }, { flush: 'sync' })

    const initialConfigSnapshot = JSON.stringify(formState)
    const { currentConfigSnapshot, savedConfigSnapshot, hasUnsavedChanges, requestRouteLeave, cancelPendingLeave } = useUnsavedDraft(formState, {
      focusTriggerAfterClose: false,
      isExtraDirty: () => billingConfigJsonDirty.value,
    })
    const AI_TAB_KEYS = ['connection', 'execution', 'billing', 'prompt', 'pricing']
    const { activeTab, setActiveTab } = useQuerySyncedTab(AI_TAB_KEYS, 'connection')
    const parsedSavedSnapshot = computed(() => {
      if (!savedConfigSnapshot.value) return null
      try { return JSON.parse(savedConfigSnapshot.value) } catch { return null }
    })
    const fieldsDirty = fields => {
      const saved = parsedSavedSnapshot.value
      if (!saved) return false
      return fields.some(field => JSON.stringify(formState[field]) !== JSON.stringify(saved[field]))
    }
    const aiTabs = computed(() => [
      { key: 'connection', label: '连接与模型', dirty: fieldsDirty(['enabled', 'baseUrl', 'apiKey', 'model', 'backupModel', 'manualModelsText']) },
      { key: 'execution', label: '执行预算与压缩', dirty: fieldsDirty(['maxAISearchModelCalls', 'maxAISearches', 'maxAISearchRetries', 'maxAIWebReads', 'imageOCREnabled', 'contextCompressionEnabled', 'contextCompressionOrder', 'contextCompressionTriggerPercent', 'contextCompressionTargetPercent', 'contextCompressionMaxAttempts']) },
      { key: 'billing', label: '计费策略与工具单价', dirty: billingConfigJsonDirty.value || fieldsDirty(['searchPricePerCall', 'webReadPricePerCall', 'imageOCRPricePerCall', 'aiBillingStrategy', 'enableAIStagedTokenBilling', 'smoothAIStagedTokenMultiplier', 'stagedTokenMultiplierPoints', 'progressiveBillingConfig']) },
      { key: 'prompt', label: 'Prompt 设置', dirty: fieldsDirty(['prompt']) },
      { key: 'pricing', label: '模型价格表', tag: '即时保存', tagTone: 'accent' },
    ])
    const pageNeedsConfigRead = ref(false)
    const configReadFailure = shallowRef(null)
    const configReadContext = ref(0)
    let configReadVersion = 0
    let retireAIPageDisplay = () => {}
    let refreshAIEntry = () => {}

    const priceRows = ref([])
    const providerCallEnabled = ref(null)
    const priceLoading = ref(false)
    // Only the price GET lane owns these states; config and modal save leases stay independent.
    const { currentUser } = useCurrentUserDisplay()
    const priceReadFailure = shallowRef(null)
    const priceReadConfirmed = ref(false)
    const priceReadContext = ref(0)
    let priceReadAlive = true
    let priceReadEpoch = 0
    let priceReadRetired = false
    const pricePrincipal = user => JSON.stringify([currentUserIdentity(user), String(user?.role || '').trim().toLowerCase(), String(user?.status || '')])
    let priceReadPrincipal = pricePrincipal(currentUser.value)
    let priceReadLogoutEpoch = getCurrentUserLogoutEpoch()
    const retirePriceRead = () => {
      priceReadEpoch += 1
      priceReadContext.value += 1
      priceReadFailure.value = null
      priceReadConfirmed.value = false
      priceLoading.value = false
      priceRows.value = []
    }
    watch(currentUser, user => {
      const next = pricePrincipal(user), logout = getCurrentUserLogoutEpoch()
      if (next === priceReadPrincipal && logout === priceReadLogoutEpoch) return
      priceReadPrincipal = next
      priceReadLogoutEpoch = logout
      priceReadRetired = !currentUserIdentity(user) || !isAdminUser(user) || user?.status === 'disabled'
      retirePriceRead()
      retireAIPageDisplay()
      refreshAIEntry()
    }, { flush: 'sync' })
    // Unknown initial cache does not replace server authorization or suppress the original first GET.
    const canReadPrices = () => priceReadAlive && !priceReadRetired
    const syncPriceReadPrincipal = () => {
      getStoredCurrentUser()
      return pricePrincipal(currentUser.value)
    }
    const capturePriceReadOwner = () => {
      const epoch = priceReadEpoch, principal = priceReadPrincipal, logout = priceReadLogoutEpoch
      return () => {
        // Inspect actual storage as well as the reactive display before a late callback publishes.
        const current = syncPriceReadPrincipal()
        return canReadPrices() && epoch === priceReadEpoch && principal === current && logout === getCurrentUserLogoutEpoch()
      }
    }
    // Render entries capture the producer, never the principal present when an old callback fires.
    const canUseAIPage = () => {
      syncPriceReadPrincipal()
      const user = currentUser.value
      return canReadPrices() && Boolean(currentUserIdentity(user)) && isAdminUser(user) && user?.status !== 'disabled'
    }
    const canUseConfigActions = () => canUseAIPage() && !pageNeedsConfigRead.value
    const captureAIPageOwner = () => capturePriceReadOwner()
    const makeAIEntry = () => {
      const owns = captureAIPageOwner()
      const isCurrent = () => owns() && canUseAIPage()
      return {
        epoch: priceReadEpoch, isCurrent,
        bind: (fn, ...args) => (...events) => isCurrent() ? fn(...args, ...events) : undefined,
        guardNative: event => {
          if (isCurrent()) return
          event.preventDefault()
          event.stopImmediatePropagation()
        },
      }
    }
    const aiEntry = shallowRef(makeAIEntry())
    refreshAIEntry = () => { aiEntry.value = makeAIEntry() }
    const ownedConfirmations = new Set()
    const openAIConfirmation = (options, owns = captureAIPageOwner()) => {
      if (!owns() || !canUseAIPage()) return
      let modal
      const guarded = callback => (...args) => {
        if (!owns()) return
        callback?.(...args)
      }
      modal = Modal.confirm({
        ...options, focusTriggerAfterClose: false,
        onOk: guarded(options.onOk), onCancel: guarded(options.onCancel),
        afterClose: () => { ownedConfirmations.delete(modal); options.afterClose?.() },
      })
      ownedConfirmations.add(modal)
      return modal
    }
    const capabilitySession = ref(0)
    let capabilityGeneration = 0
    watch(capabilityModalVisible, open => {
      capabilityGeneration += 1
      if (open) capabilitySession.value += 1
      searchEngineLoading.value = false
      if (!capabilityModalVisible.value) {
        searchEngineInfo.value = null
        usageInfo.value = null
        capabilityError.value = ''
      }
    }, { flush: 'sync' })
    const isCurrentConfigReadFailure = (failure, context) => canReadPrices()
      && failure === configReadFailure.value && context === configReadContext.value
    const requestOwnedRouteLeave = to => {
      const owns = captureAIPageOwner()
      const decision = requestRouteLeave(to)
      return decision && typeof decision.then === 'function'
        ? decision.then(allow => owns() ? allow : false) : decision
    }

    const isCurrentModelFetchFailure = (failure, context) => canUseConfigActions()
      && failure === modelFetchFailure.value && context === modelFetchContext.value
      && priceReadLogoutEpoch === getCurrentUserLogoutEpoch()
      && priceReadPrincipal === syncPriceReadPrincipal()
    const isCurrentPriceReadFailure = (failure, context) => canReadPrices()
      && failure === priceReadFailure.value && context === priceReadContext.value
      && priceReadLogoutEpoch === getCurrentUserLogoutEpoch()
      && priceReadPrincipal === syncPriceReadPrincipal()
    onBeforeUnmount(() => {
      priceReadAlive = false
      retirePriceRead()
      retireAIPageDisplay()
      refreshAIEntry()
    })
    const priceSaving = ref(false)
    const priceResetting = ref(false)
    const priceModalVisible = ref(false)
    const priceDialogSession = ref(0)
    let priceSaveDisplayAlive = true
    let priceSaveDisplayGeneration = 0
    const invalidatePriceSaveDisplay = () => {
      priceSaveDisplayGeneration += 1
      priceSaving.value = false
    }
    watch(priceModalVisible, open => {
      invalidatePriceSaveDisplay()
      if (!open) priceDialogSession.value += 1
    }, { flush: 'sync' })
    let priceSaveDisplayOwner = () => false
    const capturePriceSaveDisplayContext = () => {
      priceSaveDisplayOwner = capturePriceReadOwner()
      return ++priceSaveDisplayGeneration
    }
    const canPublishPriceSaveDisplay = ticket => (
      priceSaveDisplayAlive && priceModalVisible.value && ticket === priceSaveDisplayGeneration && priceSaveDisplayOwner()
    )
    onBeforeUnmount(() => {
      priceSaveDisplayAlive = false
      invalidatePriceSaveDisplay()
    })
    const priceForm = reactive({
      id: null,
      modelName: '',
      displayName: '',
      contextWindowTokens: 0,
      inputPrice: 0,
      cachedPrice: 0,
      cacheWritePrice: 0,
      outputPrice: 0,
      multiplier: 1,
      remark: '',
    })

    const dialogEntry = session => computed(() => {
      const page = aiEntry.value, ticket = session.value
      const isCurrent = () => page.isCurrent() && ticket === session.value
      return { isCurrent, bind: (fn, ...args) => (...events) => isCurrent() ? fn(...args, ...events) : undefined }
    })
    const priceDialogEntry = dialogEntry(priceDialogSession)
    const capabilityEntry = dialogEntry(capabilitySession)

    const modelOptions = computed(() => {
      return buildModelNameOptions(formState.manualModelsText)
    })
    const stagedPointError = computed(() => getStagedMultiplierPointsError(formState.stagedTokenMultiplierPoints))
    const stagedPointRowKey = createStagedPointRowKey()
    const progressiveBillingError = computed(() => getProgressiveBillingConfigError(formState.progressiveBillingConfig))
    const progressiveTierRowKey = createProgressiveTierRowKey()
    const progressiveTierStartAmounts = computed(() => calculateProgressiveTierStartAmounts(formState.progressiveBillingConfig))

    const usageRows = computed(() => normalizeUsageRows(usageInfo.value))
    const searchUsageRows = computed(() => usageRows.value.filter(item => /\/search\/(?:aggregate|engines)(?:\/|$)/i.test(item.path) && item.count > 0))
    const webReadUsageRows = computed(() => usageRows.value.filter(item => /\/web\/tomarkdown(?:\/|$)/i.test(item.path) && item.count > 0))
    const ocrUsageRows = computed(() => usageRows.value.filter(item => /\/image\/ocr(?:\/|$)/i.test(item.path) && item.count > 0))
    const usedUsageRows = computed(() => [...searchUsageRows.value, ...webReadUsageRows.value, ...ocrUsageRows.value])
    const searchEngineDetail = computed(() => {
      const response = searchEngineInfo.value
      if (!response?.engine || typeof response.engine !== 'object') return null
      return {
        engine: response.engine,
        limits: response.limits || {},
        features: Array.isArray(response.engine.features) ? response.engine.features : [],
        supportedParameters: Array.isArray(response.supported_parameters) ? response.supported_parameters : [],
      }
    })
    const usedCapabilityCards = computed(() => {
      const cards = []
      if (searchUsageRows.value.length) {
        const count = searchUsageRows.value.reduce((sum, item) => sum + item.count, 0)
        const engineAvailable = searchEngineInfo.value?.engine?.available
        cards.push({
          key: 'search',
          title: '联网搜索 API',
          status: searchEngineInfo.value ? (engineAvailable ? '可用' : '不可用') : '服务商有记录',
          color: searchEngineInfo.value ? (engineAvailable ? 'green' : 'red') : 'blue',
          detail: searchEngineInfo.value?.engine?.display_name || searchEngineInfo.value?.engine?.name || '服务商返回的搜索端点累计调用统计',
          count,
        })
      }
      if (webReadUsageRows.value.length) {
        const count = webReadUsageRows.value.reduce((sum, item) => sum + item.count, 0)
        cards.push({
          key: 'web-read',
          title: '网页转 Markdown API',
          status: '服务商有记录',
          color: 'green',
          detail: '服务商返回的异步网页读取端点累计调用统计',
          count,
        })
      }
      if (ocrUsageRows.value.length) {
        const count = ocrUsageRows.value.reduce((sum, item) => sum + item.count, 0)
        cards.push({
          key: 'image-ocr',
          title: '图片 OCR API',
          status: '服务商有记录',
          color: 'green',
          detail: '服务商返回的图片 OCR 端点累计调用统计',
          count,
        })
      }
      return cards
    })
    const usageColumns = [
      { title: '调用位置', dataIndex: 'path', key: 'path', width: 540 },
      { title: '调用次数', dataIndex: 'count', key: 'count', width: 120 },
    ]

    // 哪些已配置的模型还没有价格：用于页面提示，避免命中后按 0 元计费却无人察觉。
    const pricingGaps = computed(() => buildAIModelPricingGaps(formState, priceRows.value))
    const pricingKnown = computed(() => priceReadConfirmed.value && !priceLoading.value && !priceReadFailure.value)

    const stagedPointColumns = [
      { title: '总 token 起点', dataIndex: 'tokens', key: 'tokens', width: 220 },
      { title: '倍率', dataIndex: 'multiplier', key: 'multiplier', width: 190 },
      { title: '操作', dataIndex: 'action', key: 'action', width: 90 },
    ]
    const progressiveTierColumns = [
      { title: '起始基础费（元）', dataIndex: 'baseAmount', key: 'baseAmount', width: 180 },
      { title: '参考等效输入 Token', dataIndex: 'equivTokens', key: 'equivTokens', width: 160 },
      { title: '边际倍率', dataIndex: 'marginalMultiplier', key: 'marginalMultiplier', width: 170 },
      { title: '档位起点总价', dataIndex: 'startTotal', key: 'startTotal', width: 130 },
      { title: '操作', dataIndex: 'action', key: 'action', width: 80 },
    ]

    const loadConfig = (expectedSnapshot = currentConfigSnapshot.value, discardJson = null) => {
      if (!canReadPrices()) return
      const owns = captureAIPageOwner()
      const ticket = ++configReadVersion
      const isCurrentRead = () => owns() && ticket === configReadVersion
      configReadContext.value += 1
      configReadFailure.value = null
      tabLoading.value = true
      return getAISearchConfig().then(res => {
        if (!isCurrentRead()) return
        if (res?.status === 200 && res.data && typeof res.data === 'object' && !Array.isArray(res.data)) {
          const data = res?.data || {}
          const nextForm = { ...normalizeAIContextCompressionSettingsForRead(data) }
          nextForm.enabled = !!data.enabled
          nextForm.baseUrl = data.baseUrl || ''
          nextForm.apiKey = data.apiKey || ''
          nextForm.model = data.model || ''
          nextForm.backupModel = data.backupModel || ''
          nextForm.manualModelsText = buildModelNameText(data.manualModels || [])
          nextForm.prompt = data.prompt || ''
          nextForm.remark = data.remark || ''
          nextForm.temperature = data.temperature ?? 0
          nextForm.topP = data.topP ?? 0
          nextForm.maxAISearchModelCalls = normalizeAISearchBudget(data.maxAISearchModelCalls, DEFAULT_MAX_AI_SEARCH_MODEL_CALLS)
          nextForm.maxAISearches = normalizeAISearchBudget(data.maxAISearches, DEFAULT_MAX_AI_SEARCHES)
          nextForm.maxAISearchRetries = normalizeAISearchRetries(data.maxAISearchRetries, DEFAULT_MAX_AI_SEARCH_RETRIES)
          nextForm.searchPricePerCall = Number(data.searchPricePerCall ?? 0)
          nextForm.maxAIWebReads = normalizeAIWebReads(data.maxAIWebReads, DEFAULT_MAX_AI_WEB_READS)
          nextForm.webReadPricePerCall = Number(data.webReadPricePerCall ?? 0)
          nextForm.imageOCREnabled = data.imageOCREnabled === true
          nextForm.imageOCRPricePerCall = Number(data.imageOCRPricePerCall ?? 0)
          nextForm.aiBillingStrategy = resolveAIBillingStrategy(data)
          nextForm.enableAIStagedTokenBilling = !!data.enableAIStagedTokenBilling
          if (nextForm.aiBillingStrategy === AI_BILLING_STRATEGY_PROGRESSIVE) {
            nextForm.enableAIStagedTokenBilling = false
          }
          nextForm.smoothAIStagedTokenMultiplier = !!data.smoothAIStagedTokenMultiplier
          nextForm.stagedTokenMultiplierPoints = Array.isArray(data.stagedTokenMultiplierPoints) && data.stagedTokenMultiplierPoints.length
            ? data.stagedTokenMultiplierPoints.map(point => ({ tokens: String(point.tokens ?? 0), multiplier: Number(point.multiplier ?? 1) }))
            : DEFAULT_AI_STAGED_TOKEN_MULTIPLIER_POINTS.map(point => ({ ...point, tokens: String(point.tokens) }))
          nextForm.progressiveBillingConfig = cloneProgressiveBillingConfig(data.progressiveBillingConfig)
          savedCompressionOrder.value = [...nextForm.contextCompressionOrder]
          savedConfigSnapshot.value = JSON.stringify(nextForm)
          providerCallEnabled.value = typeof data.providerCallEnabled === 'boolean' ? data.providerCallEnabled : null
          if (currentConfigSnapshot.value === expectedSnapshot) {
            Object.assign(formState, nextForm)
            if (billingEditorMode.value === 'json' && (!billingConfigJsonDirty.value || billingConfigJsonText.value === discardJson)) {
              billingConfigJsonText.value = serializeAIBillingConfigJson(formState)
              billingConfigJsonDirty.value = false
              billingConfigJsonError.value = ''
            }
          }
          pageNeedsConfigRead.value = false
          configReadFailure.value = null
        } else {
          configReadFailure.value = ensureRequestFailure(res)
        }
      }).catch(error => {
        if (isCurrentRead()) configReadFailure.value = ensureRequestFailure(error)
      }).finally(() => {
        if (isCurrentRead()) tabLoading.value = false
      })
    }

    const loadAIModelPrices = () => {
      if (!canReadPrices()) return
      const owns = capturePriceReadOwner()
      priceReadContext.value += 1
      priceReadFailure.value = null
      priceReadConfirmed.value = false
      priceLoading.value = true
      return getAIModelPrices().then(res => {
        if (!owns()) return
        if (res?.status === 200 && Array.isArray(res.data)) {
          priceRows.value = res.data
          priceReadFailure.value = null
          priceReadConfirmed.value = true
        } else {
          priceReadFailure.value = ensureRequestFailure(res)
        }
      }).catch(error => {
        if (owns()) priceReadFailure.value = ensureRequestFailure(error)
      }).finally(() => {
        if (owns()) priceLoading.value = false
      })
    }
    const retryPriceRead = (failure, context) => {
      if (!priceLoading.value && isCurrentPriceReadFailure(failure, context)) return loadAIModelPrices()
    }

    const loadSearchEngineInfo = () => {
      if (!canUseConfigActions()) return
      const ownsPage = captureAIPageOwner()
      capabilityModalVisible.value = true
      const generation = ++capabilityGeneration
      const owns = () => ownsPage() && capabilityModalVisible.value && generation === capabilityGeneration
      searchEngineLoading.value = true
      capabilityError.value = ''
      searchEngineInfo.value = null
      usageInfo.value = null
      return Promise.allSettled([getUAPISearchEngines(), getUAPIUsageStatus()]).then(([engineResult, usageResult]) => {
        if (!owns()) return
        const errors = []
        if (engineResult.status === 'fulfilled' && engineResult.value?.status === 200) {
          searchEngineInfo.value = engineResult.value?.data || null
        } else {
          errors.push('搜索引擎状态获取失败')
        }
        if (usageResult.status === 'fulfilled' && usageResult.value?.status === 200) {
          usageInfo.value = usageResult.value?.data || null
        } else {
          errors.push('UAPI 端点使用统计获取失败')
        }
        capabilityError.value = errors.length ? `${errors.join('；')}，请检查 UApiPro 密钥或服务状态` : ''
      }).catch(() => {
        if (owns()) capabilityError.value = '深度思考能力获取失败，请检查 UApiPro 密钥或服务状态'
      }).finally(() => {
        if (owns()) searchEngineLoading.value = false
      })
    }

    // This factory captures authority/scalars, never the operation's response or form.
    const captureOCRFailureOwner = (owns, ticket, context) => () => owns()
      && ticket === ocrReadVersion
      && context === ocrCacheFailureContext.value
    const isCurrentOCRFailure = (failure, context) => ocrFailureOwner()
      && failure === ocrCacheFailure.value && context === ocrCacheFailureContext.value
    const loadAIOCRCacheStatus = () => {
      if (!canReadPrices()) return
      const owns = captureAIPageOwner(), ticket = ++ocrReadVersion
      clearOCRFailure(); ocrCacheError.value = ''; ocrCacheLoading.value = true
      const ownsFailure = captureOCRFailureOwner(owns, ticket, ocrCacheFailureContext.value)
      return getAIOCRCacheStatus({ errorFeedback: 'local' }).then(res => {
        if (!owns() || ticket !== ocrReadVersion) return
        if (res?.status !== 200 || !res.data || typeof res.data !== 'object') {
          ocrCacheError.value = '读取图片 OCR 缓存状态失败，请重试。'
          ocrFailureOwner = ownsFailure; ocrCacheFailure.value = projectOCRFailure(res); return
        }
        ocrCacheStatus.value = res.data
      }).catch(error => {
        if (!ownsFailure()) return
        ocrCacheError.value = '读取图片 OCR 缓存状态失败，请重试。'
        ocrFailureOwner = ownsFailure; ocrCacheFailure.value = projectOCRFailure(error)
      }).finally(() => { if (owns() && ticket === ocrReadVersion) ocrCacheLoading.value = false })
    }

    onMounted(() => {
      loadConfig()
      loadAIModelPrices()
      loadAIOCRCacheStatus()
    })

    const resetPriceForm = () => {
      priceForm.id = null
      priceForm.modelName = ''
      priceForm.displayName = ''
      priceForm.contextWindowTokens = 0
      priceForm.inputPrice = 0
      priceForm.cachedPrice = 0
      priceForm.cacheWritePrice = 0
      priceForm.outputPrice = 0
      priceForm.multiplier = 1
      priceForm.remark = ''
      delete priceForm.sort
    }

    // A controlled modal emits update:open before cancel; reset as part of that
    // same owned close, before the session invalidates the following cancel event.
    const setPriceModalOpen = open => {
      priceModalVisible.value = open
      if (!open) resetPriceForm()
    }
    const retryConfigRead = (failure, context) => {
      if (!tabLoading.value && isCurrentConfigReadFailure(failure, context)) return loadConfig()
    }
    retireAIPageDisplay = () => {
      ocrReadVersion += 1; clearOCRFailure()
      ocrCacheLoading.value = false; ocrCacheStatus.value = null; ocrCacheError.value = ''
      cancelPendingLeave()
      const confirmations = [...ownedConfirmations]
      ownedConfirmations.clear()
      confirmations.forEach(modal => modal?.destroy())
      priceModalVisible.value = false
      invalidatePriceSaveDisplay()
      resetPriceForm()
      testModalVisible.value = false
      capabilityModalVisible.value = false
      capabilityGeneration += 1
      searchEngineLoading.value = false
      searchEngineInfo.value = null
      usageInfo.value = null
      capabilityError.value = ''
      fetchingModels.value = false
      modelFetchContext.value += 1
      modelFetchFailure.value = null
      saving.value = false
      priceResetting.value = false
      tabLoading.value = false
      configReadVersion += 1
      configReadContext.value += 1
      configReadFailure.value = null
      Object.assign(formState, JSON.parse(initialConfigSnapshot))
      billingEditorMode.value = 'form'
      billingConfigJsonText.value = ''
      billingConfigJsonDirty.value = false
      billingConfigJsonError.value = ''
      savedCompressionOrder.value = [...formState.contextCompressionOrder]
      savedConfigSnapshot.value = currentConfigSnapshot.value
      providerCallEnabled.value = null
      pageNeedsConfigRead.value = true
    }

    return {
      sectionIds,
      advancedLimits,
      currentConfigSnapshot, savedConfigSnapshot, hasUnsavedChanges, requestRouteLeave: requestOwnedRouteLeave,
      aiEntry, setPriceModalOpen, priceDialogEntry, priceDialogSession, capabilityEntry, capabilitySession, canUseAIPage, canUseConfigActions, captureAIPageOwner, openAIConfirmation,
      pageNeedsConfigRead, configReadFailure, configReadContext, isCurrentConfigReadFailure, retryConfigRead,
      modalLabelCol: { style: { width: '110px' } },
      modalWrapperCol: { span: 16 },
      tabLoading,
      saving,
      fetchingModels,
      modelFetchFailure, modelFetchContext, isCurrentModelFetchFailure,
      searchEngineLoading,
      searchEngineInfo,
      searchEngineDetail,
      capabilityModalVisible,
      capabilityError,
      capabilityLoading: searchEngineLoading,
      usageInfo,
      usageRows,
      usedUsageRows,
      usedCapabilityCards,
      searchUsageRows,
      webReadUsageRows,
      usageColumns,
      testModalVisible,
      savedCompressionOrder,
      fixedTemperatureText,
      fixedTopPText,
      formState,
      MIN_AI_SEARCH_MODEL_CALLS,
      MIN_AI_SEARCHES,
      MIN_AI_SEARCH_RETRIES,
      MIN_AI_WEB_READS,
      parseIntegerInput,
      modelOptions,
      priceRows,
      providerCallEnabled,
      priceLoading,
      priceReadFailure,
      priceReadConfirmed,
      priceReadContext,
      isCurrentPriceReadFailure,
      retryPriceRead,
      priceSaving,
      priceResetting,
      priceModalVisible,
      invalidatePriceSaveDisplay,
      capturePriceSaveDisplayContext,
      canPublishPriceSaveDisplay,
      priceForm,
      ocrCacheLoading,
      ocrCacheStatus,
      ocrCacheError, ocrCacheFailure, ocrCacheFailureContext, isCurrentOCRFailure,
      stagedPointColumns,
      stagedPointError,
      stagedPointRowKey,
      progressiveTierColumns,
      progressiveBillingError,
      progressiveTierRowKey,
      progressiveTierStartAmounts,
      billingEditorMode,
      billingConfigJsonText,
      billingConfigJsonDirty,
      billingConfigJsonError,
      pricingGaps,
      pricingKnown,
      isModelPriced,
      loadConfig,
      loadAIModelPrices,
      loadSearchEngineInfo,
      loadAIOCRCacheStatus,
      activeTab,
      setActiveTab,
      aiTabs,
      resetPriceForm,
    }
  },
  // The agreement/session gate can unmount this page between Vue Router
  // collecting the guard and invoking it. Only a live page owns a draft.
  beforeRouteLeave(to) { return !this || this.requestRouteLeave(to) },
  methods: {
    sumTableColumnWidths,
    handleLoad() {
      if (!this.canUseAIPage()) return
      const owns = this.captureAIPageOwner()
      const snapshot = this.currentConfigSnapshot
      const discardJson = this.billingConfigJsonDirty ? this.billingConfigJsonText : null
      const refresh = () => {
        if (!owns() || this.currentConfigSnapshot !== snapshot) return
        this.loadConfig(snapshot, discardJson)
        this.loadAIModelPrices()
        this.loadAIOCRCacheStatus()
      }
      if (!this.hasUnsavedChanges) { refresh(); return }
      this.openAIConfirmation({
        title: '有未保存的更改，确认刷新？', content: '刷新将放弃当前未保存的编辑，并重新加载配置和模型价格。',
        okText: '放弃并刷新', cancelText: '保留编辑', onOk: refresh,
      }, owns)
    },
    openOCRCachePage() { if (this.canUseAIPage()) return this.$router.push('/ocr-cache') },
    openSearchAccountConfigPage() { if (this.canUseAIPage()) return this.$router?.push('/search-account-config') },
    formatAIOCRCacheTime(value) {
      if (!value) return '暂无'
      const date = new Date(value)
      return Number.isNaN(date.getTime()) ? '暂无' : date.toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' })
    },
    selectModel(model) {
      if (!this.canUseAIPage()) return
      this.formState.model = model
    },
    handleFetchModels() {
      if (!this.canUseConfigActions() || this.fetchingModels) return
      const owns = this.captureAIPageOwner()
      const params = {}
      const currentBaseUrl = trimBaseUrl(this.formState.baseUrl)
      const currentApiKey = String(this.formState.apiKey || '').trim()
      const currentManualModelsText = this.formState.manualModelsText
      if (currentBaseUrl) params.url = currentBaseUrl
      if (currentApiKey) params.key = currentApiKey
      this.modelFetchContext += 1
      this.modelFetchFailure = null
      this.fetchingModels = true
      return getAISearchModels(params).then(res => {
        if (!owns()) return
        if (res?.status !== 200) {
          this.modelFetchFailure = ensureRequestFailure(res)
          message.error('获取 AI 模型列表失败')
          return
        }
        if (trimBaseUrl(this.formState.baseUrl) !== currentBaseUrl ||
          String(this.formState.apiKey || '').trim() !== currentApiKey ||
          this.formState.manualModelsText !== currentManualModelsText) {
          message.info('连接或模型列表已修改，已保留当前草稿，请重新获取')
          return
        }
        const remoteModels = Array.isArray(res?.data?.models) ? res.data.models : []
        const filteredRemoteModels = filterRemoteModelNames(remoteModels)
        this.formState.manualModelsText = buildModelNameText(filteredRemoteModels)
        message.success('已获取 ' + filteredRemoteModels.length + ' 个模型，保存后生效')
      }).catch(error => {
        if (!owns()) return
        this.modelFetchFailure = ensureRequestFailure(error)
        message.error('获取 AI 模型列表失败')
      }).finally(() => {
        if (owns()) this.fetchingModels = false
      })
    },
    submitSave(baseUrl, expectedOwner, expectedSnapshot) {
      if (!this.canUseConfigActions() || this.saving) return
      const owns = typeof expectedOwner === 'function' ? expectedOwner : this.captureAIPageOwner()
      if (!owns() || (expectedSnapshot !== undefined && this.currentConfigSnapshot !== expectedSnapshot)) return
      if (this.billingEditorMode === 'json' && this.billingConfigJsonDirty) {
        if (!this.applyBillingConfigJson({ silentSuccess: true })) {
          return
        }
      }
      const stagedPointError = getStagedMultiplierPointsError(this.formState.stagedTokenMultiplierPoints)
      if (stagedPointError) {
        message.error(stagedPointError)
        return
      }
      const progressiveError = getProgressiveBillingConfigError(this.formState.progressiveBillingConfig)
      if (progressiveError) {
        message.error(progressiveError)
        return
      }
      const maxAISearchModelCalls = Number(this.formState.maxAISearchModelCalls)
      const maxAISearches = Number(this.formState.maxAISearches)
      const maxAISearchRetries = Number(this.formState.maxAISearchRetries)
      const searchPricePerCall = Number(this.formState.searchPricePerCall)
      const maxAIWebReads = Number(this.formState.maxAIWebReads)
      const webReadPricePerCall = Number(this.formState.webReadPricePerCall)
      const imageOCRPricePerCall = Number(this.formState.imageOCRPricePerCall)
      if (!Number.isSafeInteger(maxAISearchModelCalls) || maxAISearchModelCalls < MIN_AI_SEARCH_MODEL_CALLS || maxAISearchModelCalls > MAX_AI_SEARCH_BUDGET) {
        message.error(`模型最大调用次数必须是 ${MIN_AI_SEARCH_MODEL_CALLS}～${MAX_AI_SEARCH_BUDGET} 的整数`)
        return
      }
      if (!Number.isSafeInteger(maxAISearches) || maxAISearches < MIN_AI_SEARCHES || maxAISearches > MAX_AI_SEARCH_BUDGET) {
        message.error(`联网搜索最大次数必须是 ${MIN_AI_SEARCHES}～${MAX_AI_SEARCH_BUDGET} 的整数`)
        return
      }
      if (!Number.isSafeInteger(maxAISearchRetries) || maxAISearchRetries < MIN_AI_SEARCH_RETRIES || maxAISearchRetries > MAX_AI_SEARCH_RETRIES) {
        message.error(`每轮重试次数必须是 ${MIN_AI_SEARCH_RETRIES}～${MAX_AI_SEARCH_RETRIES} 的整数`)
        return
      }
      if (!Number.isFinite(searchPricePerCall) || searchPricePerCall < 0) {
        message.error('联网搜索单价必须是大于或等于 0 的有效金额')
        return
      }
      if (!Number.isSafeInteger(maxAIWebReads) || maxAIWebReads < MIN_AI_WEB_READS || maxAIWebReads > MAX_AI_WEB_READS) {
        message.error(`网页读取次数必须是 ${MIN_AI_WEB_READS}～${MAX_AI_WEB_READS} 的整数`)
        return
      }
      if (!Number.isFinite(webReadPricePerCall) || webReadPricePerCall < 0) {
        message.error('网页读取单价必须是大于或等于 0 的有效金额')
        return
      }
      if (!Number.isFinite(imageOCRPricePerCall) || imageOCRPricePerCall < 0) {
        message.error('图片 OCR 单价必须是大于或等于 0 的有效金额')
        return
      }
      let payload
      try {
        payload = { ...buildAISearchConfigSavePayload(this.formState, baseUrl), ...buildAIContextCompressionSettings(this.formState) }
      } catch (error) {
        message.error(error.message)
        return
      }
      const submittedSnapshot = this.currentConfigSnapshot
      this.saving = true
      return updateAISearchConfig(payload).then(res => {
        if (!owns()) return
        if (res?.status === 200) {
          message.success('保存成功')
          this.savedConfigSnapshot = null
          this.loadConfig(submittedSnapshot)
          return
        }
        message.error(String(res?.message || res?.data?.message || '').trim() || '保存失败')
      }).catch(() => {
        if (owns()) message.error('保存失败')
      }).finally(() => {
        if (owns()) this.saving = false
      })
    },
    handleSave() {
      if (!this.canUseConfigActions() || this.saving) return
      const owns = this.captureAIPageOwner()
      const snapshot = this.currentConfigSnapshot
      const rawBaseUrl = this.formState.baseUrl || ''
      const trimmedBaseUrl = trimBaseUrl(rawBaseUrl)
      const completedBaseUrl = appendV1(rawBaseUrl)
      const submit = baseUrl => {
        if (!owns()) return
        if (this.currentConfigSnapshot !== snapshot) {
          message.warning('配置草稿已变化，请重新确认后保存')
          return
        }
        this.submitSave(baseUrl, owns, snapshot)
      }
      if (trimmedBaseUrl && !trimmedBaseUrl.endsWith('/v1')) {
        this.openAIConfirmation({
          title: '地址未包含 /v1',
          content: '可选补全为：' + completedBaseUrl + '。你可以继续补全保存，也可以保持原样保存。',
          okText: '补全后保存', cancelText: '保持原样',
          onOk: () => submit(completedBaseUrl), onCancel: () => submit(trimmedBaseUrl),
        }, owns)
        return
      }
      submit(trimmedBaseUrl)
    },
    addStagedMultiplierPoint() {
      if (!this.canUseAIPage()) return
      try {
        this.formState.stagedTokenMultiplierPoints = insertStagedMultiplierPoint(this.formState.stagedTokenMultiplierPoints)
      } catch (error) {
        message.warning(error?.message || '无法新增阶段节点')
      }
    },
    removeStagedMultiplierPoint(index) {
      if (!this.canUseAIPage()) return
      if (index === 0) {
        message.warning('首个 0 token 节点不能删除')
        return
      }
      if (this.formState.stagedTokenMultiplierPoints.length <= 1) {
        message.warning('阶段表至少需要保留首个 0 token 节点')
        return
      }
      this.formState.stagedTokenMultiplierPoints.splice(index, 1)
    },
    resetStagedMultiplierPoints() {
      if (!this.canUseAIPage()) return
      this.formState.stagedTokenMultiplierPoints = DEFAULT_AI_STAGED_TOKEN_MULTIPLIER_POINTS.map(point => ({ ...point, tokens: String(point.tokens) }))
    },
    selectBillingStrategy(strategy) {
      if (!this.canUseAIPage() || this.billingConfigJsonDirty) return
      const normalized = resolveAIBillingStrategy({ aiBillingStrategy: strategy })
      this.formState.aiBillingStrategy = normalized
      this.formState.enableAIStagedTokenBilling = normalized === AI_BILLING_STRATEGY_STAGED
      if (this.billingEditorMode === 'json') {
        this.billingConfigJsonText = serializeAIBillingConfigJson(this.formState)
        this.billingConfigJsonDirty = false
        this.billingConfigJsonError = ''
      }
    },
    switchBillingEditorMode(mode) {
      if (!this.canUseAIPage()) return
      if (mode === 'json') {
        this.billingConfigJsonText = serializeAIBillingConfigJson(this.formState)
        this.billingConfigJsonDirty = false
        this.billingConfigJsonError = ''
        this.billingEditorMode = 'json'
        return
      }
      if (this.billingEditorMode === 'json' && this.billingConfigJsonDirty) {
        if (!this.applyBillingConfigJson({ silentSuccess: true })) {
          return
        }
      }
      this.billingConfigJsonError = ''
      this.billingEditorMode = 'form'
    },
    handleBillingJsonInput(value) {
      if (!this.canUseAIPage()) return
      this.billingConfigJsonText = String(value ?? '')
      this.billingConfigJsonDirty = true
      const result = parseAIBillingConfigJson(this.billingConfigJsonText, this.formState)
      this.billingConfigJsonError = result.ok ? '' : result.error
    },
    syncBillingJsonFromForm() {
      if (!this.canUseAIPage()) return
      this.billingConfigJsonText = serializeAIBillingConfigJson(this.formState)
      this.billingConfigJsonDirty = false
      this.billingConfigJsonError = ''
    },
    applyBillingConfigJson(options = {}) {
      if (!this.canUseAIPage()) return false
      const result = parseAIBillingConfigJson(this.billingConfigJsonText, this.formState)
      if (!result.ok) {
        this.billingConfigJsonError = result.error
        message.error(result.error)
        return false
      }
      const { patch } = result
      this.formState.aiBillingStrategy = patch.aiBillingStrategy
      this.formState.enableAIStagedTokenBilling = patch.enableAIStagedTokenBilling
      if (patch.progressiveBillingConfig) {
        this.formState.progressiveBillingConfig = cloneProgressiveBillingConfig(patch.progressiveBillingConfig)
      }
      if (typeof patch.smoothAIStagedTokenMultiplier === 'boolean') {
        this.formState.smoothAIStagedTokenMultiplier = patch.smoothAIStagedTokenMultiplier
      }
      if (patch.stagedTokenMultiplierPoints) {
        this.formState.stagedTokenMultiplierPoints = patch.stagedTokenMultiplierPoints
      }
      this.billingConfigJsonText = serializeAIBillingConfigJson(this.formState)
      this.billingConfigJsonDirty = false
      this.billingConfigJsonError = ''
      if (!options?.silentSuccess) {
        message.success('已导入 JSON 计费配置，点击「保存配置」生效')
      }
      return true
    },
    async copyBillingConfigJson() {
      if (!this.canUseAIPage()) return
      if (this.billingEditorMode === 'json' && this.billingConfigJsonDirty) {
        if (!this.applyBillingConfigJson({ silentSuccess: true })) {
          return
        }
      }
      const payload = serializeAIBillingConfigJson(this.formState)
      try {
        if (navigator?.clipboard?.writeText) {
          await navigator.clipboard.writeText(payload)
          message.success('已复制当前计费配置 JSON')
          return
        }
        message.warning('当前浏览器不支持自动复制，请切换至 JSON 模式手动复制')
      } catch {
        message.warning('复制失败，请切换至 JSON 模式手动复制')
      }
    },
    updateProgressiveMinFee(value) {
      if (!this.canUseAIPage()) return
      this.formState.progressiveBillingConfig.minFee = value
    },
    addProgressiveBillingTier() {
      if (!this.canUseAIPage()) return
      this.formState.progressiveBillingConfig.tiers = insertProgressiveBillingTier(this.formState.progressiveBillingConfig.tiers)
    },
    removeProgressiveBillingTier(index) {
      if (!this.canUseAIPage()) return
      if (index === 0) {
        message.warning('首个 0 元基础费档位不能删除')
        return
      }
      if (this.formState.progressiveBillingConfig.tiers.length <= 1) {
        message.warning('分段边际累进配置至少需要保留首个 0 元基础费档位')
        return
      }
      this.formState.progressiveBillingConfig.tiers.splice(index, 1)
    },
    resetProgressiveBillingConfig() {
      if (!this.canUseAIPage()) return
      this.formState.progressiveBillingConfig = cloneProgressiveBillingConfig(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG)
    },
    formatEquivInputTokens(baseAmount) {
      const value = Number(baseAmount)
      if (!Number.isFinite(value) || value < 0) return '-'
      const tokens = Math.round((value * 1_000_000) / 2)
      return `${tokens.toLocaleString('zh-CN')} Token`
    },
    formatProgressivePreviewAmount,
    handleOpenTestDialog() {
      if (!this.canUseConfigActions()) return
      this.testModalVisible = true
    },
    updatePromptForm(nextValue) {
      if (!this.canUseAIPage()) return
      Object.assign(this.formState, nextValue)
    },
    updateAdvancedForm(nextValue) {
      if (!this.canUseAIPage()) return
      Object.assign(this.formState, nextValue)
    },
    updateConnectionForm(nextValue) {
      if (!this.canUseAIPage()) return
      Object.assign(this.formState, nextValue)
    },
    updatePriceForm(nextValue) {
      if (!this.canUseAIPage()) return
      Object.assign(this.priceForm, nextValue)
    },
    openPriceModal(record) {
      if (!this.canUseAIPage()) return
      this.priceDialogSession += 1
      this.invalidatePriceSaveDisplay()
      if (record) {
        this.priceForm.id = record.id
        this.priceForm.modelName = record.modelName || ''
        this.priceForm.displayName = record.displayName || ''
        this.priceForm.contextWindowTokens = record.contextWindowTokens
        this.priceForm.inputPrice = Number(record.inputPrice || 0)
        this.priceForm.cachedPrice = Number(record.cachedPrice || 0)
        this.priceForm.cacheWritePrice = Number(record.cacheWritePrice || 0)
        this.priceForm.outputPrice = Number(record.outputPrice || 0)
        this.priceForm.multiplier = Number(record.multiplier || 1)
        this.priceForm.remark = record.remark || ''
        if (Object.prototype.hasOwnProperty.call(record, 'sort') && record.sort !== undefined) {
          this.priceForm.sort = record.sort
        } else {
          delete this.priceForm.sort
        }
      } else {
        this.resetPriceForm()
      }
      this.priceModalVisible = true
    },
    // 从「默认模型未配置价格」提示直接跳到新增价格，并预填模型名。
    openPriceModalForConfiguredModel() {
      if (!this.canUseAIPage()) return
      this.priceDialogSession += 1
      this.invalidatePriceSaveDisplay()
      const modelName = String(this.pricingGaps?.configuredModel || this.formState.model || '').trim()
      this.openPriceModalForModel(modelName)
    },
    openPriceModalForModel(modelName) {
      const normalizedModelName = String(modelName || '').trim()
      if (!normalizedModelName) return
      this.setActiveTab('pricing')
      this.resetPriceForm()
      this.priceForm.modelName = normalizedModelName
      this.priceForm.displayName = normalizedModelName
      this.priceModalVisible = true
    },
    closePriceModal() {
      if (!this.canUseAIPage()) return
      this.priceModalVisible = false
      this.resetPriceForm()
    },
    handleSaveModelPrice() {
      if (!this.canUseAIPage() || this.priceSaving) return
      const displayTicket = this.capturePriceSaveDisplayContext()
      if (!this.canPublishPriceSaveDisplay(displayTicket)) return
      let payload
      try {
        payload = buildAIModelPriceSavePayload(this.priceForm)
      } catch (error) {
        message.warning(error.message)
        return
      }
      this.priceSaving = true
      const action = payload.id ? updateAIModelPrice(payload) : createAIModelPrice(payload)
      action.then(res => {
        if (!this.canPublishPriceSaveDisplay(displayTicket)) return
        if (res?.status === 200) {
          message.success('保存成功')
          this.closePriceModal()
          this.loadAIModelPrices()
          return
        }
        message.error(String(res?.message || res?.data?.message || '').trim() || '保存失败')
      }).catch(() => {
        if (!this.canPublishPriceSaveDisplay(displayTicket)) return
        message.error('保存失败')
      }).finally(() => {
        if (!this.canPublishPriceSaveDisplay(displayTicket)) return
        this.priceSaving = false
      })
    },
    handleDeleteModelPrice(record) {
      if (!this.canUseAIPage()) return
      const owns = this.captureAIPageOwner()
      const payload = { id: record.id }
      return deleteAIModelPrice(payload).then(res => {
        if (!owns()) return
        if (res?.status === 200) {
          message.success('删除成功')
          this.loadAIModelPrices()
          return
        }
        message.error(String(res?.message || res?.data?.message || '').trim() || '删除失败')
      }).catch(() => {
        if (owns()) message.error('删除失败')
      })
    },
    handleResetModelPrices() {
      if (!this.canUseAIPage() || this.priceResetting) return
      const owns = this.captureAIPageOwner()
      this.priceResetting = true
      return resetAIModelPrices().then(res => {
        if (!owns()) return
        if (res?.status === 200) {
          message.success('已恢复内置默认价格表')
          this.loadAIModelPrices()
          return
        }
        message.error(String(res?.message || res?.data?.message || '').trim() || '恢复默认失败')
      }).catch(() => {
        if (owns()) message.error('恢复默认失败')
      }).finally(() => {
        if (owns()) this.priceResetting = false
      })
    }
  }
})
</script>

<style scoped>
.ai-tab-panel {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.ai-section:focus-visible,
.pricing-grid:focus-visible {
  outline: 2px solid var(--primary);
  outline-offset: 3px;
}

.ai-section,
.pricing-grid {
  scroll-margin-top: 24px;
}

.ai-config-form { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
/* 注意：.console-form-grid / .full-width / .model-editor / .fetch-btn /
 * .model-tags / .unit-label / .switch-description 这七条**已移出本文件**。
 *
 * 原因：这些类只出现在三个子 section（AIConnectionModelSection /
 * AIAdvancedSettingsSection / AIPromptSettingsSection）的模板里，
 * 而本文件是 <style scoped> —— scoped 规则会编译成 `.x[data-v-本组件]`，
 * 子组件模板里的元素带的是各自的 data-v，永远匹配不到，等于一行都没生效。
 * 当初正是「以为父组件样式能兜住子组件」，才导致 .full-width 失效、
 * .console-form-grid 没有 display:grid，整页两列布局塌成单列 —— 即用户报的 UI 错位。
 * 现在这些规则各自跟着自己的组件走（见各 section 的 <style scoped>）。
 * 本文件模板里一次都没用到它们（已 grep 确认），所以删掉不留死代码。 */
.sub-card-title { color: var(--console-text); font-size: 15px; font-weight: 600; }
.hint { margin-top: 8px; color: var(--console-muted); font-size: 12px; line-height: 1.8; overflow-wrap: anywhere; }
.hint-warning, .multiplier-cell--custom { color: var(--console-warning); }
.multiplier-cell--custom { font-weight: 600; }
.pricing-grid { display: grid; gap: 16px; min-width: 0; }
.ocr-cache-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 16px; margin-top: 16px; }
.ocr-cache-stat { display: flex; align-items: center; gap: 10px; min-width: 0; }
.ocr-cache-stat__label { color: var(--console-muted); white-space: nowrap; }
.ocr-cache-stat > :last-child { overflow-wrap: anywhere; }
.staged-billing-settings {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 300px), 1fr));
  gap: 16px 32px;
  margin-top: 20px;
}
/* Keep each label and switch together. The description occupies its own full-width row. */
.staged-billing-settings :deep(.ant-form-item) { margin: 0; }
.staged-billing-settings :deep(.ant-form-item-row) { flex-flow: row nowrap; align-items: center; gap: 12px; }
.staged-billing-settings :deep(.ant-form-item-label) { flex: none; padding: 0; }
.staged-billing-settings :deep(.ant-form-item-control) { flex: none; width: auto; }
.staged-billing-settings .hint { margin-top: 4px; }
.staged-points-editor { container-type: inline-size; margin-top: 20px; padding-top: 20px; border-top: 1px solid var(--console-border); }
.staged-points-editor__header { margin-bottom: 16px; }
.billing-strategy-panel { padding: 16px; border: 1px solid var(--console-border); border-radius: 10px; background: var(--console-surface-muted); display: grid; grid-template-columns: minmax(0, 1fr); gap: 14px; }
.staged-points-editor__header, .billing-strategy-panel__header, .progressive-billing-editor__header, .billing-json-editor__toolbar {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.staged-points-editor__header > div:first-child,
.billing-strategy-panel__header > div:first-child,
.progressive-billing-editor__header > div:first-child { flex: 1 1 280px; min-width: 0; }
.billing-strategy-panel__selector { container-type: inline-size; }
.billing-strategy-panel__selector :deep(.ant-radio-group) { display: flex; flex-wrap: wrap; }
@container (max-width: 560px) {
  .billing-strategy-panel__selector :deep(.ant-radio-group) { gap: 8px; }
  .billing-strategy-panel__selector :deep(.ant-radio-button-wrapper) {
    width: 100%;
    height: auto;
    text-align: center;
    border-inline-start-width: 1px;
    border-radius: var(--radius-control);
  }
  .billing-strategy-panel__selector :deep(.ant-radio-button-wrapper::before) { display: none; }
}
.billing-json-editor { display: grid; gap: 8px; }
.billing-json-editor__label { color: var(--console-text); font-size: 13px; font-weight: 500; }
.billing-json-editor__textarea { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 12px; }
.progressive-billing-editor { display: grid; gap: 12px; container-type: inline-size; }
.billing-scroll-hint { display: none; font-size: 12px; color: var(--console-muted); }
@container (width < 500px) {
  .staged-points-editor .billing-scroll-hint { display: block; margin-bottom: 8px; }
}
@container (width < 720px) {
  .progressive-billing-editor .billing-scroll-hint { display: block; }
}
.progressive-min-fee-row { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.progressive-min-fee-row__label { color: var(--console-text); font-size: 13px; font-weight: 500; white-space: nowrap; }
.progressive-min-fee-row__hint { color: var(--console-muted); font-size: 12px; flex: 1 1 260px; }
.progressive-tier-preview { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; color: var(--console-muted); font-size: 12px; }
.sub-card-subtitle { margin-top: 6px; color: var(--console-muted); font-size: 13px; line-height: 1.7; overflow-wrap: anywhere; }
@media (max-width: 768px) {
  .ocr-cache-grid { grid-template-columns: minmax(0, 1fr); }
}
</style>
