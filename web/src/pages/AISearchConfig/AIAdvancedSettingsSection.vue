<template>
  <section :id="sectionId" class="console-panel ai-section" :aria-labelledby="`${sectionId}-heading`" tabindex="-1">
        <header class="section-heading ai-section-heading">
          <div>
            <h2 :id="`${sectionId}-heading`">{{ headingTitle }}</h2>
            <p class="section-description">{{ headingDescription }}</p>
          </div>
          <a-button v-if="showExecution" @click="$emit('view-capability')" :loading="searchEngineLoading">查看深度思考能力</a-button>
        </header>
        <div class="console-form-grid execution-grid">
      <template v-if="showExecution">
      <a-divider orientation="left" class="full-width">AI 搜索预算</a-divider>
      <a-form-item label="模型最大调用次数" :html-for="`${sectionId}-maxAISearchModelCalls`">
        <a-input-number :id="`${sectionId}-maxAISearchModelCalls`"
          :value="formValue.maxAISearchModelCalls" @update:value="updateField('maxAISearchModelCalls', $event)"
          :min="limits.minModelCalls"
          :max="limits.maxBudget"
          :precision="0"
          :step="1"
          :parser="integerParser"
          style="width: 180px"
        />
        <span class="unit-label">次</span>
        <div class="hint">每次 AI 搜索最多执行的模型逻辑轮次，默认 4 轮，范围 1～20 轮。同一轮内的失败重试不额外占用轮次，切换备用地址会占用一轮。每一轮提示中都会告知模型剩余调用次数。</div>
      </a-form-item>

      <a-form-item label="联网搜索最大次数" :html-for="`${sectionId}-maxAISearches`">
        <a-input-number :id="`${sectionId}-maxAISearches`"
          :value="formValue.maxAISearches" @update:value="updateField('maxAISearches', $event)"
          :min="limits.minSearches"
          :max="limits.maxBudget"
          :precision="0"
          :step="1"
          :parser="integerParser"
          style="width: 180px"
        />
        <span class="unit-label">次</span>
        <div class="hint">深度思考模式下，每次 AI 搜索最多调用搜索 API 的次数，默认 3 次，范围 1～20 次。每一轮模型调用前都会告知剩余搜索次数，最后一轮模型调用直接输出答案。</div>
      </a-form-item>

      <a-form-item label="每轮重试次数" :html-for="`${sectionId}-maxAISearchRetries`">
        <a-input-number :id="`${sectionId}-maxAISearchRetries`"
          :value="formValue.maxAISearchRetries" @update:value="updateField('maxAISearchRetries', $event)"
          :min="limits.minRetries"
          :max="limits.maxRetries"
          :precision="0"
          :step="1"
          :parser="integerParser"
          style="width: 180px"
        />
        <span class="unit-label">次</span>
        <div class="hint">每轮模型调用最多尝试的机会（包含首次调用），默认 3 次，范围 1～10 次。单次模型调用失败时会在本轮内自动重试，耗尽后才结束本轮。</div>
      </a-form-item>
      </template>

      <a-form-item v-if="showPricing" label="联网搜索单价（元/次）" :html-for="`${sectionId}-searchPricePerCall`">
        <a-input-number :id="`${sectionId}-searchPricePerCall`"
          :value="formValue.searchPricePerCall" @update:value="updateField('searchPricePerCall', $event)"
          :min="0"
          :precision="6"
          :step="0.01"
          style="width: 180px"
        />
        <span class="unit-label">元 / 次</span>
        <div class="hint">默认 0 元。每次成功完成联网搜索 API 调用都会单独记一条账单，单价为 0 时也会保留 0 元明细；命中本次 AI 搜索内的相同查询缓存不会重复计价。</div>
      </a-form-item>

      <a-alert v-if="showExecution" type="info" show-icon class="full-width" message="在「默认账号配置」中分别设置各题库的直接答题和 AI 检索权限、单价及每题调用上限。题库检索不占用联网搜索次数，脚本基价取本地题库直接单价。" />

      <a-divider v-if="showExecution" orientation="left" class="full-width">网页读取</a-divider>

      <a-form-item v-if="showExecution" label="网页读取次数" :html-for="`${sectionId}-maxAIWebReads`">
        <a-input-number :id="`${sectionId}-maxAIWebReads`"
          :value="formValue.maxAIWebReads" @update:value="updateField('maxAIWebReads', $event)"
          :min="limits.minWebReads"
          :max="limits.maxWebReads"
          :precision="0"
          :step="1"
          :parser="integerParser"
          style="width: 180px"
        />
        <span class="unit-label">次</span>
        <div class="hint">深度思考模式下，模型每次 AI 搜索最多调用网页读取工具的次数，默认 5 次，范围 1～20 次。普通模式仍保持原先的一次性回复，不会调用网页读取。</div>
      </a-form-item>

      <a-form-item v-if="showPricing" label="网页读取单价（元/次）" :html-for="`${sectionId}-webReadPricePerCall`">
        <a-input-number :id="`${sectionId}-webReadPricePerCall`"
          :value="formValue.webReadPricePerCall" @update:value="updateField('webReadPricePerCall', $event)"
          :min="0"
          :precision="6"
          :step="0.01"
          style="width: 180px"
        />
        <span class="unit-label">元 / 次</span>
        <div class="hint">默认 0 元。每次成功完成网页读取都会单独写入一条账单，单价为 0 时也保留 0 元明细；失败调用只进入诊断。</div>
      </a-form-item>

      <a-divider v-if="showExecution" orientation="left" class="full-width">图片识别</a-divider>
      <a-form-item v-if="showExecution" label="答题时辅助 OCR" :html-for="`${sectionId}-imageOCREnabled`">
        <a-switch :id="`${sectionId}-imageOCREnabled`" :checked="formValue.imageOCREnabled" @update:checked="updateField('imageOCREnabled', $event)" />
        <div class="hint">默认关闭，题图直接交给多模态模型。开启并配置有效的 UApiPro 密钥后，服务器还会将未命中缓存的题图发给 UApiPro 识别，供模型参考。此开关不影响手动测试和批量识别。</div>
      </a-form-item>

      <a-form-item v-if="showPricing" label="图片 OCR 单价（元/次）" :html-for="`${sectionId}-imageOCRPricePerCall`">
        <a-input-number :id="`${sectionId}-imageOCRPricePerCall`" :value="formValue.imageOCRPricePerCall" @update:value="updateField('imageOCRPricePerCall', $event)" :min="0" :precision="6" :step="0.01" style="width: 180px" />
        <span class="unit-label">元 / 次</span>
        <div class="hint">答题时每张成功识别的图片单独计费，命中缓存也计费。默认 0 元，仍保留账单明细。识别失败仅记录诊断信息。</div>
      </a-form-item>

      <template v-if="showExecution">
      <a-divider orientation="left" class="full-width">上下文压缩</a-divider>
      <a-form-item label="自动压缩上下文" :html-for="`${sectionId}-contextCompressionEnabled`" class="full-width">
        <a-switch :id="`${sectionId}-contextCompressionEnabled`" :checked="formValue.contextCompressionEnabled" @update:checked="updateField('contextCompressionEnabled', $event)" />
        <div class="hint">按模型价格表中的上下文窗口估算触发比例；未设置窗口时，仅在上游明确返回上下文超限后尝试。摘要会额外请求当前模型并按实际 Token 计费，不是零外呼的纯本地处理。压缩后会重新注入原题和系统规则，不将估算值当作精确 Token 数。</div>
      </a-form-item>
      <template v-if="formValue.contextCompressionEnabled">
        <a-form-item :html-for="`${sectionId}-contextCompressionOrder-entry`" class="full-width">
          <template #label><span :id="`${sectionId}-contextCompressionOrder-label`">压缩执行顺序</span></template>
          <AICompressionOrder :id-prefix="`${sectionId}-contextCompressionOrder`" :labelled-by="`${sectionId}-contextCompressionOrder-label`" :model-value="formValue.contextCompressionOrder" @update:model-value="updateField('contextCompressionOrder', $event)" />
          <div class="hint">按已保存顺序尝试服务器自动压缩、独立节点或本地模型摘要；本地模型摘要仍会外呼当前模型，并按实际 Token 计费。</div>
        </a-form-item>
        <a-form-item label="压缩触发比例" :html-for="`${sectionId}-contextCompressionTriggerPercent`">
          <a-input-number :id="`${sectionId}-contextCompressionTriggerPercent`" :value="formValue.contextCompressionTriggerPercent" @update:value="updateField('contextCompressionTriggerPercent', $event)" :min="50" :max="95" :precision="0" :step="1" style="width: 140px" />
          <span class="unit-label">%</span>
          <div class="hint">估算上下文达到窗口的此比例时触发，范围 50～95%。</div>
        </a-form-item>
        <a-form-item label="压缩目标比例" :html-for="`${sectionId}-contextCompressionTargetPercent`">
          <a-input-number :id="`${sectionId}-contextCompressionTargetPercent`" :value="formValue.contextCompressionTargetPercent" @update:value="updateField('contextCompressionTargetPercent', $event)" :min="10" :max="Math.max(10, Number(formValue.contextCompressionTriggerPercent) - 1)" :precision="0" :step="1" style="width: 140px" />
          <span class="unit-label">%</span>
          <div class="hint">至少 10%，且必须小于触发比例；保留原题和规则所需的空间。</div>
        </a-form-item>
        <a-form-item label="压缩最大尝试次数" :html-for="`${sectionId}-contextCompressionMaxAttempts`" class="full-width">
          <a-input-number :id="`${sectionId}-contextCompressionMaxAttempts`" :value="formValue.contextCompressionMaxAttempts" @update:value="updateField('contextCompressionMaxAttempts', $event)" :min="1" :precision="0" :step="1" :parser="integerParser" style="width: 140px" />
          <span class="unit-label">次</span>
          <div class="hint">填写正整数，含首次；独立压缩、服务器压缩测试和本地摘要各阶段按此次数尝试，长历史可分块摘要后归并。正常答题的服务器自动压缩与同次模型请求共用每轮重试次数；回退不重复已完成工具，实际模型用量均计入账单。</div>
        </a-form-item>
      </template>
      </template>

        </div>
      </section>
</template>

<script>
import { Divider } from 'ant-design-vue'
import AICompressionOrder from './AICompressionOrder.vue'
export default {
  components: { ADivider: Divider, AICompressionOrder },
  name: 'AIAdvancedSettingsSection',
  props: {
    sectionId: { type: String, required: true },
    formValue: { type: Object, required: true },
    limits: { type: Object, required: true },
    integerParser: { type: Function, required: true },
    searchEngineLoading: { type: Boolean, default: false },
    mode: { type: String, default: 'all' },
  },
  computed: {
    showExecution() {
      return this.mode !== 'pricing'
    },
    showPricing() {
      return this.mode !== 'execution'
    },
    headingTitle() {
      if (this.mode === 'execution') return '执行预算与压缩'
      if (this.mode === 'pricing') return '工具调用单价'
      return '高级能力'
    },
    headingDescription() {
      if (this.mode === 'execution') return '设置模型轮次、联网搜索、网页读取、辅助 OCR 与上下文压缩。'
      if (this.mode === 'pricing') return '设置联网搜索、网页读取与图片 OCR 单次调用计费，随顶部「保存配置」一并生效。'
      return '设置搜索预算、图片识别和上下文压缩。'
    },
  },
  emits: ['update:form-value', 'view-capability'],
  methods: {
    updateField(field, value) {
      this.$emit('update:form-value', { ...this.formValue, [field]: value })
    },
  },
}
</script>

<style scoped>
/* 直接 section 没有 ConsolePanel__body，内容间距由本组件负责；
 * 内部网格也不能依赖父组件的 scoped 样式。 */
.ai-section-heading {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 16px;
  flex-wrap: wrap;
  padding: 16px 24px;
  border-bottom: 1px solid var(--console-border);
}

.ai-section-heading h2 {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--console-text);
}

.ai-section-heading > * {
  min-width: 0;
  max-width: 100%;
}

.ai-section-heading :deep(.ant-btn) {
  height: auto;
  min-height: 32px;
  white-space: normal;
}

.section-description {
  margin: 4px 0 0;
  color: var(--console-muted);
  font-size: 13px;
  overflow-wrap: anywhere;
}

.console-form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  column-gap: 32px;
  row-gap: 8px;
  min-width: 0;
  padding: 24px;
}

.execution-grid > *,
.execution-grid :deep(.ant-form-item-control),
.execution-grid :deep(.ant-form-item-control-input),
.execution-grid :deep(.ant-form-item-control-input-content) {
  min-width: 0;
  max-width: 100%;
}

.execution-grid :deep(.ant-form-item-label > label) {
  height: auto;
  white-space: normal;
}

.execution-grid :deep(.ant-input-number) {
  max-width: 100%;
}

.full-width {
  grid-column: 1 / -1;
}

.unit-label {
  margin-left: 8px;
  color: var(--console-muted);
}

.hint {
  margin-top: 6px;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.6;
  overflow-wrap: anywhere;
}

@media (max-width: 768px) {
  .ai-section-heading {
    padding: 16px;
  }

  .console-form-grid {
    grid-template-columns: minmax(0, 1fr);
    padding: 16px;
  }
}
</style>
