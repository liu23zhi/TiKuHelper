<template>
  <div class="console-page review-rebate-admin-page">
    <ConsolePageHeading title="评价返现管理" description="按商店配置返现活动和赠金规则，查看提交记录并处理待审核申请。">
      <template #actions>
        <a-button :loading="loading" :disabled="!canManage() || loading || busy" @click="loadAll">刷新</a-button>
      </template>
    </ConsolePageHeading>

    <a-alert v-if="!canManage()" type="warning" show-icon class="page-alert" message="当前身份无评价返现管理权限，请使用管理员账号登录。" />

    <template v-if="canManage()">
      <ConsolePageTabs
        :model-value="activeTab"
        :tabs="tabs"
        aria-label="评价返现管理页签"
        @update:model-value="setActiveTab"
      />

      <div v-show="activeTab === 'config'" role="tabpanel">
      <section v-if="programFailure" class="page-alert">
        <RequestFailureAlert
          :key="programFailureContextKey"
          :failure="programFailure"
          :message="programLoaded ? '活动配置刷新失败，页面显示的仍是上次读取的结果。' : '活动配置尚未加载成功，请重试读取。'"
          :retryable="true"
          :busy="loading || savingProgram"
          :context-key="programFailureContextKey"
          :is-current="isCurrentProgramFailure"
          @retry="loadProgram"
        />
      </section>

      <!-- ── 活动配置 ────────────────────────────────────────────── -->
      <ConsolePanel title="活动配置" description="请在「扩展更新 → 商店更新设置」配置对应商店的扩展 ID，并在此启用活动。扩展测试模式和商店自动检查开关不影响评价返现。">
        <!-- 零活动是正常状态，不是读取失败：全新部署第一次进来就是这里。
             用 info（不是 warning/error）告诉管理员「还没建过」，而不是让他以为系统坏了。 -->
        <a-alert
          v-if="programMissing"
          type="info"
          show-icon
          class="status-alert"
          message="尚未创建评价返现活动"
          description="填写下方配置并保存即可创建。活动启用且对应商店的扩展 ID 生效后，用户才能提交申请。"
        />
        <a-alert
          v-if="programAvailabilityNotice" class="status-alert" show-icon
          :type="programAvailabilityNotice.type" :message="programAvailabilityNotice.message"
        />
        <!-- 「保存被拒」的原因如果是功能缺口（而不是网络/后端故障），
             必须单独说清，否则管理员会反复重试并以为是偶发故障。 -->
        <a-alert
          v-if="programWarning"
          :key="programWarningContextKey"
          type="warning"
          show-icon
          class="status-alert"
          :message="programWarning"
        />
        <a-form layout="vertical" class="config-form" :disabled="loading || savingProgram">
          <div class="config-grid">
            <a-form-item label="商店">
              <a-radio-group :value="programSource" :disabled="loading || busy" @update:value="selectProgramSource">
                <a-radio-button value="edge">Edge</a-radio-button>
                <a-radio-button value="chrome">Chrome</a-radio-button>
              </a-radio-group>
            </a-form-item>
            <a-form-item label="活动名称" :html-for="fieldId('programName')">
              <a-input :id="fieldId('programName')" :value="programForm.name" @update:value="value => setProgramField('name', value)" placeholder="例如：商店评价返现" />
            </a-form-item>
            <a-form-item label="每账号可领次数" :html-for="fieldId('maxClaimsPerUser')">
              <a-input-number :id="fieldId('maxClaimsPerUser')" :value="programForm.maxClaimsPerUser" :min="0" :max="1" :precision="0" style="width: 100%" @update:value="value => setProgramField('maxClaimsPerUser', value)" />
              <div class="hint">0 表示暂停该商店提交；1 表示该商店每账号限领 1 次（与后端上限一致）。</div>
            </a-form-item>
            <a-form-item label="每账号可领金额（元）" :html-for="fieldId('maxAmountPerUser')">
              <a-input-number :id="fieldId('maxAmountPerUser')" :value="programForm.maxAmountPerUser" :min="0" :precision="6" style="width: 100%" @update:value="value => setProgramField('maxAmountPerUser', value)" />
            </a-form-item>
            <a-form-item label="Agent 置信度门槛" :html-for="fieldId('minAgentConfidence')">
              <a-input-number :id="fieldId('minAgentConfidence')" :value="programForm.minAgentConfidence" :min="0" :max="1" :step="0.05" :precision="2" style="width: 100%" @update:value="value => setProgramField('minAgentConfidence', value)" />
              <div class="hint">0–1 之间。低于此值的提交会被标记并强制人工复核。</div>
            </a-form-item>
            <a-form-item label="政策版本" :html-for="fieldId('policyVersion')">
              <a-input :id="fieldId('policyVersion')" :value="programForm.policyVersion" @update:value="value => setProgramField('policyVersion', value)" placeholder="用于在发放记录里保留当时口径" />
            </a-form-item>
            <a-form-item label="启用活动" :html-for="fieldId('programEnabled')">
              <a-switch :id="fieldId('programEnabled')" :checked="programForm.enabled" checked-children="开启" un-checked-children="关闭" @update:checked="value => setProgramField('enabled', value === true)" />
            </a-form-item>
          </div>

          <p v-if="programValidation" class="form-error" role="alert">{{ programValidation }}</p>
          <a-space wrap>
            <a-button type="primary" :loading="savingProgram" :disabled="loading || busy || !programLoaded || !!programValidation" @click="saveProgram">保存活动配置</a-button>
            <a-button :disabled="loading || busy || !programLoaded" @click="resetProgramForm">还原</a-button>
          </a-space>
        </a-form>
        <a-alert v-if="programSaved" type="success" show-icon class="status-alert" message="活动配置已保存" />
      </ConsolePanel>

      <!-- ── 规则表 ──────────────────────────────────────────────── -->
      <ConsolePanel title="规则表" description="区间可以重叠，按优先级从高到低取第一条命中；都不命中时金额为 0。">
        <template #actions>
          <a-button type="primary" :disabled="loading || busy" @click="openRuleDialog()">新增规则</a-button>
        </template>

        <section v-if="rulesFailure" class="status-alert">
          <RequestFailureAlert
            :key="rulesFailureContextKey"
            :failure="rulesFailure"
            :message="rulesLoaded ? '规则表刷新失败，页面显示的仍是上次读取的结果。' : '规则表尚未加载成功，请重试读取。'"
            :retryable="true"
            :busy="loading || savingRule"
            :context-key="rulesFailureContextKey"
            :is-current="isCurrentRulesFailure"
            @retry="loadRules"
          />
        </section>
        <a-alert v-else-if="ruleWarning" type="warning" show-icon :message="ruleWarning" class="status-alert" />

        <ConsoleTableShell v-if="rules.length" label="评价返现规则表">
          <a-table table-layout="fixed" :data-source="rules" :columns="ruleColumns" :pagination="false" row-key="id" size="small" :scroll="{ x: sumTableColumnWidths(ruleColumns, 150) }">
            <template #bodyCell="{ column, record }">
              <span v-if="column.key === 'id'">{{ record.id ?? '-' }}</span>
              <span v-else-if="column.key === 'stars'">{{ rangeText(record.minStars, record.maxStars) }}</span>
              <span v-else-if="column.key === 'contentScore'">{{ rangeText(record.minContentScore, record.maxContentScore) }}</span>
              <span v-else-if="column.key === 'amount'" class="money-cell">{{ moneyText(record.amount) }}</span>
              <span v-else-if="column.key === 'priority'">{{ record.priority ?? '—' }}</span>
              <a-tag v-else-if="column.key === 'enabled'" :color="record.enabled === false ? 'default' : 'green'">{{ record.enabled === false ? '已停用' : '已启用' }}</a-tag>
              <span v-else-if="column.key === 'remark'" class="note-cell">{{ record.remark || '—' }}</span>
              <a-tag v-else-if="column.key === 'ruleAction'" :color="RULE_ACTION[normalizeRuleAction(record.action)].color">
                {{ RULE_ACTION[normalizeRuleAction(record.action)].label }}
              </a-tag>
              <a-space v-else-if="column.key === 'action'" wrap>
                <a-button type="link" :disabled="loading || busy" @click="openRuleDialog(record)">编辑</a-button>
                <a-button type="link" danger :disabled="loading || busy" data-rule-delete @click="openDeleteRuleDialog(record)">删除</a-button>
              </a-space>
            </template>
          </a-table>
        </ConsoleTableShell>
        <a-empty v-else-if="rulesLoaded && !loading" description="还没有配置任何规则；没有规则时所有提交都会判为未达门槛。" />
      </ConsolePanel>

      </div>

      <div v-show="activeTab === 'notify'" role="tabpanel">
        <!-- ── 待人工通知（TODO.md §16.5）────────────────────────────── -->
        <ReviewRebateNotificationSettingsPanel />
      </div>

      <div v-show="activeTab === 'claims'" role="tabpanel">
      <!-- ── 待审列表 ────────────────────────────────────────────── -->
      <ConsolePanel title="提交列表" description="置信度低于门槛的行会有标记；批准会按命中规则发放赠金，拒绝必须填写理由。">
        <template #actions>
          <a-button :loading="loadingClaims" :disabled="loading || busy" @click="loadClaims">刷新提交</a-button>
        </template>

        <!-- 筛选。时间控件**追加在末尾**（在状态、用户 ID 之后）：
             位置选择器（querySelector 取第一个同类元素）在新增同级控件时会选错，
             保持既有控件顺序不变可以避免整类误点。 -->
        <a-form :model="claimFilters" layout="inline" class="claim-filter-form filter-form" :onFinish="reloadClaims">
          <a-form-item label="状态" :html-for="fieldId('claimStatusFilter')">
            <a-select
              :id="fieldId('claimStatusFilter')"
              :value="claimFilters.status"
              :options="claimStatusOptions"
              allow-clear
              placeholder="全部状态"
              class="filter-status"
              :disabled="loading || busy"
              @update:value="value => setClaimFilter('status', value)"
              @change="reloadClaims"
            />
          </a-form-item>
          <a-form-item label="用户 ID" :html-for="fieldId('claimUserIdFilter')">
            <a-input
              :id="fieldId('claimUserIdFilter')"
              :value="claimFilters.userId"
              inputmode="numeric"
              allow-clear
              placeholder="精确账户 ID"
              class="filter-id"
              :disabled="loading || busy"
              @update:value="value => setClaimFilter('userId', value)"
              @press-enter="reloadClaims"
            />
          </a-form-item>
          <a-form-item label="提交起始日" :html-for="fieldId('claimCreatedFromFilter')">
            <a-input
              :id="fieldId('claimCreatedFromFilter')"
              :value="claimFilters.createdFrom"
              type="date"
              class="filter-date"
              :disabled="loading || busy"
              @update:value="value => setClaimFilter('createdFrom', value)"
              @change="reloadClaims"
            />
          </a-form-item>
          <a-form-item label="提交截止日" :html-for="fieldId('claimCreatedToFilter')">
            <a-input
              :id="fieldId('claimCreatedToFilter')"
              :value="claimFilters.createdTo"
              type="date"
              class="filter-date"
              :disabled="loading || busy"
              @update:value="value => setClaimFilter('createdTo', value)"
              @change="reloadClaims"
            />
          </a-form-item>
          <a-form-item>
            <a-space wrap>
              <a-button type="primary" html-type="submit" :loading="loadingClaims" :disabled="loading || busy">查询</a-button>
              <a-button :disabled="loading || busy" @click="resetClaimFilters">重置筛选</a-button>
            </a-space>
          </a-form-item>
        </a-form>
        <p v-if="claimFilterError" class="form-error" role="alert">{{ claimFilterError }}</p>

        <section v-if="claimsFailure" class="status-alert">
          <RequestFailureAlert
            :key="claimsFailureContextKey"
            :failure="claimsFailure"
            :message="claimsLoaded ? '提交列表刷新失败，页面显示的仍是上次读取的结果。' : '提交列表尚未加载成功，请重试读取。'"
            :retryable="true"
            :busy="loadingClaims || deciding"
            :context-key="claimsFailureContextKey"
            :is-current="isCurrentClaimsFailure"
            @retry="loadClaims"
          />
        </section>
        <a-alert v-else-if="decisionWarning" type="warning" show-icon :message="decisionWarning" class="status-alert" />
        <a-alert v-if="scoreWarning" type="warning" show-icon :message="scoreWarning" class="status-alert" />

        <ConsoleTableToolbar
          v-if="claims.length"
          :density="tableDensity"
          @update:density="setTableDensity"
        >
          <template #columns>
            <TableColumnSettings
              :model-value="claimSelectedColumnKeys"
              :options="claimColumnOptions"
              :has-custom-order="claimHasCustomOrder"
              :context-key="claimColumnScopeKey"
              @update:model-value="setClaimSelectedColumnKeys"
              @update:order="setClaimOrderedColumnKeys"
              @reset-order="resetClaimColumnOrder"
              @reset="resetClaimColumns"
            />
          </template>
        </ConsoleTableToolbar>

        <ConsoleTableShell v-if="claims.length" label="评价返现提交列表">
          <a-table table-layout="fixed" :data-source="claims" :columns="visibleClaimColumns" :loading="loadingClaims" :pagination="false" row-key="id" :size="tableDensity" :scroll="{ x: sumTableColumnWidths(visibleClaimColumns) }">
            <template #bodyCell="{ column, record }">
              <span v-if="column.key === 'id'">{{ record.id ?? '-' }}</span>
              <UserEntityLink v-else-if="column.key === 'username'" :user-id="record.userId" :username="record.username" />
              <a-tag v-else-if="column.key === 'status'" :color="claimStatusColor(record.status)">{{ claimStatusLabel(record.status) }}</a-tag>
              <span v-else-if="column.key === 'screenshot'">
                <a-button v-if="record.screenshotUrl" type="link" size="small" @click="openScreenshot(record)">
                  查看截图
                </a-button>
                <span v-else class="action-disabled">无图</span>
              </span>
              <span v-else-if="column.key === 'source'">{{ record.source === 'chrome' ? 'Chrome' : 'Edge' }}</span>
              <span v-else-if="column.key === 'agentScore'">
                {{ buildAgentScore(record) }}
                <a-tag v-if="scorerLabel(record)" :color="scorerColor(record)" class="scorer-tag">{{ scorerLabel(record) }}</a-tag>
              </span>
              <span v-else-if="column.key === 'agentConfidence'" :class="{ 'is-low-confidence': isLowConfidence(record) }">
                {{ formatConfidence(record) }}
                <a-tag v-if="isLowConfidence(record)" color="orange" class="low-tag">低于门槛</a-tag>
              </span>
              <div v-else-if="column.key === 'agentScoreState'" class="score-phase">
                <a-tag :color="SCORE_STATE[scoreState(record)].color">{{ SCORE_STATE[scoreState(record)].label }}</a-tag>
                <a-button
                  v-if="canScore(record)"
                  type="link"
                  size="small"
                  :disabled="loading || busy"
                  @click="submitScore(record)"
                >{{ scoreState(record) === 'failed' ? '重试评分' : '开始评分' }}</a-button>
              </div>
              <span v-else-if="column.key === 'matchedRule'">{{ record.matchedRuleId ?? '—' }}</span>
              <span v-else-if="column.key === 'awardAmount'" class="money-cell">{{ moneyText(record.awardAmount) }}</span>
              <span v-else-if="column.key === 'createdAt'" class="time-cell">{{ formatDateTime(record.createdAt) }}</span>
              <a-space v-else-if="column.key === 'action'" :size="4" class="claim-actions">
                <template v-if="isReviewable(record)">
                  <!--
                    窄屏收纳（TODO.md §16.4 第三项）：并排两个链接按钮会把操作列
                    撑到横向滚动条外，运营在手机上根本点不到「拒绝」。
                  -->
                  <a-dropdown v-if="narrowActions" :trigger="['click']">
                    <a-button size="small" :disabled="loading || busy" data-claim-more>更多操作</a-button>
                    <template #overlay>
                      <a-menu>
                        <a-menu-item key="approve" @click="openDecisionDialog(record, 'approve')">批准</a-menu-item>
                        <a-menu-item key="reject" @click="openDecisionDialog(record, 'reject')">拒绝</a-menu-item>
                      </a-menu>
                    </template>
                  </a-dropdown>
                  <template v-else>
                    <a-button type="link" :disabled="loading || busy" data-claim-approve @click="openDecisionDialog(record, 'approve')">批准</a-button>
                    <a-button type="link" danger :disabled="loading || busy" data-claim-reject @click="openDecisionDialog(record, 'reject')">拒绝</a-button>
                  </template>
                </template>
                <a-button v-else-if="['approved', 'clawed_back'].includes(record.status)" type="link" :disabled="loading || busy" @click="verificationRecord = record">重核验与追缴</a-button>
                <span v-else class="action-disabled">{{ claimStatusLabel(record.status) }}</span>
              </a-space>
            </template>
          </a-table>
        </ConsoleTableShell>
        <a-empty v-else-if="claimsLoaded && !loadingClaims" description="当前没有待处理的提交" />
        <a-pagination
          v-if="claimTotal > Math.min(claimPageSize, 10)"
          aria-label="评价返现提交分页"
          size="small"
          :current="claimPage"
          :page-size="claimPageSize"
          :total="claimTotal"
          :show-size-changer="true"
          :page-size-options="['10', '20', '50', '100']"
          :disabled="loading || busy"
          @change="changeClaimPage"
        />
      </ConsolePanel>
      </div>

      <a-modal
        v-if="screenshotPreview.open"
        :open="screenshotPreview.open"
        title="查看提交截图"
        :footer="null"
        @cancel="closeScreenshot"
      >
        <p v-if="screenshotPreview.loading" role="status">正在加载截图…</p>
        <p v-else-if="screenshotPreview.error" class="form-error" role="alert">{{ screenshotPreview.error }}</p>
        <img
          v-else-if="screenshotPreview.url"
          :key="screenshotPreview.url"
          class="screenshot-preview"
          :src="screenshotPreview.url"
          alt="提交截图"
          @error="onScreenshotImageError"
        />
      </a-modal>

      <ReviewRebateVerificationDialog
        v-if="verificationRecord"
        :record="verificationRecord"
        :can-manage="canManage"
        @close="verificationRecord = null"
        @changed="loadClaims"
      />

      <!-- ── 规则编辑弹窗 ────────────────────────────────────────── -->
      <a-modal
        v-if="ruleDialogOpen"
        :key="ruleDialogKey"
        :open="ruleDialogOpen"
        :title="editingRuleId ? '编辑规则' : '新增规则'"
        ok-text="保存"
        cancel-text="取消"
        :confirm-loading="savingRule"
        :closable="!savingRule"
        :mask-closable="!savingRule"
        :keyboard="!savingRule"
        :cancel-button-props="{ disabled: savingRule }"
        :ok-button-props="{ disabled: savingRule || !!ruleFormError }"
        :wrap-props="{ 'aria-modal': true }"
        @ok="saveRule"
        @cancel="closeRuleDialog"
      >
        <a-form layout="vertical" :disabled="savingRule">
          <div class="rule-form-grid">
            <a-form-item label="星数下限" :html-for="fieldId('minStars')" required>
              <a-input-number :id="fieldId('minStars')" :value="ruleForm.minStars" :min="1" :max="5" :precision="0" style="width: 100%" @update:value="value => setRuleField('minStars', value)" />
            </a-form-item>
            <a-form-item label="星数上限" :html-for="fieldId('maxStars')" required>
              <a-input-number :id="fieldId('maxStars')" :value="ruleForm.maxStars" :min="1" :max="5" :precision="0" style="width: 100%" @update:value="value => setRuleField('maxStars', value)" />
            </a-form-item>
            <a-form-item label="内容分下限" :html-for="fieldId('minContentScore')" required>
              <a-input-number :id="fieldId('minContentScore')" :value="ruleForm.minContentScore" :min="1" :max="10" :precision="0" style="width: 100%" @update:value="value => setRuleField('minContentScore', value)" />
            </a-form-item>
            <a-form-item label="内容分上限" :html-for="fieldId('maxContentScore')" required>
              <a-input-number :id="fieldId('maxContentScore')" :value="ruleForm.maxContentScore" :min="1" :max="10" :precision="0" style="width: 100%" @update:value="value => setRuleField('maxContentScore', value)" />
            </a-form-item>
            <a-form-item label="发放金额（元）" :html-for="fieldId('ruleAmount')" required>
              <a-input-number :id="fieldId('ruleAmount')" :value="ruleForm.amount" :min="0" :precision="6" style="width: 100%" @update:value="value => setRuleField('amount', value)" />
            </a-form-item>
            <a-form-item label="优先级" :html-for="fieldId('rulePriority')">
              <a-input-number :id="fieldId('rulePriority')" :value="ruleForm.priority" :precision="0" style="width: 100%" @update:value="value => setRuleField('priority', value)" />
              <div class="hint">多条命中时取优先级最大的一条。</div>
            </a-form-item>
            <a-form-item label="命中后动作" :html-for="fieldId('ruleAction')">
              <a-select
                :id="fieldId('ruleAction')"
                :value="ruleForm.action"
                :options="ruleActionOptions"
                @update:value="value => setRuleField('action', value)"
              />
              <div class="hint">人工复核 = 交给人判（默认）；自动批准/驳回只在真实模型评分且置信度达标时执行。</div>
            </a-form-item>
            <a-form-item
              v-if="ruleForm.action === 'reject'"
              label="驳回理由（面向用户）"
              :html-for="fieldId('ruleRejectReason')"
              required
            >
              <a-input
                :id="fieldId('ruleRejectReason')"
                data-rule-reject-reason
                :value="ruleForm.rejectReason"
                placeholder="例如：截图与评价内容不一致"
                @update:value="value => setRuleField('rejectReason', value)"
              />
            </a-form-item>
            <a-form-item label="启用规则" :html-for="fieldId('ruleEnabled')">
              <a-switch :id="fieldId('ruleEnabled')" :checked="ruleForm.enabled" @update:checked="value => setRuleField('enabled', value === true)" />
            </a-form-item>
            <a-form-item label="备注" :html-for="fieldId('ruleRemark')">
              <a-input :id="fieldId('ruleRemark')" :value="ruleForm.remark" @update:value="value => setRuleField('remark', value)" placeholder="例如：5星 + 内容分 10 → 1.00" />
            </a-form-item>
          </div>
          <p v-if="ruleFormError" class="form-error" role="alert">{{ ruleFormError }}</p>
          <RequestFailureAlert
            v-if="ruleDialogFailure"
            :key="ruleDialogFailureContextKey"
            :failure="ruleDialogFailure"
            message="规则保存失败，请核对后重试。"
            :busy="savingRule"
            :context-key="ruleDialogFailureContextKey"
            :is-current="isCurrentRuleDialogFailure"
          />
        </a-form>
      </a-modal>

      <!-- ── 删除规则弹窗（后端强校验 ?reason= ≥ 2 字） ────────────── -->
      <a-modal
        v-if="deleteRuleDialogOpen"
        :key="deleteRuleDialogKey"
        :open="deleteRuleDialogOpen"
        title="删除返现规则"
        ok-text="确认删除"
        cancel-text="取消"
        :confirm-loading="savingRule"
        :closable="!savingRule"
        :mask-closable="!savingRule"
        :keyboard="!savingRule"
        :cancel-button-props="{ disabled: savingRule }"
        :ok-button-props="{ danger: true, disabled: savingRule || !!deleteRuleValidation }"
        :wrap-props="{ 'aria-modal': true }"
        data-rule-delete-modal
        @ok="confirmDeleteRule"
        @cancel="closeDeleteRuleDialog"
      >
        <p v-if="deleteRuleTarget" class="delete-rule-summary">
          即将删除规则 #{{ deleteRuleTarget.id }}（星数 {{ rangeText(deleteRuleTarget.minStars, deleteRuleTarget.maxStars) }}，内容分 {{ rangeText(deleteRuleTarget.minContentScore, deleteRuleTarget.maxContentScore) }}，金额 {{ moneyText(deleteRuleTarget.amount) }}）。删除原因必填，将连同完整规则快照写入审计日志。
        </p>
        <a-form layout="vertical" :disabled="savingRule">
          <a-form-item label="删除原因" required :html-for="fieldId('deleteRuleReason')">
            <a-input
              :id="fieldId('deleteRuleReason')"
              data-rule-delete-reason
              :value="deleteRuleReason"
              :maxlength="255"
              placeholder="至少 2 个字，如：活动规则已调整"
              @update:value="updateDeleteRuleReason"
            />
          </a-form-item>
        </a-form>
        <p v-if="deleteRuleValidation" class="form-error" role="alert">{{ deleteRuleValidation }}</p>
        <p v-else-if="deleteRuleWarning" class="form-error" role="alert">{{ deleteRuleWarning }}</p>
        <RequestFailureAlert
          v-if="deleteRuleDialogFailure"
          :key="deleteRuleDialogFailureContextKey"
          :failure="deleteRuleDialogFailure"
          message="删除规则失败，请核对后重试。"
          :busy="savingRule"
          :context-key="deleteRuleDialogFailureContextKey"
          :is-current="isCurrentDeleteRuleDialogFailure"
        />
      </a-modal>

      <!-- ── 审核结论弹窗 ────────────────────────────────────────── -->
      <a-modal
        v-if="decisionDialogOpen"
        :key="decisionDialogKey"
        :open="decisionDialogOpen"
        :title="decisionForm.decision === 'approve' ? '批准这条评价返现？' : '拒绝这条评价返现？'"
        ok-text="提交结论"
        cancel-text="取消"
        :confirm-loading="deciding"
        :closable="!deciding"
        :mask-closable="!deciding"
        :keyboard="!deciding"
        :cancel-button-props="{ disabled: deciding }"
        :ok-button-props="{ disabled: deciding || !!decisionValidation, danger: decisionForm.decision === 'reject' }"
        :wrap-props="{ 'aria-modal': true }"
        @ok="submitDecision"
        @cancel="closeDecisionDialog"
      >
        <a-descriptions :column="1" size="small" bordered class="decision-summary">
          <a-descriptions-item label="提交号">{{ decisionRecord.id ?? '—' }}</a-descriptions-item>
          <a-descriptions-item label="用户">{{ buildUserName(decisionRecord.username, decisionRecord.userId) }}</a-descriptions-item>
          <a-descriptions-item label="Agent 打分">{{ buildAgentScore(decisionRecord) }}</a-descriptions-item>
          <a-descriptions-item label="打分理由">
            <span class="note-cell">{{ decisionRecord.agentRationale || '—' }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="置信度">
            <span :class="{ 'is-low-confidence': isLowConfidence(decisionRecord) }">{{ formatConfidence(decisionRecord) }}</span>
            <a-tag v-if="isLowConfidence(decisionRecord)" color="orange" class="low-tag">低于门槛</a-tag>
          </a-descriptions-item>
          <a-descriptions-item label="命中规则">{{ decisionRecord.matchedRuleId ?? '—' }}</a-descriptions-item>
          <a-descriptions-item label="拟发放金额">{{ moneyText(decisionRecord.awardAmount) }}</a-descriptions-item>
        </a-descriptions>
        <a-form layout="vertical" :disabled="deciding">
          <a-form-item
            :label="decisionForm.decision === 'reject' ? '拒绝理由（必填）' : '审核备注（可选）'"
            :html-for="fieldId('decisionNote')"
            :required="decisionForm.decision === 'reject'"
          >
            <a-textarea
              :id="fieldId('decisionNote')"
              :value="decisionForm.note"
              :rows="3"
              :maxlength="255"
              show-count
              :disabled="deciding"
              placeholder="说明审核依据"
              @update:value="updateDecisionNote"
            />
          </a-form-item>
        </a-form>
        <p v-if="decisionValidation" class="form-error" role="alert">{{ decisionValidation }}</p>
        <p v-else-if="decisionForm.decision === 'approve'" class="hint">批准后按命中金额发放到赠金；发放记录保留当时规则与政策版本。</p>
        <RequestFailureAlert
          v-if="decisionDialogFailure"
          :key="decisionDialogFailureContextKey"
          :failure="decisionDialogFailure"
          message="审核结论提交失败，请核对后重试。"
          :busy="deciding"
          :context-key="decisionDialogFailureContextKey"
          :is-current="isCurrentDecisionDialogFailure"
        />
      </a-modal>
    </template>
  </div>
</template>

<script>
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useId, watch } from 'vue'
import { useRoute } from 'vue-router'
import { Dropdown, message } from 'ant-design-vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePageTabs from '@/components/ConsolePageTabs.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import ConsoleTableShell from '@/components/ConsoleTableShell.vue'
import ConsoleTableToolbar from '@/components/ConsoleTableToolbar.vue'
import TableColumnSettings from '@/components/TableColumnSettings.vue'
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import { useQuerySyncedTab } from '@/composables/useQuerySyncedTab.mjs'
import { buildTablePreferenceScope, useTableDensityPreference, useTablePaginationPreferences } from '@/composables/useTablePreferences.mjs'
import { useTableColumnPreferences } from '@/composables/useTableColumnPreferences.mjs'
import {
  getReviewRebatePrograms,
  updateReviewRebateProgram,
  createReviewRebateProgram,
  getReviewRebateRules,
  createReviewRebateRule,
  updateReviewRebateRule,
  deleteReviewRebateRule,
  getReviewRebateClaims,
  getReviewRebateScreenshot,
  decideReviewRebateClaim,
  scoreReviewRebateClaim,
} from '@/api/ReviewRebateApi'
import { notifyReviewRebateAvailabilityChanged } from '@/utils/reviewRebateAvailability'
import ReviewRebateVerificationDialog from './VerificationDialog.vue'
import ReviewRebateNotificationSettingsPanel from '@/components/ReviewRebateNotificationSettingsPanel.vue'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { currentUserIdentity } from '@/utils/currentUserScope'
import { ensureRequestFailure } from '@/utils/requestFailureView.mjs'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'
import { REVIEW_REBATE_NARROW_QUERY, reviewRebateIsNarrowViewport } from '@/utils/reviewRebateViewport.js'

const CLAIM_STATUS = {
  submitted: { label: '已提交', color: 'blue' },
  scraping: { label: '抓取中', color: 'blue' },
  scored: { label: '已打分', color: 'cyan' },
  pending_review: { label: '待人工复核', color: 'gold' },
  approved: { label: '已通过', color: 'green' },
  clawed_back: { label: '已追缴', color: 'default' },
  rejected: { label: '已拒绝', color: 'red' },
  below_threshold: { label: '未达门槛', color: 'default' },
  duplicate: { label: '疑似重复', color: 'orange' },
  limit_reached: { label: '超出上限', color: 'orange' },
}
const REVIEWABLE = ['submitted', 'scraping', 'scored', 'pending_review']
// 这些状态由评分写入；批准/拒绝等终态也可来自未评分记录，不能作评分证据。
const SCORE_RESULT_STATUSES = ['scored', 'pending_review', 'below_threshold']
const SCORE_STATE = {
  unscored: { label: '待评分', color: 'default' },
  running: { label: '评分中', color: 'processing' },
  failed: { label: '评分失败', color: 'red' },
  scored: { label: '已评分', color: 'green' },
}
const scorerKind = record => String(record?.agentScorer || '').trim().toLowerCase()
const hasRecordedAgentScore = record => {
  if (Object.hasOwn(SCORE_STATE, record?.agentScoreState)) return record.agentScoreState === 'scored'
  // 旧 API 的专用评分证据仍可用于显示历史值，包括真零。
  return ['agent', 'stub'].includes(scorerKind(record))
    || SCORE_RESULT_STATUSES.includes(String(record?.status || '').trim().toLowerCase())
    || (typeof record?.agentRationale === 'string' && record.agentRationale.trim() !== '')
}

function readNonnegativeNumber(value) {
  if (!['number', 'string'].includes(typeof value) || String(value).trim() === '') return null
  const number = Number(value)
  return Number.isFinite(number) && number >= 0 ? number : null
}
function readPositiveInt(value) {
  const number = readNonnegativeNumber(value)
  return Number.isInteger(number) && number > 0 ? number : null
}
function readSignedInt(value) {
  if (!['number', 'string'].includes(typeof value) || String(value).trim() === '') return null
  const number = Number(value)
  return Number.isSafeInteger(number) ? number : null
}

const emptyProgramForm = () => ({
  name: '', storeUrl: '', extensionId: '', enabled: false,
  maxClaimsPerUser: 1, maxAmountPerUser: 5.04, minAgentConfidence: 0.6, policyVersion: '',
})
const emptyRuleForm = () => ({
  minStars: 5, maxStars: 5, minContentScore: 1, maxContentScore: 10,
  amount: 0, priority: 0, enabled: true, remark: '',
  // 默认人工复核：漏填动作绝不能落到 approve，否则一次表单疏忽就开始自动发钱。
  action: 'manual', rejectReason: '',
})
// 提交列表筛选的初值。status 用 undefined 让 a-select 显示 placeholder。
const emptyClaimFilters = () => ({ status: undefined, userId: '', createdFrom: '', createdTo: '' })

export default {
  name: 'ReviewRebateAdminPage',
  components: { ADropdown: Dropdown, ConsolePageHeading, ConsolePageTabs, ConsolePanel, ConsoleTableShell, ConsoleTableToolbar, TableColumnSettings, RequestFailureAlert, UserEntityLink, ReviewRebateVerificationDialog, ReviewRebateNotificationSettingsPanel },
  setup() {
    const route = useRoute()
    const { activeTab, setActiveTab } = useQuerySyncedTab({
      validTabs: ['claims', 'config', 'notify'],
      defaultTab: 'claims',
    })
    const tabs = [
      { key: 'claims', label: '提交审核' },
      { key: 'config', label: '活动与规则' },
      { key: 'notify', label: '待人工通知' },
    ]
    const prefix = 'review-rebate-admin-' + useId()
    const fieldId = field => `${prefix}-${field}`
    const mountedPath = route.path
    const { currentUser } = useCurrentUserDisplay()

    // 规则动作的展示口径。normalizeRuleAction 把未知/空值收敛成 manual：
    // 后端老数据没有 action 列时读回空串，界面必须显示「人工复核」而不是空白。
    const RULE_ACTION = {
      manual: { label: '人工复核', color: 'default' },
      approve: { label: '自动批准', color: 'green' },
      reject: { label: '自动驳回', color: 'red' },
    }
    const normalizeRuleAction = raw => (Object.hasOwn(RULE_ACTION, String(raw ?? '').toLowerCase()) ? String(raw).toLowerCase() : 'manual')
    const ruleActionOptions = [
      { value: 'manual', label: '人工复核' },
      { value: 'approve', label: '自动批准' },
      { value: 'reject', label: '自动驳回' },
    ]
    const narrowActions = ref(reviewRebateIsNarrowViewport())
    let narrowQuery = null
    const onNarrowChange = event => { narrowActions.value = event.matches === true }

    const loading = ref(false)
    const loadedProgram = ref(null)
    const programs = ref([])
    const programSource = ref('edge')
    const programAvailability = ref(null)
    const programAvailabilityNotice = computed(() => {
      const availability = programAvailability.value
      if (!availability) return null
      const store = programSource.value === 'chrome' ? 'Chrome' : 'Edge'
      switch (availability.reason) {
        case 'schema_unavailable': return { type: 'warning', message: '评价返现的数据表未就绪，暂时无法确认开放状态。' }
        case 'read_failed': return { type: 'warning', message: '暂时无法确认评价返现是否开放，请刷新重试。' }
        case 'invalid_store_source': return { type: 'warning', message: '发现已启用但商店来源无法识别的活动，请核对历史数据。' }
      }
      const selected = availability.stores?.find(item => item?.source === programSource.value)
      switch (selected?.reason) {
        case 'open': return { type: 'success', message: `${store} 活动已向用户开放。` }
        case 'disabled': return { type: 'info', message: `${store} 活动已关闭。` }
        case 'store_unconfigured': return { type: 'warning', message: `${store} 活动已启用，对应商店尚无生效的扩展 ID。请检查商店更新设置及环境变量覆盖。` }
        default: return null
      }
    })
    const programForm = reactive(emptyProgramForm())
    const programLoaded = ref(false)
    // programMissing 与 programLoaded 是两个不同的概念，不能合并：
    //   programLoaded  = 「这份数据读到了」（控「读取失败」红色告警）
    //   programMissing = 「读到了，但没有活动」（控「尚未创建」引导 + 禁用保存）
    // 合并的后果：要么零活动时显示假失败告警（用户看到的正是这个），
    // 要么真的读取失败时被当成「没有活动」而静默。
    const programMissing = ref(false)
    // programWarning 承载「保存被拒但原因不在页面上」的解释（当前只有
    // 「零活动 + 后端无创建接口」这一种）。与 programFailure 分开：
    // failure 是「请求失败」，warning 是「功能缺口」，处置方式不同。
    const programWarning = ref('')
    const programWarningContextKey = ref(0)
    const savingProgram = ref(false)
    const programSaved = ref(false)

    const rules = ref([])
    const rulesLoaded = ref(false)
    const savingRule = ref(false)
    const ruleWarning = ref('')

    const claims = ref([])
    const claimPageSize = ref(20)
    const claimPage = ref(1)
    const claimTotal = ref(0)
    let claimListQuery = { page: 1, filters: {} }
    const claimsLoaded = ref(false)
    const loadingClaims = ref(false)
    const deciding = ref(false)
    const decisionWarning = ref('')
    const scoreWarning = ref('')
    const scoringRequests = reactive(new Map())
    // 提交列表筛选。与既有页面（LogList / RechargeOrderList）同一约定：
    // 日期用原生 <input type="date"> 的 YYYY-MM-DD，后端按「起始日 00:00 起、
    // 截止日次日 00:00 止」解释，因此「查 11-10」覆盖整天。
    const claimFilters = reactive(emptyClaimFilters())
    const claimFilterError = ref('')

    const ruleDialogOpen = ref(false)
    const ruleDialogKey = ref(0)
    const editingRuleId = ref(0)
    const ruleForm = reactive(emptyRuleForm())

    const deleteRuleDialogOpen = ref(false)
    const deleteRuleDialogKey = ref(0)
    const deleteRuleTarget = ref(null)
    const deleteRuleReason = ref('')
    const deleteRuleWarning = ref('')

    const decisionDialogOpen = ref(false)
    const decisionDialogKey = ref(0)
    const decisionRecord = ref({})
    const verificationRecord = ref(null)
    const screenshotPreview = reactive({ open: false, loading: false, url: '', error: '' })
    let screenshotRequest = null
    const decisionForm = reactive({ decision: 'approve', note: '' })

    const programFailure = shallowRef(null)
    const programFailureContextKey = ref(0)
    let programFailureOwner = () => false
    const rulesFailure = shallowRef(null)
    const rulesFailureContextKey = ref(0)
    let rulesFailureOwner = () => false
    const claimsFailure = shallowRef(null)
    const claimsFailureContextKey = ref(0)
    let claimsFailureOwner = () => false
    const ruleDialogFailure = shallowRef(null)
    const ruleDialogFailureContextKey = ref(0)
    let ruleDialogFailureOwner = () => false
    const deleteRuleDialogFailure = shallowRef(null)
    const deleteRuleDialogFailureContextKey = ref(0)
    let deleteRuleDialogFailureOwner = () => false
    const decisionDialogFailure = shallowRef(null)
    const decisionDialogFailureContextKey = ref(0)
    let decisionDialogFailureOwner = () => false

    let alive = true
    let mounted = false
    let programVersion = 0
    let rulesVersion = 0
    let claimsVersion = 0
    let writeVersion = 0
    const mountedLogoutEpoch = getCurrentUserLogoutEpoch()
    let observedLogout = mountedLogoutEpoch

    const validAdmin = () => {
      const user = currentUser.value
      const id = Number(user?.id)
      return Number.isSafeInteger(id) && id > 0 && id <= 2147483647 && isAdminUser(user)
        && !['banned', 'disabled', '0'].includes(String(user?.status ?? 'enabled'))
    }
    const canManage = () => alive && route.path === mountedPath
      && getCurrentUserLogoutEpoch() === mountedLogoutEpoch && validAdmin()
    const busy = computed(() => savingProgram.value || savingRule.value || deciding.value || loadingClaims.value)

    const scoreState = record => {
      if (scoringRequests.has(readPositiveInt(record?.id))) return 'running'
      return Object.hasOwn(SCORE_STATE, record?.agentScoreState)
        ? record.agentScoreState
        : (hasRecordedAgentScore(record) ? 'scored' : 'unscored')
    }
    const canScore = record => ['submitted', 'scraping'].includes(record?.status)
      && ['unscored', 'failed'].includes(scoreState(record))

    const resolveStoreMinConfidence = record => {
      const recordProgramId = readPositiveInt(record?.programId)
      const recordSource = String(record?.source || '').trim().toLowerCase()
      let matched = null
      if (programs.value.length) {
        if (recordProgramId) {
          matched = programs.value.find(item => readPositiveInt(item?.id) === recordProgramId) || null
        }
        if (!matched) {
          const targetSource = recordSource || 'edge'
          const candidates = programs.value.filter(item => String(item?.source || 'edge').trim().toLowerCase() === targetSource)
          matched = [...candidates].reverse().find(item => item?.enabled) || candidates.at(-1) || null
        }
      } else if (loadedProgram.value) {
        const loadedId = readPositiveInt(loadedProgram.value?.id)
        const loadedSource = String(loadedProgram.value?.source || 'edge').trim().toLowerCase()
        if (
          (recordProgramId && loadedId === recordProgramId)
          || (!recordSource && loadedSource === 'edge')
          || (recordSource && loadedSource === recordSource)
        ) {
          matched = loadedProgram.value
        }
      }
      return readNonnegativeNumber(matched?.minAgentConfidence)
    }

    const ruleColumns = [
      { title: 'ID', dataIndex: 'id', key: 'id', width: 80 },
      { title: '星数', dataIndex: 'stars', key: 'stars', width: 110 },
      { title: '内容分', dataIndex: 'contentScore', key: 'contentScore', width: 110 },
      { title: '金额', dataIndex: 'amount', key: 'amount', width: 130 },
      { title: '优先级', dataIndex: 'priority', key: 'priority', width: 95 },
      { title: '状态', dataIndex: 'enabled', key: 'enabled', width: 100 },
      // 动作必须成列：只存在数据里、不显示的话，运营无从判断哪条会自动发钱。
      { title: '动作', key: 'ruleAction', width: 110 },
      { title: '备注', dataIndex: 'remark', key: 'remark', width: 200 },
      { title: '操作', key: 'action', width: 150 },
    ]
    const claimColumns = [
      { title: '商店', dataIndex: 'source', key: 'source', width: 100 },
      { title: '提交号', dataIndex: 'id', key: 'id', width: 90 },
      { title: '用户', dataIndex: 'username', key: 'username', width: 175 },
      { title: '状态', dataIndex: 'status', key: 'status', width: 125 },
      { title: '截图', dataIndex: 'screenshot', key: 'screenshot', width: 100 },
      { title: 'Agent 打分', dataIndex: 'agentScore', key: 'agentScore', width: 160 },
      { title: '置信度', dataIndex: 'agentConfidence', key: 'agentConfidence', width: 170 },
      { title: '评分状态', key: 'agentScoreState', width: 124 },
      { title: '命中规则', dataIndex: 'matchedRule', key: 'matchedRule', width: 100 },
      { title: '金额', dataIndex: 'awardAmount', key: 'awardAmount', width: 130 },
      { title: '提交时间', dataIndex: 'createdAt', key: 'createdAt', width: 175 },
      { title: '操作', key: 'action', width: 140, fixed: 'right', className: 'claim-action-cell' },
    ]

    // 提交列表的状态筛选项：与 CLAIM_STATUS 同源，避免文案漂移。
    const claimStatusOptions = Object.keys(CLAIM_STATUS).map(value => ({
      value,
      label: CLAIM_STATUS[value].label,
    }))

    function setClaimFilter(field, value) {
      if (!Object.hasOwn(claimFilters, field)) return
      claimFilters[field] = value
      claimFilterError.value = ''
    }

    // 前端先自检一次区间：后端也会校验并返回 400，但在这里拦下能立刻给出
    // 「起始日晚于截止日」这种具体提示，而不是一句「筛选参数格式无效」。
    const claimFilterParams = () => {
      const params = {}
      const status = String(claimFilters.status || '').trim()
      if (status) params.status = status
      const userId = String(claimFilters.userId || '').trim()
      if (userId) params.userId = userId
      const createdFrom = String(claimFilters.createdFrom || '').trim()
      if (createdFrom) params.createdFrom = createdFrom
      const createdTo = String(claimFilters.createdTo || '').trim()
      if (createdTo) params.createdTo = createdTo
      return params
    }

    const resetClaimFilters = () => {
      if (loading.value || busy.value) return
      Object.assign(claimFilters, emptyClaimFilters())
      claimFilterError.value = ''
      claimListQuery = { page: 1, filters: {} }
      loadClaims()
    }

    const reloadClaims = () => {
      if (loading.value || busy.value) return
      const from = String(claimFilters.createdFrom || '').trim()
      const to = String(claimFilters.createdTo || '').trim()
      if (from && to && from > to) {
        claimFilterError.value = '提交时间范围无效：起始日不能晚于截止日。'
        return
      }
      claimFilterError.value = ''
      claimListQuery = { page: 1, filters: claimFilterParams() }
      loadClaims()
    }

    const changeClaimPage = (page, nextPageSize) => {
      if (loading.value || busy.value || !canManage() || !Number.isSafeInteger(page) || page < 1) return
      const resolvedSize = Number.isSafeInteger(nextPageSize) && nextPageSize > 0 ? nextPageSize : claimPageSize.value
      const nextPage = resolvedSize !== claimPageSize.value ? 1 : page
      if (resolvedSize !== claimPageSize.value) {
        claimPageSize.value = claimPagePref.setPageSize(resolvedSize)
      }
      claimListQuery = { ...claimListQuery, page: nextPage }
      loadClaims()
    }

    const rangeText = (min, max) => {
      const low = readNonnegativeNumber(min)
      const high = readNonnegativeNumber(max)
      if (low === null && high === null) return '—'
      if (low === null) return `≤ ${high}`
      if (high === null) return `≥ ${low}`
      return low === high ? String(low) : `${low}–${high}`
    }
    // 与 UserUsage 一致：金额最多 6 位小数、去尾零（后端 util.MoneyPrecision = 6）。
    const moneyText = value => {
      const amount = readNonnegativeNumber(value)
      return amount === null ? '—' : `¥ ${formatMoneyValue(amount)}`
    }
    const formatConfidence = record => {
      if (!hasRecordedAgentScore(record)) return '—'
      const confidence = readNonnegativeNumber(record?.agentConfidence)
      return confidence === null ? '—' : confidence.toFixed(2)
    }
    const formatDateTime = value => {
      if (!value) return '—'
      const date = new Date(value)
      return Number.isFinite(date.getTime())
        ? date.toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' })
        : '—'
    }
    const buildUserName = (username, userId) => {
      const name = String(username || '').trim()
      const id = readPositiveInt(userId)
      if (name && id) return `${name}（用户id：${id}）`
      if (name) return name
      if (id) return `未知用户（用户id：${id}）`
      return '—'
    }
    const buildAgentScore = record => {
      if (!hasRecordedAgentScore(record)) return '—'
      const stars = readNonnegativeNumber(record?.agentStars)
      const score = readNonnegativeNumber(record?.agentContentScore)
      if (stars === null && score === null) return '—'
      return `${stars === null ? '—' : stars} 星 / ${score === null ? '—' : score} 分`
    }
    // 打分来源：agent=模型看过截图，stub=未配置模型时按截图摘要派生（不代表任何核验）。
    // 空值 = 历史行或注入式打分器，无法归因。
    //
    // stub 的文案必须**明确说清「不可作为核验依据」**，不能只写「占位」：
    // 「占位」在中文语境里太温和，运营容易读成「暂时没填，回头会补」，
    // 于是照样点批准。这里的分数是由截图 SHA-256 哈希派生出来的 5 星，
    // 模型从未看过截图，把它当核验结论等于凭空发钱。
    const scorerLabel = record => {
      if (!hasRecordedAgentScore(record)) return ''
      const kind = scorerKind(record)
      if (kind === 'agent') return ''
      if (kind === 'stub') return '占位分数 · 非模型产出，不可作为核验依据'
      return record?.agentStars ? '来源未知' : ''
    }
    // 只有 stub 走警告色：它必须与「低于门槛」（orange）同档，
    // 因为两者是同一类风险 —— 都会让运营在错误前提下做决定。
    // agent（返回空串不渲染）与「来源未知」保持 default，避免整列都在报警。
    //
    // 取 'orange' 而不是自定义色值：同文件与 ReviewRebate 页的
    // 「低于门槛」标签用的就是 Ant Design 的 orange（warning 语义），
    // 自造新色值会让同一页出现两个不同的警告色。
    function scorerColor(record) {
      const kind = scorerKind(record)
      return kind === 'stub' ? 'orange' : 'default'
    }
    function claimStatusLabel(value) {
      const key = String(value || '').trim().toLowerCase()
      return CLAIM_STATUS[key]?.label || value || '-'
    }
    function claimStatusColor(value) {
      const key = String(value || '').trim().toLowerCase()
      return CLAIM_STATUS[key]?.color || 'default'
    }
    function isReviewable(record) {
      return REVIEWABLE.includes(String(record?.status || '').trim().toLowerCase())
    }
    function isLowConfidence(record) {
      if (!hasRecordedAgentScore(record)) return false
      const confidence = readNonnegativeNumber(record?.agentConfidence)
      const threshold = resolveStoreMinConfidence(record)
      return confidence !== null && threshold !== null && confidence < threshold
    }

    // ── 校验 ────────────────────────────────────────────────────
    const programValidation = computed(() => {
      const maxClaims = readNonnegativeNumber(programForm.maxClaimsPerUser)
      if (maxClaims === null || !Number.isInteger(maxClaims) || maxClaims > 1) return '每账号可领次数只能填写 0（暂停提交）或 1（该商店限领 1 次）'
      const amount = readNonnegativeNumber(programForm.maxAmountPerUser)
      if (amount === null) return '每账号可领金额必须是非负数字'
      const confidence = readNonnegativeNumber(programForm.minAgentConfidence)
      if (confidence === null || confidence > 1) return 'Agent 置信度门槛必须在 0 到 1 之间'
      return ''
    })
    const ruleFormError = computed(() => {
      const minStars = readNonnegativeNumber(ruleForm.minStars)
      const maxStars = readNonnegativeNumber(ruleForm.maxStars)
      if (minStars === null || maxStars === null) return '星数上下限都必须填写'
      if (minStars < 1 || maxStars > 5) return '星数必须在 1 到 5 之间'
      if (minStars > maxStars) return '星数下限不能大于上限'
      const minScore = readNonnegativeNumber(ruleForm.minContentScore)
      const maxScore = readNonnegativeNumber(ruleForm.maxContentScore)
      if (minScore === null || maxScore === null) return '内容分上下限都必须填写'
      if (minScore < 1 || maxScore > 10) return '内容分必须在 1 到 10 之间'
      if (minScore > maxScore) return '内容分下限不能大于上限'
      const amount = readNonnegativeNumber(ruleForm.amount)
      if (amount === null) return '发放金额必须是非负数字'
      if (ruleForm.action === 'reject' && !String(ruleForm.rejectReason || '').trim()) {
        return '自动驳回必须填写面向用户的理由'
      }
      return ''
    })
    const decisionValidation = computed(() => {
      if (decisionForm.decision === 'reject' && !String(decisionForm.note || '').trim()) return '拒绝时必须填写理由'
      return ''
    })
    const deleteRuleValidation = computed(() => {
      const trimmed = String(deleteRuleReason.value || '').trim()
      if (!trimmed) return '请填写删除原因'
      if (Array.from(trimmed).length < 2) return '删除原因至少填写 2 个字'
      return ''
    })

    // ── 失败态 ──────────────────────────────────────────────────
    const clearProgramFailure = () => { programFailure.value = null; programWarning.value = ''; programFailureOwner = () => false; programFailureContextKey.value += 1 }
    const clearRulesFailure = () => { rulesFailure.value = null; rulesFailureOwner = () => false; rulesFailureContextKey.value += 1 }
    const clearClaimsFailure = () => { claimsFailure.value = null; claimsFailureOwner = () => false; claimsFailureContextKey.value += 1 }
    const clearRuleDialogFailure = () => { ruleDialogFailure.value = null; ruleDialogFailureOwner = () => false; ruleDialogFailureContextKey.value += 1 }
    const clearDeleteRuleDialogFailure = () => { deleteRuleDialogFailure.value = null; deleteRuleWarning.value = ''; deleteRuleDialogFailureOwner = () => false; deleteRuleDialogFailureContextKey.value += 1 }
    const clearDecisionDialogFailure = () => { decisionDialogFailure.value = null; decisionDialogFailureOwner = () => false; decisionDialogFailureContextKey.value += 1 }
    const isCurrentProgramFailure = (source, context) => programFailureOwner() && Boolean(source) && source === programFailure.value && context === programFailureContextKey.value
    const isCurrentRulesFailure = (source, context) => rulesFailureOwner() && Boolean(source) && source === rulesFailure.value && context === rulesFailureContextKey.value
    const isCurrentClaimsFailure = (source, context) => claimsFailureOwner() && Boolean(source) && source === claimsFailure.value && context === claimsFailureContextKey.value
    const isCurrentRuleDialogFailure = (source, context) => ruleDialogFailureOwner() && Boolean(source) && source === ruleDialogFailure.value && context === ruleDialogFailureContextKey.value
    const isCurrentDeleteRuleDialogFailure = (source, context) => deleteRuleDialogFailureOwner() && Boolean(source) && source === deleteRuleDialogFailure.value && context === deleteRuleDialogFailureContextKey.value
    const isCurrentDecisionDialogFailure = (source, context) => decisionDialogFailureOwner() && Boolean(source) && source === decisionDialogFailure.value && context === decisionDialogFailureContextKey.value

    // ── 读取 ────────────────────────────────────────────────────
    function setProgramField(field, value) {
      if (!canManage() || savingProgram.value || !Object.hasOwn(programForm, field)) return
      programForm[field] = value
      programSaved.value = false
    }
    // emptyProgram 表示「这家部署还没有任何评价返现活动」。
    //
    // ⚠️ 这不是错误。GET /admin/review-rebate/programs 在表为空时**合法返回**
    // `{data:[]}` + 200（service.ListReviewRebateProgramsWithDB 用 make(...,0)
    // 初始化，注释写明「空列表必须是 []，不是 null」）。把空数组当成解析失败
    // 会让全新部署一进页面就显示「活动配置尚未加载成功」——**配置明明没错，
    // 只是还没建过活动**，管理员因此找不到创建入口，陷入死循环。
    //
    // 因此这里把「零活动」渲染成一份空表单 + 明确的「尚未创建」提示，
    // 而不是抛错。programLoaded 仍然置 true：数据确实读到了，只是内容为空，
    // 页面不应该显示「读取失败」的红色告警。
    const isProgramMissing = (payload) => {
      if (Array.isArray(payload)) return payload.length === 0
      const list = payload?.data
      return Array.isArray(list) && list.length === 0
    }

    function applyProgram(data) {
      // 后端 GET /admin/review-rebate/programs 返回 {data:[...]}（与 rules 一致的信封）；
      // 直接把 {data:[...]} 当成活动对象会让整张表单变成空值 —— 看起来像「配置丢了」。
      // 多种历史形状都兼容：裸对象 / 裸数组 / {data:[...]} / {program:{...}}。
      const list = Array.isArray(data) ? data : (Array.isArray(data?.data) ? data.data : null)
      if (list) programs.value = list
      const candidates = list?.filter(item => (item?.source || 'edge') === programSource.value) || []
      const body = list
        ? [...candidates].reverse().find(item => item.enabled) || candidates.at(-1)
        : data?.program || (data?.data && typeof data.data === 'object' ? data.data : data)
      const empty = isProgramMissing(data) || (list && !body)
      if (!empty && (!body || typeof body !== 'object')) throw new Error('invalid program payload')
      programMissing.value = empty
      if (empty) {
        // 没有活动：清空表单并把 id 置空，避免「保存」带着上一家的 id 去 PUT。
        // 这不是失败态 —— programLoaded 必须置 true，否则页面会一直显示
        // 「尚未加载成功」并挡住创建入口。
        loadedProgram.value = null
        Object.assign(programForm, emptyProgramForm())
        programLoaded.value = true
        return
      }
      loadedProgram.value = body
      programForm.name = String(body.name || '')
      programForm.storeUrl = String(body.storeUrl || '')
      programForm.extensionId = String(body.extensionId || '')
      programForm.enabled = body.enabled === true
      const parsedMaxClaims = readNonnegativeNumber(body.maxClaimsPerUser)
      programForm.maxClaimsPerUser = parsedMaxClaims !== null && Number.isInteger(parsedMaxClaims) ? Math.min(1, parsedMaxClaims) : 1
      programForm.maxAmountPerUser = readNonnegativeNumber(body.maxAmountPerUser) ?? 5.04
      programForm.minAgentConfidence = readNonnegativeNumber(body.minAgentConfidence) ?? 0.6
      programForm.policyVersion = String(body.policyVersion || '')
      programMissing.value = false
      programLoaded.value = true
    }
    function selectProgramSource(source) {
      if (!canManage() || loading.value || busy.value || !programLoaded.value || programSource.value === source) return
      programSource.value = source
      programSaved.value = false
      programWarning.value = ''
      applyProgram(programs.value)
    }
    const loadProgram = async () => {
      if (!canManage()) return false
      const ticket = ++programVersion
      const owns = () => canManage() && ticket === programVersion
      clearProgramFailure()
      const context = programFailureContextKey.value
      const ownsFailure = () => owns() && context === programFailureContextKey.value
      try {
        const res = await getReviewRebatePrograms()
        if (!ownsFailure()) return false
        programAvailability.value = res?.data?.availability || null
        if (res?.status !== 200 || !res.data) {
          programFailureOwner = ownsFailure; programFailure.value = ensureRequestFailure(res); return false
        }
        applyProgram(res.data)
        return true
      } catch (error) {
        if (ownsFailure()) {
          programAvailability.value = { reason: 'read_failed' }
          programFailureOwner = ownsFailure; programFailure.value = ensureRequestFailure(error)
        }
        return false
      }
    }

    function applyRules(data) {
      const list = Array.isArray(data) ? data : (Array.isArray(data?.data) ? data.data : null)
      if (!list) throw new Error('invalid rules payload')
      rules.value = list.filter(rule => rule && typeof rule === 'object').map(rule => ({ ...rule }))
      rulesLoaded.value = true
    }
    const loadRules = async () => {
      if (!canManage()) return false
      const ticket = ++rulesVersion
      const owns = () => canManage() && ticket === rulesVersion
      clearRulesFailure()
      const context = rulesFailureContextKey.value
      const ownsFailure = () => owns() && context === rulesFailureContextKey.value
      try {
        const res = await getReviewRebateRules()
        if (!ownsFailure()) return false
        if (res?.status !== 200) { rulesFailureOwner = ownsFailure; rulesFailure.value = ensureRequestFailure(res); return false }
        applyRules(res.data)
        return true
      } catch (error) {
        if (ownsFailure()) { rulesFailureOwner = ownsFailure; rulesFailure.value = ensureRequestFailure(error) }
        return false
      }
    }

    const loadClaims = async () => {
      if (!canManage()) return false
      const ticket = ++claimsVersion
      const owns = () => canManage() && ticket === claimsVersion
      clearClaimsFailure()
      const context = claimsFailureContextKey.value
      const ownsFailure = () => owns() && context === claimsFailureContextKey.value
      loadingClaims.value = true
      try {
        const { page, filters } = claimListQuery
        const size = claimPageSize.value
        const params = page === 1 && size === 20 ? filters : { ...filters, page, pageSize: size }
        const res = await getReviewRebateClaims(params)
        if (!ownsFailure()) return false
        const body = res?.data
        const list = Array.isArray(body) ? body : body?.data
        if (res?.status !== 200 || !Array.isArray(list)) {
          claimsFailureOwner = ownsFailure; claimsFailure.value = ensureRequestFailure(res); return false
        }
        const total = Number.isSafeInteger(body?.total) && body.total >= 0 ? body.total : list.length
        const lastPage = Math.max(1, Math.ceil(total / size))
        if (page > lastPage) {
          claimListQuery = { page: lastPage, filters }
          return loadClaims()
        }
        claims.value = list.filter(item => item && typeof item === 'object').map(item => ({ ...item }))
        retireChangedApproval()
        claimPage.value = page
        claimTotal.value = total
        claimsLoaded.value = true
        return true
      } catch (error) {
        if (ownsFailure()) { claimsFailureOwner = ownsFailure; claimsFailure.value = ensureRequestFailure(error) }
        return false
      } finally {
        if (owns()) loadingClaims.value = false
      }
    }

    const loadAll = async () => {
      if (!canManage() || loading.value) return
      loading.value = true
      try {
        await Promise.all([loadProgram(), loadRules(), loadClaims()])
      } finally {
        if (canManage()) loading.value = false
      }
    }

    // ── 写操作 ──────────────────────────────────────────────────
    const saveProgram = async () => {
      if (!canManage() || savingProgram.value || !programLoaded.value || programValidation.value) return
      const id = readPositiveInt(loadedProgram.value?.id)
      const ticket = ++writeVersion
      const owns = () => canManage() && ticket === writeVersion
      clearProgramFailure()
      const context = programFailureContextKey.value
      const ownsFailure = () => owns() && context === programFailureContextKey.value
      savingProgram.value = true
      programSaved.value = false
      try {
        const payload = {
          name: String(programForm.name || '').trim(),
          enabled: programForm.enabled === true,
          maxClaimsPerUser: Number(programForm.maxClaimsPerUser),
          maxAmountPerUser: Number(programForm.maxAmountPerUser),
          minAgentConfidence: Number(programForm.minAgentConfidence),
          policyVersion: String(programForm.policyVersion || '').trim(),
        }
        const res = await (id ? updateReviewRebateProgram(id, payload) : createReviewRebateProgram({ ...payload, source: programSource.value }))
        const saved = [200, 201].includes(res?.status)
        if (saved) notifyReviewRebateAvailabilityChanged()
        if (!ownsFailure()) return
        if (!saved) {
          if (res?.status === 400 && typeof res.data?.message === 'string') programWarning.value = res.data.message
          programFailureOwner = ownsFailure; programFailure.value = ensureRequestFailure(res); return
        }
        programs.value = [...programs.value.filter(row => row.id !== res.data?.id), { ...res.data, source: res.data?.source || programSource.value }]
        applyProgram(res.data)
        programSaved.value = true
        message.success('活动配置已保存')
        if (programAvailability.value) {
          programAvailability.value = null
          try {
            const latest = await getReviewRebatePrograms()
            if (ownsFailure()) programAvailability.value = latest?.data?.availability || { reason: 'read_failed' }
          } catch {
            if (ownsFailure()) programAvailability.value = { reason: 'read_failed' }
          }
        }
      } catch (error) {
        if (ownsFailure()) {
          if (error?.response?.status === 400 && typeof error.response.data?.message === 'string') programWarning.value = error.response.data.message
          programFailureOwner = ownsFailure; programFailure.value = ensureRequestFailure(error)
        }
      } finally {
        if (owns()) savingProgram.value = false
      }
    }
    const resetProgramForm = () => {
      if (!canManage() || savingProgram.value || !loadedProgram.value) return
      applyProgram(loadedProgram.value)
      programSaved.value = false
    }

    function setRuleField(field, value) {
      if (savingRule.value || !Object.hasOwn(ruleForm, field)) return
      ruleForm[field] = value
    }
    const openRuleDialog = record => {
      if (!canManage() || busy.value) return
      clearRuleDialogFailure()
      ruleDialogKey.value += 1
      editingRuleId.value = readPositiveInt(record?.id) || 0
      Object.assign(ruleForm, emptyRuleForm(), editingRuleId.value ? {
        minStars: readNonnegativeNumber(record.minStars) ?? 5,
        maxStars: readNonnegativeNumber(record.maxStars) ?? 5,
        minContentScore: readNonnegativeNumber(record.minContentScore) ?? 1,
        maxContentScore: readNonnegativeNumber(record.maxContentScore) ?? 10,
        amount: readNonnegativeNumber(record.amount) ?? 0,
        priority: readSignedInt(record.priority) ?? 0,
        enabled: record.enabled !== false,
        remark: String(record.remark || ''),
        action: normalizeRuleAction(record.action),
        rejectReason: String(record.rejectReason || ''),
      } : {})
      ruleDialogOpen.value = true
    }
    const closeRuleDialog = () => {
      if (savingRule.value) return
      clearRuleDialogFailure()
      ruleDialogOpen.value = false
      editingRuleId.value = 0
      Object.assign(ruleForm, emptyRuleForm())
    }
    const saveRule = async () => {
      if (!canManage() || savingRule.value || ruleFormError.value) return
      const ticket = ++writeVersion
      const owns = () => canManage() && ticket === writeVersion
      clearRulesFailure()
      clearRuleDialogFailure()
      const context = ruleDialogFailureContextKey.value
      const ownsFailure = () => owns() && context === ruleDialogFailureContextKey.value
      savingRule.value = true
      ruleWarning.value = ''
      try {
        const payload = {
          minStars: Number(ruleForm.minStars),
          maxStars: Number(ruleForm.maxStars),
          minContentScore: Number(ruleForm.minContentScore),
          maxContentScore: Number(ruleForm.maxContentScore),
          amount: Number(ruleForm.amount),
          priority: readSignedInt(ruleForm.priority) ?? 0,
          enabled: ruleForm.enabled === true,
          remark: String(ruleForm.remark || '').trim(),
          // 两个字段必须显式透传：漏掉的话后端收到的是空动作，
          // 规范化成 manual —— 界面显示「自动批准」而实际仍在等人工。
          action: normalizeRuleAction(ruleForm.action),
          rejectReason: ruleForm.action === 'reject' ? String(ruleForm.rejectReason || '').trim() : '',
        }
        const res = editingRuleId.value
          ? await updateReviewRebateRule(editingRuleId.value, payload)
          : await createReviewRebateRule(payload)
        if (!ownsFailure()) return
        if (res?.status !== 200 && res?.status !== 201) {
          ruleDialogFailureOwner = ownsFailure; ruleDialogFailure.value = ensureRequestFailure(res); return
        }
        clearRuleDialogFailure()
        ruleDialogOpen.value = false
        editingRuleId.value = 0
        Object.assign(ruleForm, emptyRuleForm())
        message.success('规则已保存')
        await loadRules()
      } catch (error) {
        if (ownsFailure()) { ruleDialogFailureOwner = ownsFailure; ruleDialogFailure.value = ensureRequestFailure(error) }
      } finally {
        if (owns()) savingRule.value = false
      }
    }
    const openDeleteRuleDialog = record => {
      const id = readPositiveInt(record?.id)
      if (!id || !canManage() || busy.value) return
      clearDeleteRuleDialogFailure()
      deleteRuleDialogKey.value += 1
      deleteRuleTarget.value = { ...record }
      deleteRuleReason.value = ''
      deleteRuleDialogOpen.value = true
    }
    const closeDeleteRuleDialog = () => {
      if (savingRule.value) return
      clearDeleteRuleDialogFailure()
      deleteRuleDialogOpen.value = false
      deleteRuleTarget.value = null
      deleteRuleReason.value = ''
    }
    const updateDeleteRuleReason = value => {
      if (savingRule.value) return
      deleteRuleReason.value = String(value ?? '')
      deleteRuleWarning.value = ''
    }
    const executeRemoveRule = async (id, reason, { inDialog = false } = {}) => {
      const trimmedReason = String(reason || '').trim()
      if (!id || !canManage() || busy.value || Array.from(trimmedReason).length < 2) return false
      const ticket = ++writeVersion
      const owns = () => canManage() && ticket === writeVersion
      clearRulesFailure()
      if (inDialog) clearDeleteRuleDialogFailure()
      const context = inDialog ? deleteRuleDialogFailureContextKey.value : rulesFailureContextKey.value
      const ownsFailure = () => owns() && context === (inDialog ? deleteRuleDialogFailureContextKey.value : rulesFailureContextKey.value)
      savingRule.value = true
      ruleWarning.value = ''
      try {
        const res = await deleteReviewRebateRule(id, trimmedReason)
        if (!ownsFailure()) return false
        if (res?.status === 409) {
          const msg = '该规则已被引用，暂不能删除；可改为停用。'
          if (inDialog) deleteRuleWarning.value = msg
          else ruleWarning.value = msg
          return false
        }
        if (res?.status !== 200 && res?.status !== 204) {
          if (inDialog) {
            if (res?.status === 400 && typeof res.data?.message === 'string') deleteRuleWarning.value = res.data.message
            else { deleteRuleDialogFailureOwner = ownsFailure; deleteRuleDialogFailure.value = ensureRequestFailure(res) }
          } else {
            rulesFailureOwner = ownsFailure; rulesFailure.value = ensureRequestFailure(res)
          }
          return false
        }
        if (inDialog) {
          clearDeleteRuleDialogFailure()
          deleteRuleDialogOpen.value = false
          deleteRuleTarget.value = null
          deleteRuleReason.value = ''
        }
        message.success('规则已删除')
        await loadRules()
        return true
      } catch (error) {
        if (ownsFailure()) {
          if (inDialog) {
            if (error?.response?.status === 400 && typeof error.response.data?.message === 'string') deleteRuleWarning.value = error.response.data.message
            else { deleteRuleDialogFailureOwner = ownsFailure; deleteRuleDialogFailure.value = ensureRequestFailure(error) }
          } else {
            rulesFailureOwner = ownsFailure; rulesFailure.value = ensureRequestFailure(error)
          }
        }
        return false
      } finally {
        if (owns()) savingRule.value = false
      }
    }
    const confirmDeleteRule = async () => {
      if (!canManage() || savingRule.value || deleteRuleValidation.value) return
      const id = readPositiveInt(deleteRuleTarget.value?.id)
      if (!id) return
      await executeRemoveRule(id, deleteRuleReason.value, { inDialog: true })
    }
    const removeRule = async (record, reason) => {
      const id = readPositiveInt(record?.id)
      if (!id || !canManage() || busy.value) return
      if (Array.from(String(reason || '').trim()).length < 2) {
        openDeleteRuleDialog(record)
        return
      }
      await executeRemoveRule(id, reason, { inDialog: false })
    }

    const submitScore = async record => {
      const id = readPositiveInt(record?.id)
      if (!canManage() || busy.value || !id) return
      const current = claims.value.find(item => readPositiveInt(item.id) === id)
      if (!canScore(current)) return

      const attempt = Symbol()
      scoringRequests.set(id, attempt)
      scoreWarning.value = ''
      const owns = () => canManage() && scoringRequests.get(id) === attempt
      try {
        let status
        try {
          status = (await scoreReviewRebateClaim(id))?.status
        } catch {
          // 请求超时并不能确定服务端是否已完成。
        }
        if (!owns()) return
        // Even an unconfirmed score request may have changed this exact quote.
        if (isIdleApproval() && readPositiveInt(decisionRecord.value.id) === id) retireApproval()
        const refreshed = await loadClaims()
        if (!owns()) return
        if (status === 409) scoreWarning.value = '评分状态已变更，请按最新列表核对。'
        else if (status === 502) scoreWarning.value = '评分失败，可重试或继续人工审核。'
        else if (status !== 200 || !refreshed) scoreWarning.value = '未能确认评分结果，请刷新列表后核对。'
      } finally {
        if (owns()) scoringRequests.delete(id)
      }
    }

    const openDecisionDialog = (record, decision) => {
      if (!canManage() || busy.value || !isReviewable(record)) return
      clearDecisionDialogFailure()
      decisionDialogKey.value += 1
      decisionRecord.value = { ...record }
      decisionForm.decision = decision
      decisionForm.note = ''
      decisionDialogOpen.value = true
    }
    const resetDecisionDialog = () => {
      clearDecisionDialogFailure()
      decisionDialogOpen.value = false
      decisionRecord.value = {}
      decisionForm.note = ''
    }
    const isIdleApproval = () => decisionDialogOpen.value && !deciding.value && decisionForm.decision === 'approve'
    const retireApproval = () => {
      resetDecisionDialog()
      decisionWarning.value = '拟发放金额或评分已更新，请按最新列表重新确认。'
    }
    const retireChangedApproval = () => {
      if (!isIdleApproval()) return
      const snapshot = decisionRecord.value
      const latest = claims.value.find(record => readPositiveInt(record.id) === readPositiveInt(snapshot.id))
      if (!latest || latest.approvalSnapshot !== snapshot.approvalSnapshot ||
          latest.status !== snapshot.status || latest.awardAmount !== snapshot.awardAmount) retireApproval()
    }
    const closeDecisionDialog = () => {
      if (!deciding.value) resetDecisionDialog()
    }
    const updateDecisionNote = value => { if (!deciding.value) decisionForm.note = String(value ?? '') }
    const submitDecision = async () => {
      if (!canManage() || deciding.value || decisionValidation.value) return
      const id = readPositiveInt(decisionRecord.value?.id)
      if (!id) return
      const ticket = ++writeVersion
      const owns = () => canManage() && ticket === writeVersion
      // A score/read on another row cannot take ownership of this write.
      clearClaimsFailure()
      clearDecisionDialogFailure()
      const context = decisionDialogFailureContextKey.value
      const ownsFailure = () => owns() && context === decisionDialogFailureContextKey.value
      const decision = decisionForm.decision
      const snapshot = decisionRecord.value.approvalSnapshot
      deciding.value = true
      decisionWarning.value = ''
      try {
        const res = await decideReviewRebateClaim(id, decision, decisionForm.note, snapshot)
        if (!owns()) return
        if (res?.status === 409) {
          resetDecisionDialog()
          decisionWarning.value = '该提交状态已变更，请按最新列表核对。'
          await loadClaims()
          return
        }
        if (res?.status !== 200) {
          decisionDialogFailureOwner = ownsFailure; decisionDialogFailure.value = ensureRequestFailure(res); return
        }
        resetDecisionDialog()
        message.success(decision === 'approve' ? '已批准' : '已拒绝')
        await loadClaims()
      } catch (error) {
        if (ownsFailure()) { decisionDialogFailureOwner = ownsFailure; decisionDialogFailure.value = ensureRequestFailure(error) }
      } finally {
        if (owns()) deciding.value = false
      }
    }

    const clearScreenshotImage = () => {
      if (screenshotPreview.url) URL.revokeObjectURL(screenshotPreview.url)
      screenshotPreview.url = ''
    }

    const onScreenshotImageError = event => {
      const url = screenshotPreview.url
      if (!url || event.currentTarget.getAttribute('src') !== url) return
      clearScreenshotImage()
      screenshotPreview.error = '截图无法解码，文件可能已损坏。'
    }

    const closeScreenshot = () => {
      const pending = screenshotRequest
      screenshotRequest = null
      pending?.abort()
      clearScreenshotImage()
      Object.assign(screenshotPreview, { open: false, loading: false, error: '' })
    }

    const openScreenshot = async record => {
      if (!canManage()) return
      closeScreenshot()
      const controller = new AbortController()
      screenshotRequest = controller
      screenshotPreview.open = true
      screenshotPreview.loading = true
      const owns = () => screenshotRequest === controller && canManage()
      try {
        const request = getReviewRebateScreenshot(record.id, record.screenshotUrl, controller.signal)
        if (!request) {
          screenshotPreview.error = '截图地址无效。'
          return
        }
        const res = await request
        if (!owns()) return
        if (res.status === 403) screenshotPreview.error = '当前账号无权查看此截图。'
        else if (res.status === 404) screenshotPreview.error = '提交记录或截图不存在。'
        else if (res.status !== 200) screenshotPreview.error = '截图加载失败，请稍后重试。'
        else if (!(res.data instanceof Blob) || !res.data.size || !['image/png', 'image/jpeg'].includes(res.data.type)) {
          screenshotPreview.error = '返回内容不是受支持的图片。'
        } else {
          screenshotPreview.url = URL.createObjectURL(res.data)
        }
      } catch {
        if (owns()) screenshotPreview.error = '截图请求未完成，请检查网络后重试。'
      } finally {
        if (owns()) {
          screenshotRequest = null
          screenshotPreview.loading = false
        }
      }
    }

    const retire = () => {
      closeScreenshot()
      programVersion += 1; rulesVersion += 1; claimsVersion += 1; writeVersion += 1
      programAvailability.value = null
      programs.value = []; loadedProgram.value = null
      rules.value = []; rulesLoaded.value = false
      claims.value = []; claimsLoaded.value = false; loadingClaims.value = false
      claimPage.value = 1; claimTotal.value = 0
      Object.assign(claimFilters, emptyClaimFilters()); claimFilterError.value = ''
      claimListQuery = { page: 1, filters: {} }
      ruleDialogOpen.value = false; decisionDialogOpen.value = false
      deleteRuleDialogOpen.value = false; deleteRuleTarget.value = null; deleteRuleReason.value = ''
      verificationRecord.value = null
      ruleWarning.value = ''; decisionWarning.value = ''; scoreWarning.value = ''
      scoringRequests.clear()
      savingProgram.value = false; savingRule.value = false; deciding.value = false
      clearProgramFailure(); clearRulesFailure(); clearClaimsFailure(); clearRuleDialogFailure(); clearDeleteRuleDialogFailure(); clearDecisionDialogFailure()
    }

    watch(() => [currentUserIdentity(currentUser.value), currentUser.value?.role, currentUser.value?.status], () => {
      retire()
      programLoaded.value = false
      if (mounted && canManage()) void loadAll()
    }, { flush: 'sync' })
    watch(() => getCurrentUserLogoutEpoch(), value => {
      if (value === observedLogout) return
      observedLogout = value
      retire()
      programLoaded.value = false
    }, { flush: 'sync' })
    watch(() => route.path, () => { retire() }, { flush: 'sync' })

    onMounted(() => {
      mounted = true
      if (canManage()) void loadAll()
      // 窄屏切换要跟随视口变化（旋转、拖窗口），挂载时读一次不够。
      if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
        narrowQuery = window.matchMedia(REVIEW_REBATE_NARROW_QUERY)
        narrowActions.value = narrowQuery.matches
        narrowQuery.addEventListener?.('change', onNarrowChange)
      }
    })
    onBeforeUnmount(() => {
      alive = false; mounted = false
      narrowQuery?.removeEventListener?.('change', onNarrowChange)
      narrowQuery = null
      retire()
    })

    const claimPrefScope = () => buildTablePreferenceScope(currentUser.value)
    const claimPagePref = useTablePaginationPreferences({
      pageKey: 'ReviewRebateAdmin:claims', scope: claimPrefScope, defaultPageSize: 20,
    })
    claimPageSize.value = claimPagePref.pageSize.value
    watch(() => claimPagePref.pageSize.value, size => { claimPageSize.value = size }, { flush: 'sync' })
    const { density: tableDensity, setDensity: setTableDensity } = useTableDensityPreference({
      pageKey: 'ReviewRebateAdmin:claims', scope: claimPrefScope, defaultDensity: 'small',
    })
    const {
      visibleColumns: visibleClaimColumns, selectedKeys: claimSelectedColumnKeys, columnOptions: claimColumnOptions,
      hasCustomOrder: claimHasCustomOrder, scopeKey: claimColumnScopeKey,
      setSelectedKeys: setClaimSelectedColumnKeys, setOrderedKeys: setClaimOrderedColumnKeys,
      resetColumnOrder: resetClaimColumnOrder, resetColumns: resetClaimColumns,
    } = useTableColumnPreferences({
      pageKey: 'ReviewRebateAdmin:claims', columns: claimColumns, scope: claimPrefScope,
      requiredKeys: ['username', 'status', 'action'], pinnedEndKeys: ['action'],
    })

    return {
      activeTab, setActiveTab, tabs,
      tableDensity, setTableDensity,
      visibleClaimColumns, claimSelectedColumnKeys, claimColumnOptions, claimHasCustomOrder, claimColumnScopeKey,
      setClaimSelectedColumnKeys, setClaimOrderedColumnKeys, resetClaimColumnOrder, resetClaimColumns,
      fieldId, canManage, busy, loading,
      programForm, programLoaded, savingProgram, programSaved, programValidation,
      programSource, selectProgramSource, verificationRecord,
      screenshotPreview, openScreenshot, closeScreenshot, onScreenshotImageError,
      programMissing, programWarning, programWarningContextKey, programAvailabilityNotice,
      rules, rulesLoaded, savingRule, ruleWarning, ruleColumns,
      claims, claimsLoaded, loadingClaims, deciding, decisionWarning, claimColumns,
      claimPage, claimPageSize, claimTotal, changeClaimPage,
      claimFilters, claimFilterError, claimStatusOptions, setClaimFilter, reloadClaims, resetClaimFilters,
      programFailure, programFailureContextKey, isCurrentProgramFailure,
      rulesFailure, rulesFailureContextKey, isCurrentRulesFailure,
      claimsFailure, claimsFailureContextKey, isCurrentClaimsFailure,
      ruleDialogFailure, ruleDialogFailureContextKey, isCurrentRuleDialogFailure,
      deleteRuleDialogFailure, deleteRuleDialogFailureContextKey, isCurrentDeleteRuleDialogFailure,
      decisionDialogFailure, decisionDialogFailureContextKey, isCurrentDecisionDialogFailure,
      ruleDialogOpen, ruleDialogKey, editingRuleId, ruleForm, ruleFormError,
      deleteRuleDialogOpen, deleteRuleDialogKey, deleteRuleTarget, deleteRuleReason, deleteRuleValidation, deleteRuleWarning,
      RULE_ACTION, normalizeRuleAction, ruleActionOptions, narrowActions,
      decisionDialogOpen, decisionDialogKey, decisionRecord, decisionForm, decisionValidation,
      rangeText, moneyText, formatConfidence, formatDateTime, buildUserName, buildAgentScore,
      scorerLabel, scorerColor, scoreState, canScore, submitScore, scoreWarning, SCORE_STATE,
      claimStatusLabel, claimStatusColor, isReviewable, isLowConfidence,
      setProgramField, saveProgram, resetProgramForm, loadProgram, loadRules, loadClaims, loadAll,
      setRuleField, openRuleDialog, closeRuleDialog, saveRule, removeRule,
      openDeleteRuleDialog, closeDeleteRuleDialog, updateDeleteRuleReason, confirmDeleteRule,
      openDecisionDialog, closeDecisionDialog, updateDecisionNote, submitDecision,
      sumTableColumnWidths,
    }
  },
}
</script>

<style scoped>
.page-alert, .status-alert { margin-bottom: 16px; }
.config-form { margin-bottom: 8px; }
.config-grid, .rule-form-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px 24px; }
.rule-form-grid { grid-template-columns: repeat(auto-fit, minmax(min(100%, 175px), 1fr)); }
.hint { margin: 8px 0 0; color: var(--console-muted); font-size: 12px; line-height: 1.7; }
.form-error { margin: 0 0 16px; color: var(--console-danger, #c13e41); font-size: 13px; }
.claim-filter-form { margin-bottom: 12px; }
.filter-status { width: 150px; }
.filter-id, .filter-date { width: 160px; }
.money-cell, .time-cell { font-variant-numeric: tabular-nums; }
.note-cell { overflow-wrap: anywhere; white-space: pre-wrap; }
.scorer-tag { margin-inline-start: 6px; }
.score-phase { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; }
.score-phase :deep(.ant-btn) { padding-inline: 0; }
.screenshot-preview { display: block; max-width: 100%; max-height: 70vh; margin: 0 auto; object-fit: contain; }
.action-disabled { color: var(--console-muted); font-size: 13px; }
.claim-actions :deep(.ant-btn-link) { padding-inline: 8px; }
@media (max-width: 768px) {
  /* 通用表格窄屏会取消固定列；仅保留提交列表的紧凑操作列。 */
  .review-rebate-admin-page :deep(.claim-action-cell.ant-table-cell-fix-right) { position: sticky !important; }
  .review-rebate-admin-page :deep(.claim-action-cell.ant-table-cell-fix-right-first::after) { display: block; }
}
.is-low-confidence { color: var(--console-danger, #c13e41); font-weight: 600; }
.low-tag { margin-inline-start: 6px; }
.decision-summary { margin-bottom: 16px; }
.delete-rule-summary { margin: 0 0 12px; font-size: 13px; line-height: 1.6; color: var(--console-text); }
</style>
