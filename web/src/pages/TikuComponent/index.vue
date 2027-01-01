<template>
  <div class="console-page tiku-page" :onInputCapture="questionEntry.guardNative"
       :onChangeCapture="questionEntry.guardNative" :onClickCapture="questionEntry.guardNative">
    <ConsolePageHeading title="题库管理" description="管理本地题目、答案和导入记录。">
      <template #actions><a-space wrap class="section-actions tiku-page-actions">
      <a-button type="primary" :disabled="!canUseQuestions()" :onClick="questionEntry.bind(showModal, { type: 0, question: '', options: '[]', answer: '[]' }, 2)"><FormOutlined />添加</a-button>
      <a-button :disabled="!canUseQuestions()" :onClick="questionEntry.bind(navigateToImport)"><DownloadOutlined />智能导入</a-button>
      <a-button :disabled="!canUseQuestions()" :onClick="questionEntry.bind(fetchData)" :loading="tabLoading">刷新</a-button>
      <TableColumnSettings :model-value="selectedColumnKeys" :options="columnOptions"
        :context-key="columnScopeKey" :priority-keys="columnPriorityKeys"
        :has-custom-order="hasCustomColumnOrder"
        v-on="{ 'update:modelValue': questionEntry.bind(setSelectedColumnKeys), 'update:order': questionEntry.bind(setOrderedColumnKeys), 'reset-order': questionEntry.bind(resetColumnOrder), reset: questionEntry.bind(resetColumns) }" />
      </a-space>
      </template>
    </ConsolePageHeading>
    <ConsoleSummaryGrid class="question-overview">
      <a-card :bordered="false" class="summary-card">
        <FileTextOutlined class="metric-icon" aria-hidden="true" />
        <a-statistic title="筛选结果题数" :value="metricsReady ? page.total : '—'" />
      </a-card>
      <a-card :bordered="false" class="summary-card">
        <CheckCircleOutlined class="metric-icon" aria-hidden="true" />
        <a-statistic title="当前页答案覆盖率" :value="metricsReady && data.length ? answerCoverage : '—'"
          :suffix="metricsReady && data.length ? '%' : ''" />
      </a-card>
    </ConsoleSummaryGrid>
    <a-alert v-if="!canUseQuestions()" type="warning" show-icon
             message="当前身份无题库管理权限，请使用管理员账号登录。" />

    <section class="console-panel filter-panel" :aria-labelledby="fieldId('filter-title')">
      <div class="section-heading filter-heading">
        <h2 :id="fieldId('filter-title')">筛选题目</h2>
        <a-button type="link" :disabled="!canUseQuestions()" :onClick="questionEntry.bind(resetFilters)">重置筛选</a-button>
      </div>
      <a-form layout="vertical" class="filter-form" :onSubmit="questionEntry.bind(onSearch)">
        <a-form-item label="题型" :html-for="fieldId('filter-type')">
          <a-select :id="fieldId('filter-type')" :disabled="!canUseQuestions()" :value="typeValue" v-on="{ 'update:value': questionEntry.bind(value => typeValue = value) }" show-search allow-clear placeholder="全部题型" :options="typeList" />
        </a-form-item>
        <a-form-item label="题干" :html-for="fieldId('filter-question')">
          <a-input :id="fieldId('filter-question')" :disabled="!canUseQuestions()" :value="searchValue.question" v-on="{ 'update:value': questionEntry.bind(value => searchValue.question = value) }" placeholder="搜索问题" />
        </a-form-item>
        <a-form-item label="课程" :html-for="fieldId('filter-course')">
          <a-select :id="fieldId('filter-course')" :disabled="!canUseQuestions()" :value="searchValue.courseName" v-on="{ 'update:value': questionEntry.bind(value => searchValue.courseName = value) }" show-search allow-clear placeholder="全部课程" :options="courses" />
        </a-form-item>
        <a-form-item label="来源" :html-for="fieldId('filter-source')">
          <a-select :id="fieldId('filter-source')" :disabled="!canUseQuestions()" :value="searchValue.source" v-on="{ 'update:value': questionEntry.bind(value => searchValue.source = value) }" allow-clear placeholder="全部来源" :options="sourceOptions" />
        </a-form-item>
        <a-form-item class="empty-answer-filter" label="答案状态：仅看无答案" :html-for="fieldId('filter-empty-answer')">
          <a-checkbox :id="fieldId('filter-empty-answer')" :disabled="!canUseQuestions()" :checked="searchValue.onlyShowEmptyAnswer" v-on="{ 'update:checked': questionEntry.bind(value => searchValue.onlyShowEmptyAnswer = value) }" />
        </a-form-item>
        <a-form-item class="search-action">
          <a-button type="primary" html-type="submit" :disabled="!canUseQuestions()" :aria-describedby="fieldId('filter-scope')"><SearchOutlined />搜索</a-button>
        </a-form-item>
      </a-form>
      <p v-if="canUseQuestions()" :id="fieldId('filter-scope')" class="filter-scope-hint" :class="{ pending: filtersPending }" aria-live="polite">
        {{ filtersPending ? '筛选改动尚未应用。翻页、刷新和全选仍使用上次搜索条件。' : '点击搜索后更新列表和跨页选择范围。' }}
      </p>
    </section>

    <div class="tiku-layout">
      <a-card :bordered="false" class="console-card console-panel tiku-table-card" :bodyStyle="style">
          <template #title>
            <div class="section-heading table-heading">
              <div class="question-result-heading">
                <h2>题目列表</h2>
                <p v-if="metricsReady" class="section-description">共 {{ page.total }} 道题目</p>
              </div>
            </div>
          </template>
          <RequestFailureAlert v-if="listFailure" :failure="listFailure" message="获取题目列表失败"
            :retryable="true" :busy="tabLoading" :context-key="listFailureContext" :is-current="isCurrentListFailure" :onRetry="questionEntry.bind(guardedRetryListFailure)" />
          <div class="question-bulk-actions" aria-label="题目批量操作">
          <a-alert
            v-if="page.total"
            type="info"
            show-icon
            class="selection-alert"
          >
            <template #message>
              <div class="selection-alert-content">
                <span aria-live="polite">{{ selectionSummary }}</span>
                <a-button
                  type="link"
                  size="small"
                  :disabled="allCurrentPageSelected"
                  :onClick="questionEntry.bind(handleSelectCurrentPage)"
                >
                  全选本页
                </a-button>
                <a-button
                  type="link"
                  size="small"
                  :disabled="!hasCurrentPageSelection"
                  :onClick="questionEntry.bind(handleClearCurrentPage)"
                >
                  取消本页选择
                </a-button>
                <a-button
                  type="link"
                  size="small"
                  :loading="selectAllLoading"
                  :disabled="allRowsSelected || selectAllLoading"
                  :onClick="questionEntry.bind(handleSelectAll)"
                >
                  全选所有页
                </a-button>
                <a-button
                  type="link"
                  size="small"
                  :disabled="!selectedRowKeys.length"
                  :onClick="questionEntry.bind(handleClearSelection)"
                >
                  取消全部选择
                </a-button>
              </div>
            </template>
          </a-alert>
          <div class="bulk-action-buttons">
            <a-button :disabled="!canUseQuestions() || !selectedRowKeys.length || bulkDeleteBusy" :onClick="questionEntry.bind(openBulkCourseModal)">批量编辑课程名</a-button>
            <a-button danger :loading="bulkDeleteBusy" :disabled="!canUseQuestions() || !selectedRowKeys.length || bulkDeleteBusy || bulkActionBusy" :onClick="questionEntry.bind(handleDeleteSelected)">批量删除</a-button>
          </div>
          </div>
          <ConsoleTableShell label="题库管理" class="question-results">
          <a-table :columns="visibleColumns" :data-source="data" :pagination="false" :row-key="record => record.id" table-layout="fixed"
                   :loading="tabLoading" :scroll="{ x: tableScrollX }" :row-selection="rowSelection">
            <template #bodyCell="{ column, record }">
              <a-tag v-if="column.key === 'type'" :color="record.type === 0 ? 'green' : record.type === 1 ? 'cyan' : 'orange'">
                {{ quesType[record.type] }}
              </a-tag>
              <OverflowTableText v-else-if="['question', 'answer', 'extra'].includes(column.key)"
                :text="column.key === 'answer' ? buildQuestionAnswerText(record) : record[column.key]"
                :expanded="isExpanded(record, column.key)" :onToggle="questionEntry.bind(toggleExpanded, record, column.key)" />
              <span v-else-if="column.key === 'source_name'">{{ getSourceNameText(record.source_name) }}</span>
              <div v-else-if="column.key === 'action'" class="row-actions">
                <a-button :disabled="!canViewQuestionDetail()" :onClick="questionDetailEntry.bind(openQuestionDetail, record)">详情</a-button>
                <a-button type="primary" ghost :onClick="questionEntry.bind(showModal, record, 1)">编辑</a-button>
                <a-button type="primary" ghost danger :onClick="questionEntry.bind(deleteQuestion, record.id)">删除</a-button>
              </div>
            </template>
            <template #emptyText>
              <a-empty v-if="!tabLoading && !listFailure && canUseQuestions()" description="暂无数据" />
              <p v-else class="hint" role="status">
                {{ !canUseQuestions() ? '题目列表尚未确认，请使用管理员账号登录。' : tabLoading ? '正在读取题目列表，请稍候。' : '暂时无法读取题目列表，请使用上方重试。' }}
              </p>
            </template>
          </a-table>
          </ConsoleTableShell>
          <a-pagination :onChange="questionEntry.bind(onChange)" :current="page.pageNo" :total="page.total" show-size-changer
                        :page-size-options="page.pageSizeOptions" :page-size="page.pageSize"
                        style="margin-top: 20px; text-align: right;"/>
      </a-card>
      <a-drawer v-if="questionDetailOwner" :key="questionDetailKey" :open="questionDetailOpen"
                :width="'min(720px, 100vw)'" :closable="false" :autofocus="false" :destroy-on-close="true"
                :body-style="{ overflowY: 'auto', overflowX: 'hidden' }"
                :onClose="questionDetailOwner.close" :onAfterOpenChange="questionDetailOwner.afterOpenChange">
        <template #title><span :id="fieldId('detail-title-' + questionDetailKey)">题目详情</span></template>
        <template #extra><a-button data-question-detail-close :onClick="questionDetailOwner.close">关闭详情</a-button></template>
        <div ref="questionDetailBody" class="question-detail-content">
          <p class="question-detail-hint">仅查看，不修改题目。</p>
          <section v-for="field in questionDetailFields" :key="field.key" class="question-detail-field">
            <h3>{{ field.label }}</h3>
            <template v-if="field.values">
              <ol v-if="field.values.length" class="question-detail-values">
                <li v-for="(value, index) in field.values" :key="index">{{ formatQuestionDetailValue(value) }}</li>
              </ol>
              <p v-else class="question-detail-hint">暂无{{ field.label }}</p>
              <details class="question-detail-raw">
                <summary>原始内容</summary>
                <pre>{{ field.text }}</pre>
              </details>
            </template>
            <pre v-else>{{ field.text }}</pre>
          </section>
        </div>
      </a-drawer>
      <a-modal
        :open="bulkCourseVisible"
        :wrap-props="{ 'aria-modal': true }"
        title="批量编辑课程名称"
        ok-text="保存"
        cancel-text="取消"
        :confirm-loading="bulkActionBusy"
        :focusTriggerAfterClose="false"
        :afterClose="bulkCourseOwner && bulkCourseOwner.afterClose"
        :onOk="bulkCourseOwner && bulkCourseOwner.bind(handleBulkCourseSubmit, bulkCourseOwner)"
        :onCancel="bulkCourseOwner && bulkCourseOwner.bind(closeBulkCourseModal, bulkCourseOwner)"
      >
        <a-form ref="bulkCourseDialogForm" :onInputCapture="bulkCourseOwner && bulkCourseOwner.guardNative"
                :onChangeCapture="bulkCourseOwner && bulkCourseOwner.guardNative">
          <a-form-item label="已选题目">
            <span>{{ selectedRowKeys.length }} 条</span>
          </a-form-item>
          <a-form-item label="课程名称" :html-for="fieldId('bulk-course')">
            <a-auto-complete
              :id="fieldId('bulk-course')"
              :value="bulkCourseName" v-on="{ 'update:value': bulkCourseOwner && bulkCourseOwner.bind(value => bulkCourseName = value) }"
              :options="bulkCourseCandidates"
              placeholder="请输入新的课程名称"
              style="width: 100%"
            >
              <a-input :aria-describedby="fieldId('bulk-course-hint')" />
            </a-auto-complete>
            <div :id="fieldId('bulk-course-hint')" class="bulk-course-hint">支持自由输入；若已存在相近课程名，会在下方显示候选项供快速填充。</div>
          </a-form-item>
        </a-form>
      </a-modal>
      <a-modal :key="questionDialogKey" :open="visible" title="详情内容" :wrap-props="{ 'aria-modal': true }" :onOk="questionDialogOwner && questionDialogOwner.bind(confirm, questionDialogOwner)"
               :onCancel="questionDialogOwner && questionDialogOwner.bind(closeQuestionModal, questionDialogOwner)" v-if="questionDialogMounted"
               :confirmLoading="questionSubmitLoading" :ok-button-props="{ disabled: questionWriteUnconfirmed }"
               :focusTriggerAfterClose="false" :afterClose="questionDialogAfterClose">
        <section v-if="questionWriteFailure" data-question-write-feedback>
          <RequestFailureAlert :failure="questionWriteFailure" :message="questionWriteFailureMessage"
            :context-key="questionWriteFailureContext" :is-current="isCurrentQuestionWriteFailure" />
          <a-button html-type="button" data-question-write-check :onClick="questionWriteCheck"
            :loading="tabLoading" :disabled="!isCurrentQuestionWriteFailure(questionWriteFailure, questionWriteFailureContext) || tabLoading">仅刷新列表核对</a-button>
          <p v-if="questionWriteUnconfirmed" class="hint">这里只读取当前筛选的题目列表，不能确认完整写入结果。请关闭弹窗核对，勿直接重复提交；重新打开编辑是一次新的手动操作。</p>
        </section>
        <a-form ref="questionDialogForm" :model="formData"
                :onInputCapture="questionDialogOwner && questionDialogOwner.guardNative"
                :onChangeCapture="questionDialogOwner && questionDialogOwner.guardNative">
          <a-form-item label="类型" :html-for="fieldId('editor-type-' + questionDialogKey)"
                       :validate-status="questionTypeError ? 'error' : undefined">
            <a-select ref="questionTypeControl" :id="fieldId('editor-type-' + questionDialogKey)" :value="formData.type"
                      v-on="{ 'update:value': questionDialogOwner && questionDialogOwner.bind(value => formData.type = value) }">
              <a-select-option v-for="(value, key) in quesType" :key="key" :value="parseInt(key)">
                {{ value }}
              </a-select-option>
            </a-select>
            <template v-if="questionTypeError" #help>
              <span :id="fieldId('editor-type-error-' + questionDialogKey)" role="alert">{{ questionTypeError }}</span>
            </template>
          </a-form-item>
          <a-form-item label="问题" :html-for="fieldId('editor-question-' + questionDialogKey)" class="margin_top">
            <a-textarea :id="fieldId('editor-question-' + questionDialogKey)" :value="formData.question" v-on="{ 'update:value': questionDialogOwner && questionDialogOwner.bind(value => formData.question = value) }"/>
          </a-form-item>
          <div v-if="isObjectiveQuestionType(formData.type)" class="margin_top">
            <a-form-item label="选项">
              <OptionBox :options="parseQuestionAnswerValues(formData.options)" :type="normalizeEditorQuestionType(formData.type)"
                         :answer="answer" ref="optionBox"/>
            </a-form-item>
          </div>
          <div v-else>
            <a-card :bordered="false" style="width: 100%; text-align: start;" :bodyStyle="style">
              <a-tabs default-active-key="1">
                <a-tab-pane tab="默认选项" key="1">
                  <AnswerBox :answer="answer" ref="answerBox"/>
                </a-tab-pane>
                <a-tab-pane tab="提交附件" key="2">
                  <div>
                    <a-upload-dragger name="file" multiple="true" show-upload-list="true"
                                      action='/api/upload?parentDir=myword' :before-upload="questionDialogOwner && questionDialogOwner.beforeUpload" :onChange="questionDialogOwner && questionDialogOwner.bind(handleChange)">
                      <p class="ant-upload-drag-icon">
                        <upload-outlined></upload-outlined>
                      </p>
                      <p class="ant-upload-text">点击或者拖动文件到该区域来上传</p>
                      <p class="ant-upload-hint">请不要上传敏感数据，银行卡号和密码，信用卡号有效期和安全码</p>
                    </a-upload-dragger>
                  </div>

                </a-tab-pane>
              </a-tabs>


            </a-card>
          </div>
        </a-form>
      </a-modal>
    </div>
    <QuestionTransferPanel v-if="canUseQuestions()" :key="principalKey" :selected-question-ids="selectedRowKeys" @imported="onTransferImportCompleted" />
  </div>
</template>

<script>
import {computed, defineComponent, onBeforeUnmount, ref, shallowRef, watch, useId} from 'vue';
import {useRouter} from 'vue-router';
import Swal from 'sweetalert2'
import {
  updateQuestions,
  delQuestions,
} from '@/api/TikuComponentApi'
import {
  CheckCircleOutlined,
  FileTextOutlined,
  FormOutlined,
  DownloadOutlined,
  SearchOutlined,
  UploadOutlined
} from '@ant-design/icons-vue';
import OptionBox from '../../components/OptionBox/index.vue'
import AnswerBox from '../../components/AnswerBox/index.vue'
import {useQuestionDetail} from './useQuestionDetail.mjs'
import {useQuestionSelection} from './useQuestionSelection.mjs'
import {questionFilter, useQuestionReads} from './useQuestionReads.mjs'
import {useQuestionEditor, questionEditorMethods} from './useQuestionEditor.mjs'
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import QuestionTransferPanel from './QuestionTransferPanel.vue'
import TableColumnSettings from '@/components/TableColumnSettings.vue'
import { useTableColumnPreferences } from '@/composables/useTableColumnPreferences.mjs'
import { useTablePaginationPreferences } from '@/composables/useTablePreferences.mjs'
import OverflowTableText from '@/components/OverflowTableText.vue'
import { useCurrentUserDisplay, isAdminUser } from '@/utils/currentUser'
import { currentUserIdentity } from '@/utils/currentUserScope'
import { useTableExpansion } from '@/composables/useTableExpansion.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'
import { buildQuestionAnswerText, parseQuestionAnswerValues, isObjectiveQuestionType, normalizeEditorQuestionType } from '@/utils/questionAnswerDisplay.mjs'
import { ARCHIVE_REASON_PRESETS, normalizeArchiveReason, validateArchiveReason } from '@/utils/questionArchiveReason.mjs'
import {questionType} from "@/utils/uitls";
import {message, Drawer} from "ant-design-vue";
import {
  buildQuestionBulkActionIds,
  buildQuestionBulkCourseUpdatePayload,
  buildQuestionCourseNameCandidates,
  buildQuestionSourceLabel,
} from '@/utils/topicOverviewHelpers.mjs';

const style = {
  padding: 'clamp(12px, 2vw, 20px)'
}
export default defineComponent({
  name: 'TikuComponent',
  setup() {
    const fieldIdPrefix = 'tiku-fields-' + useId()
    const fieldId = field => fieldIdPrefix + '-' + field
    const tabLoading = ref(false)
    const data = ref([])
    const page = ref({
      pageSizeOptions: ['10', '20', '50', '100'],
      pageNo: 1,
      pageSize: 10,
      total: 0
    })

    const typeValue = ref(null)
    const typeList = ref([])
    const courses = ref([])
    const bulkCourseVisible = ref(false)
    const bulkCourseName = ref('')
    const bulkActionBusy = ref(false)
    const bulkDeleteBusy = ref(false)
    const searchValue = ref({})
    const appliedFilters = shallowRef(questionFilter(null, {}))
    const filterDraft = computed(() => questionFilter(typeValue.value, searchValue.value))
    const filtersPending = computed(() => Object.keys(filterDraft.value).some(key =>
      filterDraft.value[key] !== appliedFilters.value[key]))
    const applyFilters = () => {
      if (filtersPending.value) {
        appliedFilters.value = filterDraft.value
        data.value = []
        page.value.total = 0
      }
    }
    const quesType = ref(questionType)
    const sourceOptions = [
      { value: 1, label: '人工导入' },
      { value: 2, label: '采集来源' },
    ]

    const router = useRouter();
    const { currentUser } = useCurrentUserDisplay()
    const principal = () => currentUserIdentity(currentUser.value)
    const principalKey = computed(() => principal())
    const role = () => String(currentUser.value?.role || '').trim().toLowerCase()
    const canUseQuestions = () => Boolean(principal()) && isAdminUser(currentUser.value)
    const answerCoverage = computed(() => {
      if (!data.value.length) return 0
      const answered = data.value.filter(row => parseQuestionAnswerValues(row?.answer).length > 0).length
      return Math.round(answered * 100 / data.value.length)
    })
    const questionRequestOwner = { active: true, epoch: 0, listVersion: 0, courseVersion: 0, selectionVersion: 0, reload: null }
    const captureQuestionOwner = () => {
      const epoch = questionRequestOwner.epoch
      const identity = principal()
      const privilege = role()
      return () => questionRequestOwner.active && epoch === questionRequestOwner.epoch
        && Boolean(identity) && identity === principal() && privilege === role() && canUseQuestions()
    }
    const makeEntry = () => {
      const isCurrent = captureQuestionOwner()
      return { epoch: questionRequestOwner.epoch, isCurrent,
        guardNative: event => guardQuestionEvent(isCurrent, event),
        bind: (fn, ...args) => (...events) => isCurrent() ? fn(...args, ...events) : undefined }
    }
    const guardQuestionEvent = (isCurrent, event) => {
      if (isCurrent()) return
      event.preventDefault()
      event.stopImmediatePropagation()
    }
    // Each render closes over this entry, so a native event on old DOM in the same
    // tick cannot borrow the next principal's authority before Vue patches it.
    const questionEntry = shallowRef(makeEntry())
    const {
      resetSelectionState, rememberQuestionRows, selectedRowKeys, selectedQuestions,
      rowSelection, selectionSummary, allRowsSelected, allCurrentPageSelected,
      hasCurrentPageSelection, selectAllLoading, handleSelectCurrentPage,
      handleClearCurrentPage, handleSelectAll, handleClearSelection,
    } = useQuestionSelection({
      data, page, appliedFilters, questionEntry,
      captureQuestionOwner, questionRequestOwner,
    })
    const bulkCourseOwner = shallowRef(null)
    const questionPrompts = new Set()
    const {
      getCourses, fetchData, listFailure, listFailureContext,
      isCurrentListFailure,
    } = useQuestionReads({
      data, courses, tabLoading, page, appliedFilters,
      questionRequestOwner, captureQuestionOwner, questionEntry, rememberQuestionRows,
    })
    const metricsReady = computed(() => canUseQuestions() && !tabLoading.value && !listFailure.value)
    const { isExpanded, toggle: toggleExpanded, columnWidth } = useTableExpansion(data)
    const columns = computed(() => [
      { title: 'ID', dataIndex: 'id', key: 'id', width: 90 },
      { title: '类型', dataIndex: 'type', key: 'type', width: 100 },
      { title: '问题', dataIndex: 'question', key: 'question', width: columnWidth('question') },
      { title: '答案', dataIndex: 'answer', key: 'answer', width: columnWidth('answer') },
      { title: '数据来源', dataIndex: 'source_name', key: 'source_name', width: 160 },
      { title: '拓展参数', dataIndex: 'extra', key: 'extra', width: columnWidth('extra') },
      { title: '操作', key: 'action', fixed: 'right', width: 250 },
    ].map(column => ({
      ...column, align: 'center',
      customCell: () => ({ 'data-field': column.key, 'data-label': column.title }),
    })))
    const columnPriorityKeys = ['id', 'type', 'question', 'answer', 'action']
    const questionPreferenceScope = () => currentUser.value?.id ? `id:${currentUser.value.id}:role:${currentUser.value.role}:view:questions` : ''
    const { visibleColumns, selectedKeys: selectedColumnKeys, columnOptions, hasCustomOrder: hasCustomColumnOrder, scopeKey: columnScopeKey,
      setSelectedKeys: setSelectedColumnKeys, setOrderedKeys: setOrderedColumnKeys, resetColumnOrder, resetColumns } = useTableColumnPreferences({
      pageKey: 'TikuComponent', columns,
      scope: questionPreferenceScope,
      requiredKeys: ['id', 'question', 'answer', 'action'], priorityKeys: columnPriorityKeys,
    })
    useTablePaginationPreferences({
      pageKey: 'TikuComponent', scope: questionPreferenceScope, pagination: page.value, defaultPageSize: 10,
    })
    const tableScrollX = computed(() => sumTableColumnWidths(visibleColumns.value, 48))
    const {
      fileList, formData, answer, visible, questionAction,
      questionDialogOwner, questionSubmitLoading, questionUploads,
      questionDialogKey, questionDialogMounted, questionDialogForm,
      questionDialogAfterClose, questionDialogDraining, awaitQuestionDialogDrain,
      captureQuestionDialogOpener, questionTypeControl, questionTypeError,
      clearQuestionTypeError, showQuestionTypeError,
      questionWriteFailure, questionWriteFailureContext, questionWriteFailureMessage,
      questionWriteCheck, questionWriteUnconfirmed, isCurrentQuestionWriteFailure,
      clearQuestionWriteFailure, recordQuestionWriteFailure,
      retireQuestionEditorDialog, deactivateQuestionEditorFocus,
    } = useQuestionEditor({ captureQuestionOwner, fieldId, fetchData, tabLoading })
    const closeQuestionPrompts = () => {
      for (const prompt of questionPrompts) {
        // Never dismiss an unrelated page's later SweetAlert.
        if (prompt.popup && Swal.getPopup?.() === prompt.popup) Swal.close()
      }
      questionPrompts.clear()
    }
    const showQuestionPrompt = async (options, isCurrent) => {
      if (!isCurrent()) return null
      const prompt = { popup: null }
      questionPrompts.add(prompt)
      try {
        const result = Swal.fire({ ...options, returnFocus: false })
        prompt.popup = Swal.getPopup?.()
        const response = await result
        return isCurrent() ? response : null
      } finally {
        questionPrompts.delete(prompt)
      }
    }
    const retireQuestionScope = () => {
      clearQuestionTypeError()
      clearQuestionWriteFailure()
      questionRequestOwner.epoch += 1
      questionRequestOwner.listVersion += 1
      questionRequestOwner.courseVersion += 1
      listFailure.value = null
      listFailureContext.value += 1
      retireQuestionEditorDialog()
      bulkCourseOwner.value = null
      questionDialogAfterClose.value = null
      visible.value = false
      bulkCourseVisible.value = false
      bulkCourseName.value = ''
      bulkActionBusy.value = false
      bulkDeleteBusy.value = false
      formData.value = {}
      searchValue.value = {}
      typeValue.value = null
      appliedFilters.value = questionFilter(null, {})
      answer.value = []
      fileList.value = []
      questionUploads.clear()
      data.value = []
      courses.value = []
      page.value.pageNo = 1
      page.value.total = 0
      tabLoading.value = false
      resetSelectionState()
      closeQuestionPrompts()
      questionEntry.value = makeEntry()
    }
    watch(() => [principal(), role()], (next, previous) => {
      if (next[0] === previous[0] && next[1] === previous[1]) return
      retireQuestionScope()
      if (canUseQuestions()) questionRequestOwner.reload?.()
    }, { flush: 'sync' })
    onBeforeUnmount(() => {
      questionRequestOwner.active = false
      questionRequestOwner.reload = null
      deactivateQuestionEditorFocus()
      retireQuestionScope()
    })
    const {
      canViewQuestionDetail, questionDetailEntry, openQuestionDetail,
      questionDetailOpen, questionDetailOwner, questionDetailBody, questionDetailKey,
      questionDetailFields, formatQuestionDetailValue,
    } = useQuestionDetail({
      currentUser, principal, role, canUseQuestions, captureQuestionOwner,
      guardQuestionEvent, fieldId, quesType,
    })
    const navigateToImport = () => {
      if (!questionEntry.value.isCurrent()) return
      router.push('/import');
    };
    const bulkCourseCandidates = computed(() => buildQuestionCourseNameCandidates(
      bulkCourseName.value,
      courses.value,
    ))
    return {
      fieldId, questionTypeControl, questionTypeError, clearQuestionTypeError, showQuestionTypeError,
      canViewQuestionDetail, questionDetailEntry, openQuestionDetail,
      questionDetailOpen, questionDetailOwner, questionDetailBody, questionDetailKey,
      questionDetailFields, formatQuestionDetailValue,
      questionRequestOwner, questionEntry, captureQuestionOwner, canUseQuestions, guardQuestionEvent,
      principalKey,
      questionDialogOwner, questionSubmitLoading, bulkCourseOwner, questionUploads,
      showQuestionPrompt, resetSelectionState, rememberQuestionRows,
      getCourses, fetchData,
      applyFilters, filtersPending,
      answerCoverage, metricsReady,
      sourceOptions,
      listFailure, listFailureContext, isCurrentListFailure,
      questionWriteFailure, questionWriteFailureContext, questionWriteFailureMessage,
      questionWriteCheck, questionWriteUnconfirmed, isCurrentQuestionWriteFailure,
      clearQuestionWriteFailure, recordQuestionWriteFailure,
      questionDialogKey,
      questionDialogMounted,
      questionDialogForm,
      questionDialogAfterClose,
      questionDialogDraining, awaitQuestionDialogDrain,
      captureQuestionDialogOpener,
      tabLoading,
      typeList,
      typeValue,
      answer,
      page,
      data,
      columns, visibleColumns, selectedColumnKeys, columnOptions, hasCustomColumnOrder, columnScopeKey,
      columnPriorityKeys, setSelectedColumnKeys, setOrderedColumnKeys, resetColumnOrder, resetColumns,
      tableScrollX,
      isExpanded,
      toggleExpanded,
      buildQuestionAnswerText,
      parseQuestionAnswerValues, isObjectiveQuestionType, normalizeEditorQuestionType,
      quesType,
      visible,
      formData,
      questionAction,
      style,
      searchValue,
      selectedRowKeys,
      selectedQuestions,
      courses,
      bulkCourseVisible,
      bulkCourseName,
      bulkActionBusy,
      bulkDeleteBusy,
      bulkCourseCandidates,
      rowSelection,
      selectionSummary,
      allRowsSelected,
      allCurrentPageSelected,
      hasCurrentPageSelection,
      selectAllLoading,
      handleSelectCurrentPage,
      handleClearCurrentPage,
      handleSelectAll,
      handleClearSelection,
      labelCol: {span: 8},
      wrapperCol: {span: 14},
      navigateToImport,
      fileList,
    }
  },
  components: {
    ADrawer: Drawer,
    CheckCircleOutlined,
    FileTextOutlined,
    UploadOutlined,
    OptionBox,
    AnswerBox,
    FormOutlined,
    SearchOutlined,
    DownloadOutlined,
    RequestFailureAlert, TableColumnSettings, OverflowTableText, QuestionTransferPanel
  },
  mounted() {
    this.questionRequestOwner.reload = () => {
      this.getCourses()
      this.fetchData()
    }
    this.getType()
    this.questionRequestOwner.reload()
  },
  methods: {
    guardedRetryListFailure(failure, contextKey) {
      if (this.isCurrentListFailure(failure, contextKey)) this.fetchData()
    },
    ...questionEditorMethods,
    typeObjects(types) {
      return Object.entries(types).map(([key, value]) => ({ value: parseInt(key), label: value }))
    },
    getType() {
      this.typeList = this.typeObjects(questionType)
    },
    onSearch() {
      if (!this.questionEntry.isCurrent()) return
      this.page.pageNo = 1
      this.resetSelectionState()
      this.applyFilters()
      this.fetchData()
    },
    resetFilters() {
      if (!this.questionEntry.isCurrent()) return
      this.searchValue = {}
      this.typeValue = null
      this.onSearch()
    },
    onShowSizeChange(current, pageSize) {
      if (!this.questionEntry.isCurrent()) return
      const nextSize = Number(pageSize)
      if (!Number.isInteger(nextSize) || nextSize <= 0) return
      this.page.pageSize = nextSize
      this.page.pageNo = 1
      this.fetchData()
    },
    onChange(page, pageSize) {
      if (!this.questionEntry.isCurrent()) return
      const nextSize = Number(pageSize)
      if (Number.isInteger(nextSize) && nextSize > 0 && nextSize !== this.page.pageSize) {
        this.page.pageSize = nextSize
        this.page.pageNo = 1
      } else {
        this.page.pageNo = page
      }
      this.fetchData()
    },
    async deleteQuestion(id) {
      const isCurrent = this.captureQuestionOwner()
      if (!isCurrent()) return
      // 删除原因（Q77-6 定案 C：预设下拉 + 可自定义输入）。
      //
      // 用 Swal 原生的 input + inputOptions 做「下拉可选、也能手填」，
      // 而不是在页面里另插 a-select：① 本仓没有 dayjs/DatePicker 那套依赖；
      // ② 弹窗是 Swal 的 DOM，混入 AntD 控件需要额外挂载与卸载逻辑；
      // ③ 追加独立的 form-item 会踩「位置选择器取第一个」的既有陷阱。
      //
      // 校验放在 preConfirm 里（按**字符**数，与后端 archiveReasonMinLength 一致），
      // 不合法时 Swal 保持打开并显示同一句文案 —— 不发请求。
      const result = await this.showQuestionPrompt({
        icon: 'warning',
        title: '删除题目',
        text: '确定删除这道题目？归档后可在归档列表恢复。',
        input: 'text',
        inputOptions: {
          // 预设与后端 archiveReasonCode（tiku_archive.go:33-45）逐字对齐。
          presets: ARCHIVE_REASON_PRESETS,
        },
        inputPlaceholder: '请填写删除原因（至少 2 个字符），或从下拉中选择',
        inputValidator: value => validateArchiveReason(value),
        showCancelButton: true,
        confirmButtonText: '确定删除',
        cancelButtonText: '取消',
        heightAuto: false,
        scrollbarPadding: false,
      }, isCurrent)
      if (!isCurrent() || !result?.isConfirmed) return
      const reason = normalizeArchiveReason(result.value)
      try {
        const res = await delQuestions({ id }, reason)
        if (!isCurrent()) return
        if (res?.status !== 200) {
          // 固定文案，不回显后端的 message：既有 TF02 用例钉的就是这一条
          // （「失败时页面必须出现『删除失败』」），且后端 message 可能含原因校验细节。
          message.error('删除失败')
          return
        }
        message.success('已归档')
        this.selectedRowKeys = this.selectedRowKeys.filter(item => Number(item) !== Number(id))
        await this.fetchData()
      } catch {
        if (isCurrent()) message.error('删除失败')
      }
    },
    getSourceNameText(sourceName) {
      return buildQuestionSourceLabel(sourceName)
    },
    async onTransferImportCompleted() {
      const isCurrent = this.captureQuestionOwner()
      if (!isCurrent()) return
      this.resetSelectionState()
      await Promise.all([this.fetchData(), this.getCourses()])
    },
    openBulkCourseModal(event) {
      const ownsPrincipal = this.captureQuestionOwner()
      if (!ownsPrincipal()) return
      if (!this.selectedRowKeys.length) {
        message.warning('请先选择需要批量修改的题目')
        return
      }
      const owner = {
        epoch: this.questionRequestOwner.epoch,
        opener: event?.currentTarget || document.activeElement,
        dialog: null,
        isCurrent: () => ownsPrincipal() && this.bulkCourseOwner === owner && this.bulkCourseVisible,
        bind: (fn, ...args) => (...events) => owner.isCurrent() ? fn(...args, ...events) : undefined,
        guardNative: event => this.guardQuestionEvent(owner.isCurrent, event),
        afterClose: () => {
          if (!ownsPrincipal() || this.bulkCourseOwner !== owner || this.bulkCourseVisible) return
          const opener = owner.opener
          const active = document.activeElement
          // A later portal may be opening before its enter transition takes focus.
          if ([...document.querySelectorAll('[role="dialog"]')].some(dialog => {
            if (dialog === owner.dialog) return false
            for (let node = dialog; node; node = node.parentElement) {
              const style = window.getComputedStyle(node)
              if (node.hidden || node.inert || node.getAttribute('aria-hidden') === 'true'
                || style.display === 'none' || style.visibility === 'hidden') return false
            }
            return true
          })) return
          if (!(opener instanceof HTMLElement) || !opener.isConnected || opener.tabIndex < 0
            || opener.matches(':disabled, [aria-disabled="true"]')
            || (active && active !== document.body && active !== opener && !owner.dialog?.contains(active))) return
          for (let node = opener; node; node = node.parentElement) {
            const style = window.getComputedStyle(node)
            if (node.hidden || node.inert || node.getAttribute('aria-hidden') === 'true'
              || style.display === 'none' || style.visibility === 'hidden') return
          }
          opener.focus({ preventScroll: true })
        },
      }
      this.bulkCourseOwner = owner
      this.bulkCourseName = ''
      this.bulkActionBusy = false
      this.bulkCourseVisible = true
      this.$nextTick(() => {
        if (!owner.isCurrent()) return
        const form = this.$refs.bulkCourseDialogForm?.$el
        const dialog = form?.closest('[role="dialog"]')
        owner.dialog = dialog
        if (!form?.isConnected || !(dialog instanceof HTMLElement) || !dialog.isConnected
          || !dialog.hasAttribute('tabindex') || dialog.matches(':disabled, [aria-disabled="true"]')) return
        const isVisible = element => {
          for (let node = element; node; node = node.parentElement) {
            const style = window.getComputedStyle(node)
            if (node.hidden || node.inert || node.getAttribute('aria-hidden') === 'true'
              || style.display === 'none' || style.visibility === 'hidden') return false
          }
          return true
        }
        if (!isVisible(dialog) || [...document.querySelectorAll('[role="dialog"]')]
          .some(other => other !== dialog && isVisible(other))) return
        const active = document.activeElement
        // Do not replace an existing own control or a later foreground action.
        if (dialog.contains(active) || (active !== document.body && active !== owner.opener)) return
        dialog.focus({ preventScroll: true })
      })
    },
    closeBulkCourseModal(dialog = this.bulkCourseOwner) {
      if (!dialog?.isCurrent()) return
      this.bulkCourseVisible = false
      this.bulkCourseName = ''
      this.bulkActionBusy = false
    },
    async handleBulkCourseSubmit(dialog = this.bulkCourseOwner) {
      if (!dialog?.isCurrent() || dialog.submitting || this.bulkActionBusy || this.bulkDeleteBusy) return
      const isCurrent = dialog.isCurrent
      let payload
      try {
        payload = buildQuestionBulkCourseUpdatePayload(this.selectedRowKeys, this.bulkCourseName)
      } catch (error) {
        if (isCurrent()) message.warning(error?.message || '请输入课程名称')
        return
      }
      const rows = this.selectedQuestions.map(item => ({ ...item }))
      dialog.submitting = true
      this.bulkActionBusy = true
      try {
        for (const item of rows) {
          if (!isCurrent()) return
          const response = await updateQuestions({ ...item, course_name: payload.courseName })
          if (!isCurrent()) return
          if (response?.status !== 200) {
            message.error(`题目 ${item.id} 更新课程名称失败`)
            return
          }
        }
        if (!isCurrent()) return
        message.success(`成功更新 ${payload.ids.length} 条题目的课程名称`)
        if (String(this.bulkCourseName || '').trim() === payload.courseName) {
          this.closeBulkCourseModal(dialog)
          this.resetSelectionState()
        }
        await this.fetchData()
      } catch {
        if (isCurrent()) message.error('批量更新课程名称失败')
      } finally {
        dialog.submitting = false
        if (isCurrent()) this.bulkActionBusy = false
      }
    },
    async handleDeleteSelected() {
      const isCurrent = this.captureQuestionOwner()
      if (!isCurrent() || this.bulkDeleteBusy || this.bulkActionBusy) return
      const ids = buildQuestionBulkActionIds(this.selectedRowKeys)
      if (!ids.length) {
        message.warning('请先选择需要删除的题目')
        return
      }
      this.bulkDeleteBusy = true
      try {
        const result = await this.showQuestionPrompt({
          icon: 'warning',
          title: '批量删除题目',
          text: `确定删除已选的 ${ids.length} 道题目？归档后可在归档列表恢复。`,
          input: 'text',
          inputOptions: {
            presets: ARCHIVE_REASON_PRESETS,
          },
          inputPlaceholder: '请填写删除原因（至少 2 个字符），或从下拉中选择',
          inputValidator: value => validateArchiveReason(value),
          showCancelButton: true,
          confirmButtonText: '确定删除',
          cancelButtonText: '取消',
          heightAuto: false,
          scrollbarPadding: false,
        }, isCurrent)
        if (!isCurrent() || !result?.isConfirmed) return
        const reason = normalizeArchiveReason(result.value)
        for (const id of ids) {
          if (!isCurrent()) return
          const res = await delQuestions({ id }, reason)
          if (!isCurrent()) return
          if (res?.status !== 200) {
            message.error(`题目 ${id} 删除失败`)
            return
          }
        }
        if (!isCurrent()) return
        message.success(`成功归档 ${ids.length} 条题目`)
        this.resetSelectionState()
        await this.fetchData()
      } catch {
        if (isCurrent()) message.error('批量删除失败')
      } finally {
        if (isCurrent()) this.bulkDeleteBusy = false
      }
    },
  }
})
</script>
<style scoped>
.filter-panel {
  padding: 16px;
}

.tiku-page-actions { justify-content: flex-end; }
.question-overview { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.question-overview :deep(.ant-card-body) {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 14px 20px;
}
.metric-icon {
  display: grid;
  place-items: center;
  flex: 0 0 40px;
  height: 40px;
  border-radius: var(--console-radius);
  font-size: 21px;
  color: var(--console-primary);
  background: var(--console-selected);
}
.question-result-heading { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; }
.question-result-heading .section-description { margin: 0; font-weight: normal; }
.filter-heading { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 8px; margin-bottom: 12px; }
.filter-heading h2 { margin: 0; font-size: 16px; color: var(--console-text); }
.filter-heading :deep(.ant-btn), .selection-alert-content :deep(.ant-btn) { box-shadow: none; }
.filter-scope-hint { margin: 12px 0 0; color: var(--console-muted); font-size: 13px; }
.filter-scope-hint.pending { color: var(--console-primary); font-weight: 500; }

.tiku-page .filter-form { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px 16px; }
.filter-form :deep(.ant-form-item) { min-width: 0; margin: 0; }
.filter-form :deep(.ant-form-item-control) { min-width: 0; }
.filter-form :deep(.ant-input),
.filter-form :deep(.ant-select) { width: 100%; max-width: 100%; }
.filter-form :deep(.empty-answer-filter) { grid-column: span 2; }
.filter-form :deep(.empty-answer-filter .ant-form-item-row) { flex-flow: row nowrap; align-items: center; gap: 8px; }
.filter-form :deep(.empty-answer-filter .ant-form-item-label) { flex: none; padding: 0; }
.filter-form :deep(.empty-answer-filter .ant-form-item-control) { flex: none; width: auto; }
.filter-form :deep(.search-action) { grid-column: -2; text-align: right; }

.tiku-layout {
  min-width: 0;
  width: 100%;
  background: transparent;
}

.question-bulk-actions { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px; margin-bottom: 16px; padding: 12px; border: 1px solid var(--console-border); border-radius: 8px; background: var(--console-surface-secondary, var(--console-surface)); }
.selection-alert { flex: 1 1 440px; margin: 0; padding: 0; border: 0; background: transparent; }
.bulk-action-buttons { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }

.selection-alert-content {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.bulk-course-hint { margin-top: 8px; color: var(--console-muted); font-size: 12px; }
.row-actions {
  display: flex;
  justify-content: center;
  flex-wrap: wrap;
  gap: 8px;
}


.question-detail-content,
.question-detail-field { min-width: 0; }
.question-detail-field + .question-detail-field { margin-top: 20px; }
.question-detail-field h3 { margin: 0 0 8px; font-size: 14px; color: var(--console-text); }
.question-detail-field pre,
.question-detail-values li {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: inherit;
  color: var(--console-text);
}
.question-detail-values { margin: 0; padding-inline-start: 24px; }
.question-detail-values li + li { margin-top: 8px; }
.question-detail-hint,
.question-detail-raw { color: var(--console-muted); font-size: 12px; }
.question-detail-raw { margin-top: 12px; }
.question-detail-raw summary { cursor: pointer; padding-block: 4px; }
.question-detail-raw pre { margin-top: 8px; }

@media (max-width: 960px) {
  .tiku-page .filter-form { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
  .filter-form :deep(.empty-answer-filter) { grid-column: 1; }
}
@media (max-width: 768px) {
  .tiku-page-actions { justify-content: flex-start; }
  .question-overview { gap: 10px; }
  .question-overview :deep(.ant-card-body) { padding: 12px; }
  .question-overview :deep(.ant-statistic-title) { font-size: 13px; }
  .question-overview :deep(.ant-statistic-content) { font-size: 21px; }
  .question-overview .metric-icon { display: none; }
  .filter-form :deep(.empty-answer-filter) { grid-column: 1 / -1; }
  .filter-form :deep(.search-action) { grid-column: 1 / -1; }
  .filter-form :deep(.search-action .ant-btn) { width: 100%; }
  .selection-alert { flex-basis: 100%; }
  .selection-alert-content { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; }
  .selection-alert-content > span { grid-column: 1 / -1; font-weight: 600; }
  .selection-alert-content :deep(.ant-btn) { padding-inline: 0; text-align: left; }
  .bulk-action-buttons { width: 100%; }
  .filter-form,
  .filter-form :deep(.ant-form-item),
  .filter-form :deep(.ant-input),
  .filter-form :deep(.ant-select) {
    width: 100%;
  }

  /* The same cells, selection model and action buttons are used on small
     screens. Field labels travel with the chosen columns and their order. */
  .question-results :deep(.ant-table-content > table) {
    display: block;
    width: 100% !important;
    min-width: 0 !important;
  }
  .question-results :deep(colgroup) { display: none; }
  .question-results :deep(thead),
  .question-results :deep(tbody) { display: block; }
  .question-results :deep(thead tr) { display: flex; align-items: center; }
  .question-results :deep(th:not(.ant-table-selection-column)) {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    padding: 0;
  }
  .question-results :deep(th.ant-table-selection-column) { width: 100%; padding: 8px 10px; }
  .question-results :deep(th .ant-table-selection) { display: flex; flex-flow: row nowrap; align-items: center; justify-content: flex-start; gap: 8px; }
  .question-results :deep(th .ant-table-selection::after) { content: '本页题目'; }
  .question-results :deep(.ant-table-row) {
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    align-items: center;
    margin-top: 10px;
    padding: 10px;
    border: 1px solid var(--console-border);
    border-radius: var(--console-radius);
  }
  .question-results :deep(.ant-table-row-selected) { border-color: var(--console-primary); }
  .question-results :deep(.ant-table-row > td) {
    width: auto;
    min-width: 0;
    padding: 6px 4px;
    text-align: left !important;
    border: 0;
  }
  .question-results :deep(td[data-field="id"]::before) { content: '#'; }
  .question-results :deep(td[data-field]:not([data-field="id"],[data-field="type"])) { grid-column: 1 / -1; }
  .question-results :deep(td[data-field]:not([data-field="id"],[data-field="type"],[data-field="action"])::before) {
    content: attr(data-label);
    display: block;
    color: var(--console-muted);
    font-size: 12px;
  }
  .question-results :deep(.overflow-table-text) { text-align: left; }
  .row-actions { justify-content: flex-start; }
  .row-actions :deep(.ant-btn) { flex: 1; padding-inline: 6px; }
}
</style>
