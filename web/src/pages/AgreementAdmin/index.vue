<template>
  <div class="console-page agreement-admin">
    <ConsolePageHeading title="用户协议管理" description="各类协议独立发布、独立签收。即使版本号相同，同意记录也不互通。">
      <template v-if="authorized" #actions>
        <a :href="'/agreement-support?scope=' + agreementScope" target="_blank" rel="noopener noreferrer">查看公开页面</a>
        <a-button :key="generation" data-action="edit-contacts" :aria-expanded="contactsOpen"
          :aria-controls="contactsOpen ? contactsId : undefined" :aria-disabled="contacts.loading || contacts.saving" :onClick="owned(toggleContacts)">
          {{ contactsOpen ? '收起公开联系方式' : '配置公开联系方式' }}
        </a-button>
      </template>
    </ConsolePageHeading>
    <section v-if="eligible && accessBlocked" class="console-panel agreement-access" aria-label="管理权限检查">
      <p role="alert">{{ accessMessage }}</p>
      <a-button data-action="recheck-access" :loading="checkingAccess" :disabled="checkingAccess" @click="recheckAccess(true)">重新检查权限</a-button>
    </section>
    <p v-else-if="!authorized" role="status">仅当前有效的管理员账号可管理用户协议。</p>
    <div v-else :key="currentUserIdentity(currentUser)" class="agreement-scope" role="group" aria-label="协议分类">
      <a-button v-for="item in agreementScopes" :key="item.value" :data-agreement-scope="item.value"
        :type="agreementScope === item.value ? 'primary' : 'default'" :aria-pressed="agreementScope === item.value"
        :disabled="!!dialog || contacts.saving || contacts.loading" :onClick="owned(changeScope, item.value)">{{ item.label }}</a-button>
    </div>
    <!-- Keep keyboard focus on the selected scope while retiring the previous scope's controls. -->
    <div v-if="authorized" :key="generation" class="agreement-panels">
      <ConsolePageTabs
        :model-value="activeTab"
        :tabs="pageTabs"
        aria-label="用户协议管理页签"
        @update:model-value="setActiveTab"
      />
      <p v-if="notice" role="status" class="notice">{{ notice }}</p>
      <div v-if="contactsOpen" role="tabpanel">
      <ConsolePanel :id="contactsId" title="公开联系方式" description="所有协议共用。未登录的访客也能查看，请勿填写密钥、Webhook 或私密资料。">
        <p v-if="contacts.loading" role="status">正在读取公开联系方式…</p>
        <p v-if="contacts.error" role="alert">{{ contacts.error }}</p>
        <p v-if="contacts.saved" role="status">公开联系方式已保存。</p>
        <div v-if="!contacts.loaded && !contacts.loading" class="row-actions">
          <a-button :onClick="owned(loadContacts)">重新读取</a-button>
          <a-button v-if="contacts.error" data-action="reset-contacts" :onClick="owned(resetContactsForEdit)">重置并重新编辑联系方式</a-button>
        </div>
        <form v-if="contacts.loaded" class="draft-form contact-form" aria-label="公开联系方式" @submit.prevent="ownedSaveContacts">
          <label v-for="field in publicContactKinds" :key="field.kind" :for="'agreement-contact-' + field.kind">
            {{ field.label }}
            <input :id="'agreement-contact-' + field.kind" v-model.trim="contacts.fields[field.kind]" :type="field.kind === 'email' ? 'email' : 'text'"
              :maxlength="field.maxLength" :disabled="contacts.saving" autocomplete="off" @input="contacts.saved = false" />
          </label>
          <a-button type="primary" html-type="submit" data-action="save-contacts" :loading="contacts.saving" :disabled="contacts.saving">保存公开联系方式</a-button>
        </form>
      </ConsolePanel>
      </div>

      <div v-show="activeTab === 'versions'" role="tabpanel" class="agreement-tab-stack">
      <ConsolePanel title="协议草稿" :description="scopeLabel + ' 的草稿须经审阅和发布才会生效。'">
        <template #actions>
          <a-button type="primary" data-action="create" :onClick="owned(openDialog, 'create')">新建草稿</a-button>
          <a-button data-action="diagnostics-template" :onClick="owned(openDiagnosticsTemplate)">载入默认模板</a-button>
          <a-button data-action="refresh-drafts" :disabled="drafts.status === 'loading'" :onClick="owned(loadPage, 'drafts', 0)">刷新草稿</a-button>
          <a-button danger data-action="batch-delete" :disabled="!selected.length" :onClick="owned(openDelete, null)">批量删除{{ selected.length ? '（' + selected.length + '）' : '' }}</a-button>
        </template>
        <p v-if="drafts.status === 'error'" role="alert">{{ drafts.message }}</p>
        <p v-else-if="drafts.status === 'loading'" role="status">正在读取草稿…</p>
        <p v-else-if="drafts.status === 'ready' && !drafts.rows.length" role="status">暂无协议草稿。</p>
        <div v-if="drafts.rows.length" class="table-scroll" tabindex="0" aria-label="协议草稿列表">
          <table>
            <thead><tr><th scope="col">选择</th><th scope="col">版本</th><th scope="col">正文摘要</th><th scope="col">草稿修订</th><th scope="col">操作</th></tr></thead>
            <tbody>
              <tr v-for="row in drafts.rows" :key="row.id">
                <td><input v-model="selected" :value="row.id" type="checkbox" :aria-label="'选择草稿 ' + row.version" /></td>
                <td>{{ row.version }}</td><td class="summary">{{ row.summary }}</td><td>{{ row.revision }}</td>
                <td><div class="row-actions">
                  <a-button type="link" data-action="preview" :onClick="owned(openDialog, 'preview', row.id)">预览</a-button>
                  <a-button type="link" data-action="edit" :onClick="owned(openDialog, 'edit', row.id)">编辑</a-button>
                  <a-button type="link" data-action="publish" :onClick="owned(openDialog, 'publish', row.id)">审阅并发布</a-button>
                  <a-button type="link" danger data-action="delete" :onClick="owned(openDelete, row)">删除草稿</a-button>
                </div></td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="drafts.offset || drafts.hasNext" class="paging" aria-label="草稿分页">
          <a-button v-if="drafts.offset" data-action="previous-drafts" :disabled="drafts.status === 'loading'" :onClick="owned(turnPage, 'drafts', -1)">上一页</a-button>
          <span>第 {{ 1 + drafts.offset / PAGE_SIZE }} 页</span>
          <a-button v-if="drafts.hasNext" data-action="next-drafts" :onClick="owned(turnPage, 'drafts', 1)">下一页</a-button>
        </div>
      </ConsolePanel>

      <ConsolePanel title="发布版本" description="发布后版本和正文不可修改；历史只读。选择一个比较基准后，可在历史列表中查看它与另一版本的差异。时间均为北京时间。">
        <template #actions>
          <a-button v-if="currentRelease" data-action="copy-current-release" :onClick="owned(openCopyRelease, currentRelease)">复制当前版本到草稿箱</a-button>
          <a-button data-action="refresh-releases" :disabled="releases.status === 'loading'" :onClick="owned(loadPage, 'releases', 0)">刷新发布版本</a-button>
        </template>
        <section aria-label="当前发布版本" class="current-release">
          <h3>{{ scopeLabel + ' 当前发布版本' }}</h3>
          <p v-if="currentRelease"><strong>{{ currentRelease.version }}</strong> · 发布于 <time :datetime="currentRelease.publishedAt">{{ displayTime(currentRelease.publishedAt) }}</time></p>
          <p v-else-if="headLoaded">尚未发布用户协议。</p>
          <p v-else-if="releases.status === 'loading'" role="status">正在读取当前发布版本…</p>
        </section>
        <p v-if="compareBase" aria-label="已选比较基准">
          比较基准：<strong>{{ compareBase.version }}</strong>
          <a-button type="link" :onClick="owned(clearCompareBase)">清除基准</a-button>
        </p>
        <p v-if="releases.status === 'error'" role="alert">{{ releases.message }}</p>
        <p v-else-if="releases.status === 'loading'" role="status">正在读取发布历史…</p>
        <div v-if="releases.rows.length" class="table-scroll" tabindex="0" aria-label="发布版本历史">
          <table>
            <thead><tr><th scope="col">版本</th><th scope="col">正文摘要</th><th scope="col">发布时间</th><th scope="col">操作</th></tr></thead>
            <tbody>
              <tr v-for="row in releases.rows" :key="row.id">
                <td>{{ row.version }} <a-tag v-if="row.id === currentRelease?.id" color="blue">当前</a-tag></td>
                <td class="summary">{{ row.summary }}</td>
                <td><time :datetime="row.publishedAt">{{ displayTime(row.publishedAt) }}</time></td>
                <td><div class="row-actions">
                  <a-button type="link" data-action="view-release" :onClick="owned(openDialog, 'release', row.id)">查看已发布协议</a-button>
                  <a-button type="link" data-action="copy-release" :data-release-id="row.id"
                    :aria-label="'复制 ' + row.version + ' 到草稿箱'" :onClick="owned(openCopyRelease, row)">复制到草稿箱</a-button>
                  <a-button v-if="compareBase?.id !== row.id" type="link" data-action="set-compare-base" :data-release-id="row.id"
                    :aria-label="'将 ' + row.version + ' 设为比较基准'" :onClick="owned(setCompareBase, row)">设为比较基准</a-button>
                  <a-button v-if="compareBase && compareBase.id !== row.id" type="link" data-action="compare-release" :data-release-id="row.id"
                    :aria-label="'比较基准与 ' + row.version" :onClick="owned(openComparison, row)">与基准比较</a-button>
                </div></td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="releases.offset || releases.hasNext" class="paging" aria-label="发布历史分页">
          <a-button v-if="releases.offset" data-action="previous-releases" :disabled="releases.status === 'loading'" :onClick="owned(turnPage, 'releases', -1)">上一页</a-button>
          <span>第 {{ 1 + releases.offset / PAGE_SIZE }} 页</span>
          <a-button v-if="releases.hasNext" data-action="next-releases" :onClick="owned(turnPage, 'releases', 1)">下一页</a-button>
        </div>
      </ConsolePanel>
      </div>

      <div v-show="activeTab === 'records'" role="tabpanel">
      <ConsolePanel title="同意记录" :description="recordsDescription">
        <template #actions>
          <a-button data-action="refresh-records" :disabled="records.status === 'loading'" :onClick="owned(loadPage, 'records', examRecords ? 0 : records.offset)">刷新记录</a-button>
        </template>
        <div v-if="examRecords" class="row-actions exam-record-state" role="group" aria-label="脚本可用性">
          <a-button v-for="option in examRecordGroups" :key="option.value" :data-exam-script-state="option.value"
            :type="examState === option.value ? 'primary' : 'default'" :aria-pressed="examState === option.value"
            :onClick="owned(setExamState, option.value)">{{ option.label }}</a-button>
        </div>
        <form aria-label="同意记录筛选" class="record-filter" @submit.prevent="ownedSubmitFilters">
          <label v-if="deviceFilters" for="agreement-filter-device">设备 ID
            <input id="agreement-filter-device" v-model.trim="filter.deviceId" maxlength="36" placeholder="完整设备 ID" />
          </label>
          <label for="agreement-filter-user">用户 ID
            <input id="agreement-filter-user" v-model.trim="filter.userId" maxlength="10" inputmode="numeric" placeholder="完整用户 ID" :disabled="filter.unbound" />
          </label>
          <label for="agreement-filter-version">协议版本
            <input id="agreement-filter-version" v-model.trim="filter.version" maxlength="48" placeholder="当前发布版本" />
          </label>
          <label v-if="!examRecords" for="agreement-filter-client">客户端类型
            <select id="agreement-filter-client" v-model="filter.clientKind">
              <option value="">全部</option>
              <option v-for="[value, label] in scopeKinds" :key="value" :value="value">{{ label }}</option>
            </select>
          </label>
          <label v-if="deviceFilters" for="agreement-filter-accepted">同意情况
            <select id="agreement-filter-accepted" v-model="filter.accepted">
              <option value="">全部</option><option value="true">已同意</option><option value="false">尚未同意或已撤回</option>
            </select>
          </label>
          <label v-if="examRecords && examState === 'unavailable'" for="agreement-filter-script-reason">不可用原因
            <select id="agreement-filter-script-reason" v-model="filter.scriptReason">
              <option value="">全部原因</option><option value="deleted">已删除</option>
            </select>
          </label>
          <label for="agreement-filter-accepted-from" class="time-filter">同意起始时间（北京时间，含）
            <input id="agreement-filter-accepted-from" v-model="filter.accepted_from" type="datetime-local" step="1" />
          </label>
          <label for="agreement-filter-accepted-to" class="time-filter">同意结束时间（北京时间，不含）
            <input id="agreement-filter-accepted-to" v-model="filter.accepted_to" type="datetime-local" step="1" />
          </label>
          <label v-if="deviceFilters" for="agreement-filter-ip">同意 IP
            <input id="agreement-filter-ip" v-model.trim="filter.ip" maxlength="45" placeholder="完整 IPv4 或 IPv6 地址" autocomplete="off" spellcheck="false" />
          </label>
          <label v-if="deviceFilters" for="agreement-filter-unbound" class="unbound-check">
            <input id="agreement-filter-unbound" v-model="filter.unbound" type="checkbox" />仅未绑定设备
          </label>
          <div class="row-actions">
            <a-button type="primary" html-type="submit" data-action="apply-record-filters" :disabled="!!filterError || records.status === 'loading'">查询</a-button>
            <a-button data-action="clear-record-filters" :disabled="records.status === 'loading'" :onClick="owned(clearFilters)">清除筛选</a-button>
          </div>
        </form>
        <p v-if="filterError" role="alert">{{ filterError }}</p>
        <p v-if="records.status === 'error'" role="alert">{{ records.message }}</p>
        <p v-else-if="records.status === 'loading'" role="status">正在读取同意记录…</p>
        <p v-else-if="records.message" role="status">{{ records.message }}</p>
        <p v-else-if="records.status === 'ready' && !records.rows.length" role="status">{{ examRecords && records.hasNext ? '这一页没有匹配记录，可以继续查看下一页。' : '没有符合条件的同意记录。' }}</p>
        <div v-if="records.rows.length" class="table-scroll" tabindex="0" aria-label="协议同意记录列表">
          <table>
            <thead><tr>
              <th v-if="examRecords" scope="col">脚本 ID</th>
              <th v-else-if="deviceFilters" scope="col">设备 ID</th>
              <th scope="col">用户</th><th scope="col">客户端类型</th><th scope="col">协议版本</th>
              <th scope="col">同意情况</th><th scope="col">同意时间</th><th v-if="deviceFilters" scope="col">同意 IP</th>
              <template v-if="examRecords"><th scope="col">当前状态</th><th scope="col">备注</th></template>
            </tr></thead>
            <tbody>
              <tr v-for="(row, index) in records.rows" :key="recordKey(row, index)">
                <td v-if="examRecords"><code>{{ validId(row.scriptId) ? row.scriptId : '—' }}</code></td>
                <td v-else-if="deviceFilters"><code>{{ row.deviceId || '—' }}</code></td>
                <td v-if="deviceFilters" class="device-principal">
                  <strong>{{ currentUsers(row) }}</strong>
                  <small v-if="row.acceptedAt">{{ validId(row.userId) ? '首次签收用户 ' + formatAdminUserIdentity(row.username, row.userId) : '首次签收时未关联账号' }}</small>
                </td>
                <td v-else>{{ row.userId ? formatAdminUserIdentity(row.username, row.userId) : (row.clientKind === 'web_browser' ? '未登录' : '—') }}</td>
                <td>{{ examRecords ? scopeLabel : clientKinds.get(row.clientKind) || '未知' }}</td><td>{{ row.version }}</td>
                <td>
                  {{ examRecords ? '已同意' : row.decisionState === 'withdrawn' ? '已撤回' : row.accepted ? '已同意' : '尚未同意' }}
                  <template v-if="row.decisionState === 'withdrawn' && row.withdrawnAt">
                    <br />
                    <time :datetime="row.withdrawnAt">{{ displayTime(row.withdrawnAt) }}</time>
                  </template>
                </td>
                <td><time v-if="row.acceptedAt" :datetime="row.acceptedAt">{{ displayTime(row.acceptedAt) }}</time><span v-else>—</span></td>
                <td v-if="deviceFilters"><code>{{ row.ip || '—' }}</code></td>
                <template v-if="examRecords">
                  <td><a-tag :color="row.state === 'available' ? 'green' : 'default'">{{ row.state === 'available' ? '可用' : '不可用' }}</a-tag></td>
                  <td class="exam-record-note">
                    <div v-if="row.reason">{{ examRecordReasons[row.reason] || '无法确认原因' }}<template v-if="row.deletedAt"> · <time :datetime="row.deletedAt">{{ displayTime(row.deletedAt) }}</time></template></div>
                    <div v-if="row.longEntry">长命令 · {{ examEntrySummary(row.longEntry) }}</div>
                    <div v-if="row.shortEntry">短命令 · {{ examEntrySummary(row.shortEntry) }}</div>
                  </td>
                </template>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="records.offset || records.hasNext" class="paging" aria-label="同意记录分页">
          <a-button v-if="records.offset" data-action="previous-records" :disabled="records.status === 'loading'" :onClick="owned(turnPage, 'records', -1)">上一页</a-button>
          <span>第 {{ 1 + records.offset / PAGE_SIZE }} 页</span>
          <a-button v-if="records.hasNext" data-action="next-records" :onClick="owned(turnPage, 'records', 1)">下一页</a-button>
        </div>
        <ExamDiagnosticConsentPanel v-if="agreementScope === 'exam_client'" :admin-request="diagnosticAdminRequest" @withdrawn="loadPage('records', records.offset)" />
      </ConsolePanel>
      </div>

      <a-modal v-if="dialog" :key="dialog.key" :open="true" :title="scopeLabel + ' · ' + titles[dialog.mode]"
        :width="dialog.mode === 'compare' ? 960 : 720" :keyboard="!dialog.busy" :closable="!dialog.busy" :mask-closable="false" @cancel="closeDialog">
        <p v-if="dialog.error" role="alert" class="dialog-error">{{ dialog.error }}</p>
        <p v-if="dialog.loading" role="status">正在读取正文…</p>
        <a-button v-if="dialog.canReload" data-action="reload-detail" :onClick="owned(loadDetail, dialog)">
          {{ dialog.mode === 'edit' && dialog.locked ? '放弃本地改动并重新读取草稿' : '重新读取' }}
        </a-button>
        <a-button v-if="dialog.canEdit" data-action="edit-publish-draft" :onClick="owned(editPublishDraft, dialog)">前往编辑草稿</a-button>
        <form v-if="dialog.form" id="agreement-draft-form" aria-label="协议草稿编辑" class="draft-form" @submit.prevent="ownedSubmitDraft">
          <label for="agreement-version">协议版本（必填）
            <input id="agreement-version" v-model="dialog.form.version" required maxlength="48" autocomplete="off" :disabled="dialog.busy" />
          </label>
          <label for="agreement-summary">正文摘要（必填）
            <textarea id="agreement-summary" v-model="dialog.form.summary" required rows="3" :disabled="dialog.busy"></textarea>
          </label>
          <label for="agreement-body">协议正文（必填）
            <textarea id="agreement-body" v-model="dialog.form.body" required rows="9" :disabled="dialog.busy"></textarea>
          </label>
          <p v-if="draftError" role="status">{{ draftError }}</p>
        </form>
        <div v-if="dialog.detail && !dialog.form" class="agreement-detail">
          <dl>
            <dt>协议版本</dt><dd>{{ dialog.detail.version }}</dd>
            <dt>正文摘要</dt><dd class="summary">{{ dialog.detail.summary }}</dd>
            <template v-if="dialog.mode === 'release'">
              <dt>发布时间</dt><dd><time :datetime="dialog.detail.publishedAt">{{ displayTime(dialog.detail.publishedAt) }}</time></dd>
            </template>
            <template v-else>
              <dt>影响范围</dt><dd>{{ scopeLabel + '（发布后需同意此版本）' }}</dd>
              <dt>草稿修订</dt><dd>{{ dialog.detail.revision }}</dd>
            </template>
          </dl>
          <h3>协议正文（纯文本）</h3>
          <pre class="agreement-body">{{ dialog.detail.body }}</pre>
          <template v-if="dialog.mode === 'publish'">
            <p>发布后立即生效，仅影响{{ scopeLabel }}。已发布的版本号和正文不可修改。</p>
            <label for="agreement-reviewed" class="review-check">
              <input id="agreement-reviewed" v-model="dialog.reviewed" type="checkbox" :disabled="dialog.busy || dialog.locked" />
              我已核对版本、摘要、正文和影响范围。
            </label>
          </template>
        </div>
        <div v-if="dialog.comparison" class="agreement-detail">
          <p v-if="dialog.comparison.equal" role="status">正文无差异。</p>
          <p v-else>正文差异范围（纯文本；省略两端相同的行）。</p>
          <div class="comparison-columns">
            <article v-for="(side, index) in dialog.comparison.sides" :key="side.id">
              <h3>{{ index === 0 ? '基准版本' : '对比版本' }}：{{ side.version }}</h3>
              <dl>
                <dt>正文摘要</dt><dd class="summary">{{ side.summary }}</dd>
                <dt>发布时间</dt><dd><time :datetime="side.publishedAt">{{ displayTime(side.publishedAt) }}</time></dd>
              </dl>
              <template v-if="side.change">
                <p v-if="side.change.to < side.change.from">该版本在差异范围内没有正文行。</p>
                <template v-else>
                  <p>第 {{ side.change.from }} 至 {{ side.change.to }} 行</p>
                  <pre class="agreement-body">{{ side.change.text || '（空行）' }}</pre>
                </template>
              </template>
            </article>
          </div>
        </div>
        <p v-if="dialog.mode === 'delete'">确认删除 {{ dialog.ids.length }} 个草稿{{ dialog.version ? '（' + dialog.version + '）' : '' }}？此操作不会删除已发布版本或同意记录。</p>
        <p v-if="dialog.mode === 'copy'">将 {{ dialog.version }} 的版本号、摘要和正文原样复制为一份独立草稿。不会修改已发布版本；发布这份草稿前，请先填写未使用的新版本号。</p>
        <template #footer>
          <a-button data-action="cancel" :disabled="dialog.busy" :onClick="owned(closeDialog)">
            {{ ['preview', 'release', 'compare'].includes(dialog.mode) ? '关闭' : '取消' }}
          </a-button>
          <a-button v-if="dialog.form" data-action="save" type="primary" html-type="submit" form="agreement-draft-form"
            :loading="dialog.busy" :disabled="!!draftError || dialog.locked || dialog.busy">保存草稿</a-button>
          <a-button v-if="dialog.mode === 'publish'" data-action="confirm-publish" type="primary" danger
            :loading="dialog.busy" :disabled="!dialog.detail || !dialog.reviewed || dialog.locked || dialog.busy" :onClick="owned(commitDialog, dialog)">确认发布</a-button>
          <a-button v-if="dialog.mode === 'delete'" data-action="confirm-delete" type="primary" danger
            :loading="dialog.busy" :disabled="dialog.locked || dialog.busy" :onClick="owned(commitDialog, dialog)">确认删除</a-button>
          <a-button v-if="dialog.mode === 'copy'" data-action="confirm-copy-release" type="primary"
            :loading="dialog.busy" :disabled="dialog.locked || dialog.busy" :onClick="owned(commitDialog, dialog)">确认复制</a-button>
        </template>
      </a-modal>
    </div>
  </div>
</template>

<script setup>
import { computed, onMounted, reactive, ref, shallowRef, useId, watch } from 'vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePageTabs from '@/components/ConsolePageTabs.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import ExamDiagnosticConsentPanel from '@/components/ExamDiagnosticConsentPanel.vue'
import { useQuerySyncedTab } from '@/composables/useQuerySyncedTab.mjs'
import {
  listAgreementDrafts, getAgreementDraft, saveAgreementDraft, deleteAgreementDraft, deleteAgreementDrafts,
  publishAgreementDraft, listAgreementReleases, getAgreementRelease, copyAgreementReleaseToDraft, listAgreementRecords,
  getAgreementContacts, putAgreementContacts, getDiagnosticAgreementTemplate,
} from '@/api/AgreementAdminApi'
import { getCurrentUser } from '@/api/TikuComponentApi'
import { notifyWebAgreementRequired } from '@/utils/webAgreementRecheck.mjs'
import { agreementScopes, clientKinds } from '@/utils/agreementScopes.mjs'
import { getCurrentSessionRevision, getCurrentUserLogoutEpoch, isAdminUser, setStoredCurrentUser, useCurrentUserDisplay, refreshedUserDisplay } from '@/utils/currentUser'
import { currentUserIdentity, useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'

import { publicContactKinds, readAgreementChannels } from '@/utils/agreementContacts.mjs'

defineOptions({ name: 'AgreementAdmin' })

const PAGE_SIZE = 25
const VERSION = /^[a-z0-9][a-z0-9._-]{0,47}$/
const agreementScope = ref('extension')
const category = computed(() => agreementScopes.find(item => item.value === agreementScope.value))
const scopeLabel = computed(() => category.value.label)
const examRecords = computed(() => agreementScope.value === 'exam_client')
const examRecordGroups = [{ value: 'available', label: '可用' }, { value: 'unavailable', label: '不可用' }]
const examState = ref('available')
const examCursors = shallowRef([''])
const examRecordReasons = {
  deleted: '已删除', closing: '关闭结算中', script_disabled: '脚本已停用', agreement_obsolete: '协议版本已更新',
  activation_missing: '缺少有效的激活资格', activation_consumed: '一次运行资格已使用', entries_unavailable: '长短命令均不可启动',
}
const examEntryStates = {
  active: '已启用', disabled: '已撤销或未启用', expired: '已过期', exhausted: '次数已用完', scheduled: '待生效',
  paused: '等待下一时段', replacement_required: '需要重新生成命令', transport_unavailable: '命令运行协议不可用',
}
function examEntrySummary(entry) {
  const label = examEntryStates[entry.state] || '无法确认'
  if (entry.unlimited) return label + ' · 不限次数'
  if (Number.isSafeInteger(entry.remainingUses) && entry.remainingUses >= 0) return label + ' · 剩余 ' + entry.remainingUses + ' 次'
  return label
}
const deviceFilters = computed(() => !['webui', 'exam_client'].includes(agreementScope.value))
const scopeKinds = computed(() => [...clientKinds].filter(([kind]) => category.value.kinds.includes(kind)))
const recordsDescription = computed(() => {
  if (agreementScope.value === 'webui') return 'WebUI 进入控制台时按账号签收。历史匿名浏览器回执可单独查询。'
  if (examRecords.value) return '考试模式按脚本记录签收。可用性按当前协议、命令时段和剩余启动次数判断。协议过期后，需新建脚本指令并重新签收当前协议。'
  return `默认显示${scopeLabel.value}当前发布版本。用户 ID 可查当前绑定或首次签收的账号。未绑定表示暂无可核实的有效关联，旧设备再次验证后会更新。`
})
function currentUsers(row) {
  if (!Array.isArray(row.boundUserIds) || !row.boundUserIds.length) return '未绑定'
  if (!row.boundUserIds.every(validId)) return '无法确认'
  return row.boundUserIds.map((id, index) => formatAdminUserIdentity(row.boundUsernames?.[index], id)).join('、')
}
const recordKey = (row, index) => [row.clientKind, row.deviceId, row.scriptId, row.userId, row.version, index].join(':')
const matchesScope = value => value?.scope === undefined || value.scope === agreementScope.value
const titles = { create: '新建协议草稿', edit: '编辑协议草稿', preview: '预览协议草稿', publish: '审阅并发布用户协议', delete: '删除协议草稿', release: '查看已发布协议（只读）', compare: '比较已发布协议（只读）', copy: '复制已发布协议到草稿箱' }
const timeFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'medium', timeZone: 'Asia/Shanghai' })
const utf8 = new TextEncoder()
function displayTime(value) {
  const date = new Date(value)
  return value && Number.isFinite(date.getTime()) ? timeFormat.format(date) : '—'
}
const newList = () => ({ rows: [], offset: 0, hasNext: false, status: '', message: '', requestId: 0 })
const drafts = reactive(newList()), releases = reactive(newList()), records = reactive(newList())
const lists = { drafts, releases, records }
const reads = { drafts: listAgreementDrafts, releases: listAgreementReleases, records: listAgreementRecords }
const readNames = { drafts: '草稿', releases: '发布版本', records: '同意记录' }
function readFailure(type, result) {
  const fallback = readNames[type] + '读取失败，请刷新重试。'
  if (type !== 'records' || result?.status !== 503 || result.data?.operation !== 'records') return fallback
  if (result.data.code === 'source_unavailable') return '无法确认请求来源，请检查反向代理的来源地址配置。'
  if (result.data.code !== 'unavailable') return fallback
  switch (result.data.reason) {
    case 'query': return '同意记录查询失败，请检查业务数据库中的协议记录和服务端日志。'
    case 'audit': return '管理员审计写入失败，暂时无法显示同意记录。请检查业务数据库的写入权限和可用空间。'
    case 'database': return '业务数据库暂时不可用，请检查数据库连接和事务状态后刷新记录。'
    default: return '同意记录读取失败，请检查业务数据库查询和管理员审计写入。'
  }
}
const currentRelease = shallowRef(null), headLoaded = ref(false)
const compareBase = shallowRef(null)
const selected = ref([]), notice = ref(''), dialog = shallowRef(null), generation = ref(0)
const { activeTab, setActiveTab } = useQuerySyncedTab({
  validTabs: ['versions', 'records', 'contacts'],
  defaultTab: 'versions',
})
const pageTabs = [
  { key: 'versions', label: '版本与草稿' },
  { key: 'records', label: '同意记录' },
  { key: 'contacts', label: '公开联系方式', tag: '全协议共用' },
]
const contactsOpen = computed(() => activeTab.value === 'contacts')
let dialogKey = 0
const blankContacts = () => ({
  loaded: false, loading: false, saving: false, saved: false, error: '',
  fields: Object.fromEntries(publicContactKinds.map(({ kind }) => [kind, ''])),
})
const contacts = reactive(blankContacts())
const contactsId = 'agreement-contacts-' + useId()
const emptyFilter = () => ({
  deviceId: '', userId: '', version: '', clientKind: '', accepted: '', accepted_from: '', accepted_to: '', ip: '', unbound: false, scriptReason: '',
})
const filter = reactive(emptyFilter()), applied = shallowRef({})
// The console uses Beijing time regardless of the current browser time zone.
const consentTime = value => Date.parse(value + '+08:00')
function validConsentIP(value) {
  if (value.includes(':')) {
    if (!/^[0-9a-f:.]+$/i.test(value)) return false
    try { return Boolean(new URL('http://[' + value + ']').hostname) } catch { return false }
  }
  const parts = value.split('.')
  return parts.length === 4 && parts.every(part => /^(0|[1-9][0-9]{0,2})$/.test(part) && Number(part) <= 255)
}
const filterError = computed(() => {
  if (!filter.unbound && filter.userId && (!/^[1-9][0-9]*$/.test(filter.userId) || Number(filter.userId) > 2147483647)) return '用户 ID 必须为有效正整数。'
  if (filter.version && !VERSION.test(filter.version)) return '请输入有效的协议版本（小写字母、数字、点、下划线或连字符）。'
  const from = consentTime(filter.accepted_from), to = consentTime(filter.accepted_to)
  if ((filter.accepted_from && !Number.isFinite(from)) || (filter.accepted_to && !Number.isFinite(to))) return '请输入有效的北京时间。'
  if (filter.accepted_from && filter.accepted_to && from >= to) return '同意起始时间必须早于结束时间。'
  if (filter.ip && !validConsentIP(filter.ip)) return '请输入单个有效的 IPv4 或 IPv6 地址。'
  return ''
})
const draftError = computed(() => {
  const form = dialog.value?.form
  if (!form) return ''
  if (!VERSION.test(form.version)) return '版本以小写字母或数字开头，最多 48 字符，仅可含小写字母、数字、点、下划线和连字符。'
  if (!form.summary.trim() || utf8.encode(form.summary).length > 8192) return '摘要不能为空，且不得超过 8 KiB（UTF-8）。'
  if (!form.body.trim() || utf8.encode(form.body).length > 256 * 1024) return '正文不能为空，且不得超过 256 KiB（UTF-8）。'
  return ''
})
const { currentUser, captureUpdateGuard } = useCurrentUserDisplay()
const logoutEpoch = getCurrentUserLogoutEpoch()
const accessBlocked = ref(false), checkingAccess = ref(false), accessMessage = ref('')
const eligible = computed(() => getCurrentUserLogoutEpoch() === logoutEpoch && Boolean(currentUserIdentity(currentUser.value)) &&
  isAdminUser(currentUser.value) && (currentUser.value?.status || 'enabled') === 'enabled')
const authorized = computed(() => eligible.value && !accessBlocked.value)
function clearCategory() {
  generation.value++
  for (const list of Object.values(lists)) Object.assign(list, newList())
  notice.value = ''; dialog.value = null; selected.value = []; compareBase.value = null
  currentRelease.value = null; headLoaded.value = false
  Object.assign(filter, emptyFilter()); applied.value = {}
  examState.value = 'available'; examCursors.value = ['']
}
function clear() {
  checkingAccess.value = false
  Object.assign(contacts, blankContacts())
  clearCategory()
}
function changeScope(value) {
  if (value === agreementScope.value || dialog.value || contacts.saving || contacts.loading ||
      !agreementScopes.some(item => item.value === value)) return
  agreementScope.value = value
  clearCategory()
  open()
}
function open() {
  if (!authorized.value) return
  for (const type of Object.keys(lists)) loadPage(type, 0)
  if (contactsOpen.value) void loadContacts()
}
const scope = useCurrentUserRequestScope(currentUser, {
  clear, reload: open,
  reset() { accessBlocked.value = false; accessMessage.value = '' },
})
onMounted(open)
watch(contactsOpen, selected => {
  if (selected && authorized.value) void loadContacts()
})
// The shared scope handles identity, role and logout. Invalidate status-only changes too.
watch(currentUser, (next, previous) => {
  if (currentUserIdentity(next) !== currentUserIdentity(previous) || isAdminUser(next) !== isAdminUser(previous) ||
      (next?.status || 'enabled') === (previous?.status || 'enabled')) return
  clear(); open()
}, { flush: 'sync' })
function captureGeneration() {
  const isOwner = scope.captureDataOwner(), version = generation.value
  return () => isOwner() && generation.value === version
}
function capture() {
  const currentGeneration = captureGeneration()
  return () => currentGeneration() && authorized.value
}
function owned(fn, ...args) {
  const live = capture()
  return () => { if (live()) return fn(...args) }
}
const ownedSubmitFilters = computed(() => owned(submitFilters))
const ownedSubmitDraft = computed(() => owned(commitDialog, dialog.value))
const ownedSaveContacts = computed(() => owned(saveContacts))

const deniedMessage = '服务器已拒绝管理访问，个人资料不会因一次拒绝而改写。可重新检查权限。'
const unconfirmedMessage = '未能确认当前会话的管理员权限。管理内容保持隐藏，请重新检查。'
async function recheckAccess(allowReopen) {
  if (!eligible.value || !accessBlocked.value || checkingAccess.value) return
  const live = captureGeneration(), sameProfile = captureUpdateGuard(), session = getCurrentSessionRevision()
  checkingAccess.value = true
  accessMessage.value = '管理访问已暂停，正在检查当前会话权限。'
  try {
    const result = await getCurrentUser({ errorFeedback: 'local' })
    if (!live()) return
    const profile = result?.data
    const role = typeof profile?.role === 'string' ? profile.role.trim().toLowerCase() : ''
    const status = profile?.status
    if (!sameProfile() || session !== getCurrentSessionRevision() || result?.status !== 200 ||
        !validId(profile?.id) || String(profile.id) !== String(currentUser.value?.id) ||
        !['admin', 'user'].includes(role) || typeof status !== 'string' || !status) {
      accessMessage.value = unconfirmedMessage
      return
    }
    if (role !== 'admin' || status !== 'enabled') {
      // Only a fresh, same-account profile can update the shell's role/status.
      setStoredCurrentUser(refreshedUserDisplay(currentUser.value, { ...currentUser.value, role, status }))
      return
    }
    if (allowReopen) {
      accessBlocked.value = false
      accessMessage.value = ''
      open()
    } else {
      // A general profile can still report admin while this endpoint denies
      // access. Do not create an automatic reload/403/profile-check loop.
      accessMessage.value = deniedMessage
    }
  } catch {
    if (live()) accessMessage.value = unconfirmedMessage
  } finally {
    if (live()) checkingAccess.value = false
  }
}
async function adminRequest(request, owner) {
  const result = await request()
  // Even a superseded filter or closed dialog can carry a current-session
  // denial. Only its ownership, not its local loading slot, matters here.
  if (result?.status === 403 && owner() && !(result.data?.code === 'agreement_required' && result.data?.clientKind === 'webui')) {
    accessBlocked.value = true
    clear()
    void recheckAccess(false)
  }
  return result
}
const diagnosticAdminRequest = computed(() => {
  const owner = capture()
  return request => {
    const session = getCurrentSessionRevision()
    const live = () => owner() && session === getCurrentSessionRevision()
    return live() ? adminRequest(request, live) : undefined
  }
})

function applyContacts(channels) {
  for (const { kind } of publicContactKinds) contacts.fields[kind] = channels.find(row => row.kind === kind)?.value ?? ''
}
function resetContactsForEdit() {
  if (contacts.loading || contacts.saving) return
  applyContacts([])
  contacts.error = ''
  contacts.saved = false
  contacts.loaded = true
}
function toggleContacts() {
  if (contacts.saving || contacts.loading) return
  setActiveTab(contactsOpen.value ? 'versions' : 'contacts')
}
async function loadContacts() {
  if (contacts.loading || contacts.loaded) return
  const owner = capture()
  contacts.loading = true; contacts.error = ''
  try {
    const result = await adminRequest(getAgreementContacts, owner)
    if (!owner()) return
    const channels = result.status === 200 ? readAgreementChannels(result.data) : null
    if (!channels) throw new Error('invalid public contact response')
    applyContacts(channels)
    contacts.loaded = true
  } catch {
    if (owner()) contacts.error = '公开联系方式读取失败，请重试。'
  } finally {
    if (owner()) contacts.loading = false
  }
}
async function saveContacts() {
  if (!contactsOpen.value || !contacts.loaded || contacts.saving) return
  const owner = capture()
  const channels = publicContactKinds.map(({ kind }) => ({ kind, value: contacts.fields[kind].trim() })).filter(row => row.value)
  contacts.saving = true; contacts.saved = false; contacts.error = ''
  try {
    const result = await adminRequest(() => putAgreementContacts(channels), owner)
    if (!owner()) return
    if (result.status === 400) {
      contacts.error = '仅填写有效公开邮箱、企业微信或公众号的名称／账号；不要填写 URL、二维码或私密资料。'
      return
    }
    const stored = result.status === 200 ? readAgreementChannels(result.data) : null
    const sameContactValue = (kind, expected, actual) => {
      const left = String(expected || '').trim()
      const right = String(actual || '').trim()
      return kind === 'email' ? left.toLowerCase() === right.toLowerCase() : left === right
    }
    if (!stored || channels.length !== stored.length || !channels.every(expected =>
      stored.some(actual => actual.kind === expected.kind && sameContactValue(expected.kind, expected.value, actual.value)))) {
      throw new Error('unconfirmed public contact response')
    }
    applyContacts(stored)
    contacts.saved = true
  } catch {
    if (owner()) contacts.error = '保存结果未确认。请刷新页面核对，再决定是否重试。'
  } finally {
    if (owner()) contacts.saving = false
  }
}

async function loadPage(type, offset) {
  if (!authorized.value || !scope.canLoadForCurrentUser() || offset < 0 || offset > 1000000) return
  const pagedExam = type === 'records' && examRecords.value
  const pageIndex = offset / PAGE_SIZE
  const cursor = pagedExam ? examCursors.value[pageIndex] : undefined
  if (pagedExam && offset && !cursor) return
  const list = lists[type], owner = capture(), requestId = ++list.requestId
  const live = () => owner() && list.requestId === requestId
  const params = pagedExam
    ? { limit: PAGE_SIZE, ...applied.value, scriptState: examState.value, ...(cursor ? { cursor } : {}) }
    : { limit: PAGE_SIZE + 1, offset, ...(type === 'records' ? applied.value : {}) }
  if (pagedExam && offset === 0) examCursors.value = ['']
  Object.assign(list, { status: 'loading', message: '', rows: [], offset, hasNext: false })
  if (type === 'drafts') selected.value = []
  if (type === 'releases' && offset === 0) { currentRelease.value = null; headLoaded.value = false }
  try {
    const result = await adminRequest(() => reads[type](agreementScope.value, params), owner)
    if (!live()) return
    if (type === 'records' && result?.status === 404 && result.data?.code === 'not_found') {
      list.status = 'ready'
      list.message = params.version ? '未找到指定的发布版本。' : '当前没有发布版本，暂无同意记录。'
      return
    }
    if (pagedExam) {
      const data = result?.data
      if (cursor && result?.status === 409) {
        list.status = 'error'
        list.message = '当前协议版本已变更，请刷新记录后继续。'
        return
      }
      const nextCursor = data?.nextCursor == null || data.nextCursor === '' ? '' : data.nextCursor
      if (result?.status !== 200 || !Array.isArray(data?.items) || data.items.length > PAGE_SIZE ||
          !data.items.every(row => validId(row?.scriptId) && row.state === params.scriptState) ||
          (nextCursor !== '' && (typeof nextCursor !== 'string' || !/^[1-9][0-9]{0,18}\.[1-9][0-9]{0,9}$/.test(nextCursor) || nextCursor === cursor))) {
        list.status = 'error'
        list.message = readFailure(type, result)
        return
      }
      list.rows = data.items
      list.hasNext = Boolean(nextCursor) && offset + PAGE_SIZE <= 1000000
      examCursors.value = [...examCursors.value.slice(0, pageIndex + 1), ...(list.hasNext ? [nextCursor] : [])]
      list.status = 'ready'
      return
    }
    if (result?.status !== 200 || !Array.isArray(result.data) || !result.data.every(matchesScope)) {
      list.status = 'error'
      list.message = readFailure(type, result)
      return
    }
    if (type === 'releases') {
      // Publish appends one release and advances head in the same transaction;
      // a retry returning an existing release does not move head.
      if (offset === 0) { currentRelease.value = result.data[0] ?? null; headLoaded.value = true }
    }
    list.rows = result.data.slice(0, PAGE_SIZE)
    list.hasNext = result.data.length > PAGE_SIZE && offset + PAGE_SIZE <= 1000000
    list.status = 'ready'
  } catch {
    if (live()) {
      list.status = 'error'
      list.message = readFailure(type)
    }
  }
}
function turnPage(type, direction) {
  const list = lists[type]
  if (list.status === 'loading' || (direction === 1 && !list.hasNext)) return
  loadPage(type, list.offset + direction * PAGE_SIZE)
}
function setExamState(state) {
  if (!examRecords.value || examState.value === state || !examRecordGroups.some(option => option.value === state)) return
  examState.value = state
  filter.scriptReason = ''
  const next = { ...applied.value }
  delete next.scriptReason
  applied.value = next
  loadPage('records', 0)
}
function submitFilters() {
  if (filterError.value || records.status === 'loading') return
  const { unbound, accepted_from, accepted_to, ...query } = filter
  if (unbound) query.userId = 'unbound'
  if (accepted_from) query.accepted_from = new Date(consentTime(accepted_from)).toISOString()
  if (accepted_to) query.accepted_to = new Date(consentTime(accepted_to)).toISOString()
  applied.value = Object.fromEntries(Object.entries(query).filter(([, value]) => value !== ''))
  loadPage('records', 0)
}
function clearFilters() {
  Object.assign(filter, emptyFilter())
  submitFilters()
}

const validId = value => Number.isSafeInteger(value) && value > 0
const validContent = row => VERSION.test(row?.version || '') && typeof row.summary === 'string' && typeof row.body === 'string'
const validEditableDraftContent = row => typeof row?.version === 'string' && typeof row.summary === 'string' && typeof row.body === 'string'
const validReleaseSelection = row => validId(row?.id) && typeof row.version === 'string' && VERSION.test(row.version)
function setCompareBase(row) {
  if (!dialog.value && validReleaseSelection(row)) compareBase.value = { id: row.id, version: row.version }
}
function clearCompareBase() {
  if (!dialog.value) compareBase.value = null
}
function openComparison(row) {
  const base = compareBase.value
  if (dialog.value || !base || !validReleaseSelection(row) || row.id === base.id) return
  const target = dialog.value = reactive({
    key: ++dialogKey, mode: 'compare', busy: false, loading: false, error: '', canReload: false, comparison: null,
    versions: [base, { id: row.id, version: row.version }],
  })
  notice.value = ''
  void loadDetail(target)
}
function compareBodies(details) {
  const [left, right] = details
  const sides = details.map(({ id, version, summary, publishedAt }) => ({ id, version, summary, publishedAt }))
  if (left.body === right.body) return { sides, equal: true }
  const before = left.body.split('\n'), after = right.body.split('\n')
  const limit = Math.min(before.length, after.length)
  let start = 0, suffix = 0
  // A linear scan of the bounded bodies, not an unbounded edit-distance matrix.
  while (start < limit && before[start] === after[start]) start++
  while (suffix < limit - start && before[before.length - 1 - suffix] === after[after.length - 1 - suffix]) suffix++
  for (const [index, lines] of [before, after].entries()) {
    const end = lines.length - suffix
    sides[index].change = { from: start + 1, to: end, text: lines.slice(start, end).join('\n') }
  }
  return { sides, equal: false }
}
async function loadComparison(target, owner, live) {
  target.loading = true; target.error = ''; target.canReload = false; target.comparison = null
  try {
    const details = []
    for (const { id, version } of target.versions) {
      const result = await adminRequest(() => getAgreementRelease(agreementScope.value, id), owner)
      if (!live()) return
      const detail = result?.data
      if (result?.status !== 200 || detail?.id !== id || !matchesScope(detail) || detail.version !== version || !validContent(detail) ||
          typeof detail.publishedAt !== 'string' || !Number.isFinite(Date.parse(detail.publishedAt)) ||
          !detail.summary.trim() || utf8.encode(detail.summary).length > 8192 ||
          !detail.body.trim() || utf8.encode(detail.body).length > 256 * 1024) {
        target.error = result?.status === 404 ? '其中一个发布版本已不存在；请刷新列表。' : '比较所需的发布版本读取失败，请重试。'
        target.canReload = result?.status !== 404
        return
      }
      details.push(detail)
    }
    target.comparison = compareBodies(details)
  } catch {
    if (live()) { target.error = '比较所需的发布版本读取失败，请重试。'; target.canReload = true }
  } finally {
    if (live()) target.loading = false
  }
}
function openDialog(mode, id, version) {
  if (dialog.value || (mode !== 'create' && !validId(id))) return
  const target = dialog.value = reactive({
    key: ++dialogKey, mode, id, version, detail: null, busy: false, error: '', reviewed: false,
    loading: false, locked: false, canReload: false, canEdit: false,
    form: mode === 'create' ? { version: '', summary: '', body: '', revision: 0 } : null,
  })
  notice.value = ''
  if (mode !== 'create' && mode !== 'copy') loadDetail(target)
}
function openCopyRelease(row) {
  if (validReleaseSelection(row)) openDialog('copy', row.id, row.version)
}
function editPublishDraft(target) {
  if (dialog.value !== target || target.mode !== 'publish' || !target.canEdit || target.busy) return
  closeDialog()
  openDialog('edit', target.id)
}
async function openDiagnosticsTemplate() {
  if (dialog.value) return
  openDialog('create')
  const target = dialog.value, owner = capture()
  const live = () => owner() && dialog.value === target
  target.loading = true; target.form = null
  try {
    const result = await adminRequest(() => getDiagnosticAgreementTemplate(agreementScope.value), owner)
    if (!live()) return
    const { version, summary, body } = result.data || {}
    if (result.status !== 200 || !matchesScope(result.data) || version !== 'v1.0' || !validContent({ version, summary, body })) {
      throw new Error('diagnostics template unavailable')
    }
    target.form = { version, summary, body, revision: 0 }
  } catch {
    if (live()) target.error = '未能读取协议模板，请关闭后重试。'
  } finally {
    if (live()) target.loading = false
  }
}
function openDelete(row) {
  if (dialog.value) return
  const ids = row ? [row.id] : drafts.rows.map(row => row.id).filter(id => selected.value.includes(id))
  if (!ids.length || !ids.every(validId)) return
  notice.value = ''
  dialog.value = reactive({ key: ++dialogKey, mode: 'delete', ids, batch: !row, version: row?.version, busy: false, locked: false, error: '' })
}
function closeDialog() {
  if (!dialog.value?.busy) dialog.value = null
}
async function loadDetail(target) {
  if (!authorized.value || dialog.value !== target || target.busy || target.loading) return
  const owner = capture(), live = () => owner() && dialog.value === target
  if (target.mode === 'compare') return loadComparison(target, owner, live)
  const isRelease = target.mode === 'release'
  target.loading = true; target.error = ''; target.canReload = false; target.canEdit = false; target.locked = false
  target.detail = null; target.form = null; target.reviewed = false
  try {
    const result = await adminRequest(() => isRelease
      ? getAgreementRelease(agreementScope.value, target.id) : getAgreementDraft(agreementScope.value, target.id), owner)
    if (!live()) return
    const detail = isRelease ? result.data : result.data?.draft
    const contentValid = target.mode === 'edit' ? validEditableDraftContent(detail) : validContent(detail)
    if (result.status !== 200 || detail?.id !== target.id || !matchesScope(result.data) || !matchesScope(detail) || !contentValid ||
        (isRelease ? !detail.publishedAt : !validId(detail.revision) || result.data.type !== 'user_agreement' || result.data.audience !== 'all_devices')) {
      target.error = result.status === 404 ? '该协议已不存在；请刷新列表。' : '协议正文读取失败，请重试。'
      target.canReload = result.status !== 404
      return
    }
    target.detail = detail
    if (target.mode === 'edit') {
      const { version, summary, body, revision } = detail
      target.form = { version, summary, body, revision }
    }
  } catch {
    if (live()) { target.error = '协议正文读取失败，请重试。'; target.canReload = true }
  } finally {
    if (live()) target.loading = false
  }
}
const unknownMutation = '操作结果未确认。请取消当前操作，先刷新列表核对，勿重复提交。'
function lockUnconfirmed(target) {
  target.error = unknownMutation
  target.locked = true
}
async function commitDialog(target) {
  if (!authorized.value || !target || dialog.value !== target || target.busy || target.locked || target.loading) return
  const selectedScope = agreementScope.value
  const { mode, id, form, detail } = target
  const saving = mode === 'create' || mode === 'edit'
  if (saving ? !form || draftError.value : mode === 'publish' ? !detail || !target.reviewed : !['copy', 'delete'].includes(mode)) return
  const owner = capture(), live = () => owner() && dialog.value === target
  const { ids, batch } = target
  target.busy = true; target.reviewed = false; target.error = ''
  try {
    const result = await adminRequest(() => saving ? saveAgreementDraft(selectedScope, id, { ...form }) :
      mode === 'publish' ? publishAgreementDraft(selectedScope, id, detail.revision) :
        mode === 'copy' ? copyAgreementReleaseToDraft(selectedScope, id) :
          batch ? deleteAgreementDrafts(selectedScope, ids) : deleteAgreementDraft(selectedScope, ids[0]), owner)
    if (!live()) return
    const { status, data } = result
    if (status !== 200) {
      if (mode === 'publish' && status === 409 && data?.code === 'version_already_published') {
        target.error = '版本 ' + detail.version + ' 已发布。请为草稿填写未使用的新版本号，再重新审阅并发布。'
        target.locked = true; target.canEdit = true
      } else if (mode === 'publish' && status === 400 && data?.code === 'reserved_version_content_mismatch') {
        target.error = detail.version + ' 的摘要和正文必须与已审定模板完全一致；如需发布这些修改，请填写未保留的新版本号。'
        target.locked = true; target.canEdit = true
      } else if (status === 409) {
        target.error = '版本冲突：草稿修订已改变、协议已发布或版本号已使用。请核对后再操作。'
        target.locked = true; target.canReload = mode === 'edit' || mode === 'publish'
      } else if (status === 404) {
        target.error = mode === 'copy' ? '目标发布版本不存在；请刷新发布版本。' : '目标草稿已不存在；请刷新列表。'
        target.locked = true
      } else if (status === 400) target.error = '服务端未接受本次提交，请检查填写内容。'
      else lockUnconfirmed(target)
      return
    }
    const recorded = saving ? validId(data?.id) && (!id || id === data.id) && data.revision === form.revision + 1 :
      mode === 'publish' ? validId(data?.id) && data.draftId === id && data.revision === detail.revision &&
        data.version === detail.version && Boolean(data.publishedAt) :
        mode === 'copy' ? validId(data?.id) && data.revision === 1 && data.version === target.version && validContent(data) :
          batch ? Array.isArray(data) && data.length === ids.length && ids.every(id => data.includes(id)) : data?.deleted === ids[0]
    if (!recorded || !matchesScope(data)) { lockUnconfirmed(target); return }
    notice.value = saving ? '草稿已保存。' : mode === 'publish' ? '协议 ' + data.version + ' 已发布。' :
      mode === 'copy' ? '已复制协议 ' + data.version + ' 到草稿箱。' : '已删除 ' + ids.length + ' 个草稿。'
    dialog.value = null
    if (mode === 'publish' && selectedScope === 'webui' && notifyWebAgreementRequired()) return
    loadPage('drafts', 0)
    if (mode === 'publish') {
      loadPage('releases', 0)
      if (!applied.value.version) loadPage('records', 0)
    }
  } catch {
    if (live()) lockUnconfirmed(target)
  } finally {
    if (live()) target.busy = false
  }
}
</script>

<style scoped>
.agreement-access { padding: 20px 24px; }
.agreement-panels, .agreement-tab-stack { display: grid; grid-template-columns: minmax(0, 1fr); gap: 20px; min-width: 0; }
.agreement-scope { display: flex; flex-wrap: wrap; gap: 8px; }
.agreement-scope .ant-btn { min-height: 36px; height: auto; white-space: normal; }
@media (max-width: 560px) {
  .agreement-scope { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .agreement-scope .ant-btn { padding-inline: 6px; min-height: 40px; }
}
.record-filter, .row-actions, .paging { display: flex; flex-wrap: wrap; gap: 8px; }
.exam-record-state { margin-bottom: 12px; }
.exam-record-note { min-width: 170px; }
.record-filter { align-items: start; gap: 12px; margin-bottom: 16px; }
.record-filter label { width: min(100%, 180px); }
.record-filter label.time-filter { width: min(100%, 240px); }
.record-filter .row-actions { align-self: end; }
.record-filter label, .draft-form label { display: grid; grid-template-columns: minmax(0, 1fr); gap: 4px; }
.current-release > p { color: var(--console-muted); }
.record-filter input:not([type='checkbox']), .record-filter select, .draft-form input, .draft-form textarea {
  width: 100%; padding: 6px 8px; color: var(--console-text); background: var(--console-surface);
  border: 1px solid var(--console-border); border-radius: 6px;
}
.record-filter .unbound-check { display: flex; align-items: center; align-self: end; width: auto; min-height: 32px; }
.draft-form { display: grid; gap: 12px; }
.contact-form { grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); align-items: end; }
.table-scroll { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; }
th, td { text-align: start; padding: 8px 12px; border-bottom: 1px solid var(--console-border); }
th { white-space: nowrap; }
.paging { align-items: center; justify-content: end; margin-top: 16px; }
.device-principal { min-width: 11em; overflow-wrap: anywhere; }
.device-principal small { display: block; color: var(--console-muted); margin-top: 2px; }
.summary { overflow-wrap: anywhere; white-space: pre-wrap; min-width: 12ch; }
.agreement-detail dl { display: grid; grid-template-columns: auto 1fr; gap: 6px 12px; margin: 12px 0; }
.agreement-detail dd { margin: 0; overflow-wrap: anywhere; }
.comparison-columns { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 280px), 1fr)); gap: 16px; }
.comparison-columns > article { min-width: 0; overflow-wrap: anywhere; }
.agreement-body { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 40vh; overflow: auto; padding: 12px; border: 1px solid var(--console-border); border-radius: 6px; }
.review-check { display: inline-flex; align-items: start; gap: 8px; min-height: 32px; }
.review-check input { margin-top: 4px; }
.dialog-error { color: var(--ant-color-error, #b42318); }
.notice { margin: 0; }
</style>
