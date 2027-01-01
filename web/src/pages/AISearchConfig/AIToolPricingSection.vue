<template>
  <section :id="sectionId" class="console-panel ai-section" :aria-labelledby="`${sectionId}-heading`" tabindex="-1">
    <header class="section-heading ai-section-heading">
      <div>
        <h2 :id="`${sectionId}-heading`">工具调用单价</h2>
        <p class="section-description">设置联网搜索、网页读取与图片 OCR 单次调用计费，修改后随顶部「保存配置」一并生效。</p>
      </div>
    </header>
    <div class="console-form-grid execution-grid">
      <a-form-item label="联网搜索单价（元/次）" :html-for="`${sectionId}-searchPricePerCall`">
        <a-input-number
          :id="`${sectionId}-searchPricePerCall`"
          :value="formValue.searchPricePerCall"
          :min="0"
          :precision="6"
          :step="0.01"
          style="width: 180px"
          @update:value="updateField('searchPricePerCall', $event)"
        />
        <span class="unit-label">元 / 次</span>
        <div class="hint">默认 0 元。每次成功完成联网搜索 API 调用都会单独记一条账单，单价为 0 时也会保留 0 元明细；命中本次 AI 搜索内的相同查询缓存不会重复计价。</div>
      </a-form-item>

      <a-form-item label="网页读取单价（元/次）" :html-for="`${sectionId}-webReadPricePerCall`">
        <a-input-number
          :id="`${sectionId}-webReadPricePerCall`"
          :value="formValue.webReadPricePerCall"
          :min="0"
          :precision="6"
          :step="0.01"
          style="width: 180px"
          @update:value="updateField('webReadPricePerCall', $event)"
        />
        <span class="unit-label">元 / 次</span>
        <div class="hint">默认 0 元。每次成功完成网页读取都会单独写入一条账单，单价为 0 时也保留 0 元明细；失败调用只进入诊断。</div>
      </a-form-item>

      <a-form-item label="图片 OCR 单价（元/次）" :html-for="`${sectionId}-imageOCRPricePerCall`">
        <a-input-number
          :id="`${sectionId}-imageOCRPricePerCall`"
          :value="formValue.imageOCRPricePerCall"
          :min="0"
          :precision="6"
          :step="0.01"
          style="width: 180px"
          @update:value="updateField('imageOCRPricePerCall', $event)"
        />
        <span class="unit-label">元 / 次</span>
        <div class="hint">答题时每张成功识别的图片单独计费，命中缓存也计费。默认 0 元，仍保留账单明细。识别失败仅记录诊断信息。</div>
      </a-form-item>
    </div>
  </section>
</template>

<script>
export default {
  name: 'AIToolPricingSection',
  props: {
    sectionId: { type: String, required: true },
    formValue: { type: Object, required: true },
  },
  emits: ['update:form-value'],
  methods: {
    updateField(field, value) {
      this.$emit('update:form-value', { ...this.formValue, [field]: value })
    },
  },
}
</script>

<style scoped>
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
.section-description {
  margin: 4px 0 0;
  color: var(--console-muted);
  font-size: 13px;
  overflow-wrap: anywhere;
}
.console-form-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 250px), 1fr));
  gap: 20px 28px;
  min-width: 0;
  padding: 24px;
}
.execution-grid :deep(.ant-form-item) { margin: 0; }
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
.unit-label {
  margin-left: 8px;
  white-space: nowrap;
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
  .ai-section-heading { padding: 16px; }
  .console-form-grid { grid-template-columns: minmax(0, 1fr); padding: 16px; }
}
</style>
