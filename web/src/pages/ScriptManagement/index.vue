<template>
  <div class="console-page script-page">
    <a-alert v-if="!canUse()" type="warning" show-icon message="当前身份无法管理脚本，请重新登录。" />
    <div v-else :key="frameKey" ref="pageSurface" :onInputCapture="pageEntry.guardNative" :onChangeCapture="pageEntry.guardNative" :onClickCapture="pageEntry.guardNative" :onKeydownCapture="pageEntry.guardNative">
    <!-- 标题按角色切换：普通用户菜单里这个入口叫「我的脚本」（123 号侧边栏分区），
         页面却写「脚本管理」会让用户以为进错了地方。与 Tickets（工单管理/工单反馈）、
         BillingRecordList（账单明细/我的账单）保持同一口径。 -->
    <ConsolePageHeading class="script-page-heading" :title="isAdmin ? '脚本管理' : '我的脚本'" description="默认生成随机长命令，可自行设置短命令；每条脚本同时只允许一个客户端在线。">
      <template #actions>
        <div class="section-actions">
          <a-button data-script-firmware-update :disabled="loading" :onClick="pageEntry.bind(openFirmwareUpdate)">更新固件到辅助设备</a-button>
          <a-button data-script-activation-purchases :onClick="pageEntry.bind(openPurchases)">激活码记录</a-button>
          <a-button :loading="loading" :onClick="pageEntry.bind(refreshScripts)">刷新</a-button>
          <!-- 一键销毁（2026-12-06）：范围严格按入口视图走 —— 「我的脚本」= 本账号
               脚本的客户端（scope=account），「脚本管理」= 全站（scope=all，仅管理员，
               后端校验角色）。销毁指令经客户端心跳送达，客户端收到后删除自身痕迹并退出。 -->
          <a-popconfirm :title="isAdmin ? '销毁全站全部在线客户端？' : '销毁你名下全部脚本的在线客户端？'"
            :description="isAdmin ? '所有用户正在运行的脚本客户端都会收到自毁指令，删除自身痕迹后退出。' : '你所有脚本正在运行的客户端都会收到自毁指令，删除自身痕迹后退出。'"
            ok-text="全部销毁" cancel-text="取消" :disabled="destroying" :onConfirm="pageEntry.bind(handleDestroyAllClients)">
            <a-button data-script-destroy-all danger :loading="destroying">{{ isAdmin ? '一键销毁全站客户端' : '一键销毁我的客户端' }}</a-button>
          </a-popconfirm>
          <a-button type="primary" :onClick="pageEntry.bind(openCreate)">新建脚本指令</a-button>
        </div>
      </template>
    </ConsolePageHeading>

    <ConsolePageTabs
      v-if="isAdmin"
      :model-value="adminTab"
      :tabs="adminTabs"
      aria-label="脚本管理页签"
      @update:model-value="setAdminTab"
    />

    <div v-if="isAdmin" v-show="adminTab === 'client'" role="tabpanel" class="script-admin-tab-stack">
    <OrdinaryNativePreset :entry="pageEntry" admin />
    <ConsolePanel title="新建脚本默认交互设置" description="只作为新建脚本的初始值；用户可以更改，不更新已保存的脚本。">
      <a-form layout="vertical" :disabled="adminInteractionBusy || !adminInteractionSaved">
        <a-form-item label="默认答题模式" :html-for="fieldId('adminAnswerMode')" required>
          <a-radio-group :id="fieldId('adminAnswerMode')" data-script-admin-answer-mode :value="adminInteraction.answerMode"
            :onUpdate:value="pageEntry.bind(setAdminInteractionField, 'answerMode')">
            <a-radio value="auto">自动答题</a-radio>
            <a-radio value="manual">手动答题</a-radio>
          </a-radio-group>
        </a-form-item>
        <a-form-item v-if="adminInteraction.answerMode === 'manual'" label="默认答题按键" :html-for="fieldId('adminAnswerKey')" required>
          <ScriptShortcutInput :id="fieldId('adminAnswerKey')" field="adminAnswerKey" :model-value="adminInteraction.answerKey" :disabled="adminInteractionBusy"
            required :onUpdate:modelValue="pageEntry.bind(setAdminInteractionField, 'answerKey')" />
        </a-form-item>
        <a-form-item v-if="adminInteraction.answerMode === 'manual'" data-script-admin-manual-answer-count
          label="默认一次答几题" :html-for="fieldId('adminManualAnswerCount')" required>
          <a-input-number :id="fieldId('adminManualAnswerCount')" :value="adminInteraction.manualAnswerCount"
            :min="1" :max="Number.MAX_SAFE_INTEGER" :onUpdate:value="pageEntry.bind(setAdminInteractionField, 'manualAnswerCount')" />
          <p class="hint">1–4 题同时搜题，超过 4 题时每批最多并发 4 题。</p>
        </a-form-item>
        <a-form-item label="默认自毁按键" :html-for="fieldId('adminExitKey')">
          <ScriptShortcutInput :id="fieldId('adminExitKey')" field="adminExitKey" :model-value="adminInteraction.exitKey" :disabled="adminInteractionBusy || !adminInteractionSaved"
            clearable :onUpdate:modelValue="pageEntry.bind(setAdminInteractionField, 'exitKey')" />
          <p class="hint">可留空。此处只记录按键设置，不启用客户端自毁操作。</p>
        </a-form-item>
        <a-form-item label="默认面板显示模式" :html-for="fieldId('adminPanelMode')" required>
          <a-radio-group :id="fieldId('adminPanelMode')" data-script-admin-panel-mode :value="adminInteraction.panelMode"
            :onUpdate:value="pageEntry.bind(setAdminInteractionField, 'panelMode')">
            <a-radio value="always">一直显示</a-radio>
            <a-radio value="hold">按一次切换（长按紧急隐藏）</a-radio>
            <a-radio value="never">一直不显示</a-radio>
          </a-radio-group>
        </a-form-item>
        <a-form-item v-if="adminInteraction.panelMode === 'hold'" label="默认面板切换按键" :html-for="fieldId('adminPanelKey')" required>
          <ScriptShortcutInput :id="fieldId('adminPanelKey')" field="adminPanelKey" :model-value="adminInteraction.panelKey" :disabled="adminInteractionBusy"
            :hint="panelShortcutHint" required :onUpdate:modelValue="pageEntry.bind(setAdminInteractionField, 'panelKey')" />
        </a-form-item>
        <a-form-item label="默认开启深度思考" :html-for="fieldId('adminDeepThinking')">
          <a-switch :id="fieldId('adminDeepThinking')" data-script-admin-deep-thinking
            :checked="adminInteraction.deepThinking" :onUpdate:checked="pageEntry.bind(setAdminInteractionField, 'deepThinking')" />
          <p class="hint">只设置新建脚本的开关初始值。关闭后走普通搜题。</p>
        </a-form-item>
      </a-form>
      <p v-if="adminInteractionError" role="alert" class="hint">{{ adminInteractionError }}</p>
      <div class="section-actions interaction-actions">
        <a-button v-if="adminInteractionError && !adminInteractionSaved" :onClick="pageEntry.bind(loadAdminInteraction)">重试读取</a-button>
        <a-button v-if="adminInteractionError && !adminInteractionSaved" data-script-admin-interaction-reset :disabled="adminInteractionBusy" :onClick="pageEntry.bind(resetAdminInteractionFallback)">使用默认设置解锁编辑</a-button>
        <a-button data-script-admin-answer-save type="primary" :loading="adminInteractionBusy"
          :disabled="!adminInteractionDirty" :onClick="pageEntry.bind(saveAdminInteraction)">保存默认交互设置</a-button>
      </div>
    </ConsolePanel>

    <!-- 诉求 ③：管理员的动作是「上传新版本 EXE」，不是「新建脚本」。
         这个面板就是管理视图的主操作，标题与提示都按这个语义写死。 -->
    <ConsolePanel title="管理员上传 EXE" description="上传后自动发布为最新版本；已有托管脚本会原子切换到新版本，正在下载的旧版本会继续完成。">
      <a-space wrap>
        <a-input :id="fieldId('uploadVersion')" :value="uploadVersion" :onUpdate:value="pageEntry.bind(setUploadVersion)" aria-label="EXE 版本号" placeholder="版本标签（可选）" style="width: 180px" :disabled="uploading" />
        <a-upload :show-upload-list="false" accept=".exe,application/vnd.microsoft.portable-executable" :custom-request="pageEntry.bind(handleUpload)" :disabled="uploadGate.disabled || uploadHistoryBusy">
          <a-button type="primary" :loading="uploading" :disabled="uploadGate.disabled || uploadHistoryBusy">
            <UploadOutlined />上传 EXE
          </a-button>
        </a-upload>
      </a-space>
      <div class="upload-history" role="status">
        <a-space v-if="versionReadState === 'ready'" wrap>
          <span class="upload-result">当前版本：<code>{{ currentNativeVersion ? (currentNativeVersion.version || '未填写') : '暂无' }}</code></span>
          <span class="upload-result">上次版本：<code>{{ previousNativeVersions[0] ? (previousNativeVersions[0].version || '未填写') : '暂无' }}</code></span>
          <span class="upload-result">上上次版本：<code>{{ previousNativeVersions[1] ? (previousNativeVersions[1].version || '未填写') : '暂无' }}</code></span>
        </a-space>
        <p v-else class="hint">
          {{ versionReadState === 'error' ? 'EXE 版本读取失败，请刷新重试。' : '正在读取 EXE 版本…' }}
          <a-button v-if="versionReadState === 'error'" size="small" data-script-version-retry :onClick="pageEntry.bind(loadVersions)">重试读取</a-button>
        </p>
      </div>
      <p class="hint">版本号仅作标记，可留空或重复使用。脚本使用最后一次成功上传的 EXE，不按版本号排序。</p>
      <p class="hint">能力清单已内嵌在 EXE 中，只需上传 EXE；缺少内嵌清单的历史发布按旧行为使用。</p>
      <p v-if="uploadGate.message" class="hint upload-gate" role="status" aria-live="polite">{{ uploadGate.message }}</p>
      <p v-if="uploadError" class="form-error" role="alert" data-script-upload-error>{{ uploadError }}</p>
      <p class="hint">{{ scriptAdminAction.hint }}</p>
      <a-collapse class="exe-upload-records" ghost>
        <a-collapse-panel key="exe-upload-records" header="上传记录">
          <a-popconfirm title="清空上传记录？" description="只清空记录，不影响当前发布的 EXE 或正在进行的下载。" ok-text="确认" cancel-text="取消" :onConfirm="pageEntry.bind(removeUploadHistory, undefined)">
            <a-button size="small" danger data-script-upload-history-clear :disabled="versionReadState !== 'ready' || !uploadRecordRows.length || uploading || uploadHistoryBusy">清空上传记录</a-button>
          </a-popconfirm>
          <a-table
            v-if="versionReadState !== 'error'"
            :columns="uploadRecordColumns"
            :scroll="{ x: sumTableColumnWidths(uploadRecordColumns) }"
            :data-source="versionReadState === 'ready' ? uploadRecordRows : []"
            :loading="versionReadState === 'loading'"
            :pagination="{ pageSize: 10, hideOnSinglePage: true, showSizeChanger: false }"
            :locale="{ emptyText: '暂无上传记录' }"
            row-key="id"
            table-layout="fixed"
            size="small"
          >
            <template #bodyCell="{ column, record }">
              <a-popconfirm v-if="column.key === 'operation'" title="删除此上传记录？" description="仅删除这条记录，不影响 EXE 下载。" ok-text="确认" cancel-text="取消" :onConfirm="pageEntry.bind(removeUploadHistory, record.id)">
                <a-button type="link" size="small" danger :disabled="versionReadState !== 'ready' || uploading || uploadHistoryBusy">删除</a-button>
              </a-popconfirm>
            </template>
          </a-table>
          <p v-else class="hint">
            上传记录读取失败，请刷新重试。
            <a-button size="small" :onClick="pageEntry.bind(loadVersions)">重试读取</a-button>
          </p>
        </a-collapse-panel>
      </a-collapse>
    </ConsolePanel>
    </div>

    <div v-if="isAdmin" v-show="adminTab === 'domains'" role="tabpanel" class="script-admin-tab-stack">
    <ConsolePanel title="脚本地址设置" description="长地址服务器地址仅供管理员保存和查看。修改它不会更改启动命令或短地址规则。">
      <div class="domain-field">
        <label :for="fieldId('serverAddress')">长地址服务器地址</label>
        <a-input :id="fieldId('serverAddress')" :value="serverAddress" :onUpdate:value="pageEntry.bind(setServerAddress)"
          aria-label="长地址服务器地址" :aria-invalid="!!serverAddressError" :aria-describedby="fieldId('serverAddressHint')"
          placeholder="https://example.test:8443" :disabled="domainSaving || !domainReady" autocomplete="off" />
        <p v-if="serverAddressError" :id="fieldId('serverAddressHint')" class="form-error" role="alert">{{ serverAddressError }}</p>
        <p v-else :id="fieldId('serverAddressHint')" class="hint">
          填写域名、IPv4 或方括号内的 IPv6，可带端口，不含路径。省略协议时使用 HTTPS。
          仅本机或可信局域网可使用 HTTP，例如 <code>http://127.0.0.1:8060</code>。
        </p>
      </div>
      <div class="domain-field">
        <label :for="fieldId('domains')">短地址可用域名</label>
        <a-textarea :id="fieldId('domains')" :value="domainText" :onUpdate:value="pageEntry.bind(setDomainText)" aria-label="短地址可用域名" :rows="4" placeholder="每行一条，例如：&#10;*.example.test&#10;example.test/*&#10;example.test:8443/*" :disabled="domainSaving || !domainReady" />
        <p class="hint">
          每行一条，不填写协议。留空时仅允许未被保留或禁止的当前站点使用非根路径。
          <strong>*.example.test</strong> 使用独立子域名，例如 <code>a.example.test/</code>。
          <strong>example.test/*</strong> 使用同一主机下的非根路径。<code>example.test:8443/*</code> 仅匹配指定端口下的非根路径。
          未被脚本占用的主机名仍可访问管理界面与常规 API。已占用的独立脚本主机名只提供脚本入口。
        </p>
      </div>
      <div class="domain-field denied-domain-field">
        <label :for="fieldId('deniedDomains')">禁止设置的域名</label>
        <div v-if="reservedSiteHosts.length" class="locked-hosts" data-reserved-site-hosts>
          <strong>保留站点 Host · 系统设置同步 · 只读</strong>
          <div><a-tag v-for="host in reservedSiteHosts" :key="host">{{ host }}</a-tag></div>
          <p class="hint">保留站点不能分配短地址，其他匹配泛域名的主机仍可用。</p>
        </div>
        <a-textarea :id="fieldId('deniedDomains')" :value="deniedDomainText" :onUpdate:value="pageEntry.bind(setDeniedDomainText)" aria-label="禁止设置的域名" :rows="4" placeholder="每行一条，例如：&#10;api.example.test&#10;*.internal.example.test" :disabled="domainSaving || !domainReady" />
        <p class="hint">每行填写完整域名或最左通配域名，不含协议、端口或路径。<code>*.internal.example.test</code> 只匹配它的子域名。</p>
        <p class="hint">手填规则与「系统设置」中的保留站点分别保存。同步项只能在系统设置中修改。</p>
        <p class="hint"><code>localhost</code>、其子域名、<code>localhost.localdomain</code>、回环 IP 和未指定 IP 不能分配给短地址，仍可访问管理界面与常规 API。</p>
        <p class="hint">禁止规则仅限制脚本，优先于可用规则，两份列表可交叠。保存后对新命令和已有命令立即生效。</p>
      </div>
      <a-alert v-if="domainError" type="error" show-icon :message="domainError" class="page-alert" role="alert">
        <template v-if="!domainReady" #action>
          <a-space size="small">
            <a-button size="small" data-script-domain-retry :loading="domainLoading" :onClick="pageEntry.bind(loadDomainSettings)">重试读取</a-button>
            <a-button size="small" danger data-script-domain-unlock :disabled="domainLoading" :onClick="pageEntry.bind(unlockDomainSettingsForRecovery)">以默认配置解锁编辑</a-button>
          </a-space>
        </template>
      </a-alert>
      <a-space wrap class="domain-settings-actions">
        <a-button type="primary" :loading="domainSaving" :disabled="!canSaveDomainSettings" :onClick="pageEntry.bind(saveDomainSettings)">保存域名设置</a-button>
      </a-space>
    </ConsolePanel>

    <ConsolePanel title="命令授权与兼容设置" description="分别控制长、短命令是否允许永不过期。修改后限制新建或更新授权，已有授权保留原有效期。旧版 HTA 与 PowerShell 入口已永久停用，统一使用 Windows 7–11 原生 TikuBootstrap 启动器协议。">
      <a-form layout="vertical">
        <div class="form-grid">
          <a-form-item label="允许长命令永不过期" :html-for="fieldId('fullForever')">
            <a-switch :id="fieldId('fullForever')" :checked="allowFullNeverExpire" :disabled="!domainReady || domainSaving" :onUpdate:checked="pageEntry.bind(setExpiryPolicy, 'full')" />
          </a-form-item>
          <a-form-item label="允许短命令永不过期" :html-for="fieldId('shortForever')">
            <a-switch :id="fieldId('shortForever')" :checked="allowShortNeverExpire" :disabled="!domainReady || domainSaving" :onUpdate:checked="pageEntry.bind(setExpiryPolicy, 'short')" />
          </a-form-item>
        </div>
        <a-space wrap>
          <a-button type="primary" :loading="domainSaving" :disabled="!canSaveDomainSettings" :onClick="pageEntry.bind(saveDomainSettings)">保存授权期限设置</a-button>
          <a-button v-if="!domainReady && domainError" :loading="domainLoading" :onClick="pageEntry.bind(loadDomainSettings)">重试读取</a-button>
        </a-space>
      </a-form>
    </ConsolePanel>
    </div>

    <div v-if="isAdmin && adminTab === 'devices'" role="tabpanel" class="script-admin-tab-stack">
      <AuxDeviceManagementPanel :can-act="canAct" />
    </div>

    <div v-if="isAdmin" v-show="adminTab === 'billing'" role="tabpanel" class="script-admin-tab-stack">
    <ConsolePanel title="脚本计费政策" description="冻结金目标、重启最低额和倍率由管理员统一设置。">
      <a-alert v-if="policyError" type="error" show-icon :message="policyError" class="page-alert">
        <template #action>
          <a-button size="small" data-script-billing-retry :loading="billingLoading" :onClick="pageEntry.bind(loadBillingSettings)">重试读取</a-button>
        </template>
      </a-alert>
      <a-form layout="vertical">
        <div class="form-grid">
          <a-form-item label="创建冻结额（元）" :html-for="fieldId('policyTarget')">
            <a-input-number :id="fieldId('policyTarget')" string-mode :value="policyForm.target" :onUpdate:value="pageEntry.bind(setPolicyField, 'target')" :min="0" :precision="6" :disabled="!escrowPolicy || savingPolicy" />
          </a-form-item>
          <a-form-item label="再次启动最低额（元）" :html-for="fieldId('policyMinimum')">
            <a-input-number :id="fieldId('policyMinimum')" string-mode :value="policyForm.minimum" :onUpdate:value="pageEntry.bind(setPolicyField, 'minimum')" :min="0" :precision="6" :disabled="!escrowPolicy || savingPolicy" />
          </a-form-item>
          <a-form-item label="冻结金脚本倍率（X）" :html-for="fieldId('policyMultiplier')">
            <a-input-number :id="fieldId('policyMultiplier')" string-mode :value="policyForm.multiplier" :onUpdate:value="pageEntry.bind(setPolicyField, 'multiplier')" :min="0" :precision="6" :disabled="!escrowPolicy || savingPolicy" />
          </a-form-item>
        </div>
        <a-button type="primary" :loading="savingPolicy" :disabled="!escrowPolicy" :onClick="pageEntry.bind(saveEscrowPolicy)">保存冻结金政策</a-button>
        <a-form-item label="一次性激活码售价（元）" :html-for="fieldId('activationPrice')" class="billing-panel">
          <a-input-number :id="fieldId('activationPrice')" string-mode :value="priceForm" :onUpdate:value="pageEntry.bind(setPriceForm)" :min="0" :precision="6" :disabled="!activationPrice || savingPrice" />
          <div class="hint">使用账户钱包购买；设置为 0 时停售，不影响已购或已兑换的资格。</div>
        </a-form-item>
        <a-button type="primary" :loading="savingPrice" :disabled="!activationPrice" :onClick="pageEntry.bind(saveActivationPrice)">保存激活码售价</a-button>
      </a-form>
    </ConsolePanel>
    </div>

    <div v-show="!isAdmin || adminTab === 'scripts'" role="tabpanel" class="script-admin-tab-stack">
    <!-- 诉求 ②：这行绑定提示只属于用户侧「我的脚本」。
         管理员视图（script-admin）是运维入口，提示他去绑手机/微信没有意义 ——
         服务端也按同一判据放行（CreateScript 的 SkipOwnerBindingCheck）。 -->
    <a-alert
      v-if="!isAdmin"
      type="info"
      show-icon
      class="page-alert"
      message="创建脚本前须绑定手机号和微信"
      description="冻结金模式可重复启动，每次使用新的运行令牌。每个激活码可运行一次，用完后可编辑脚本换码或改用冻结金。购买和兑换激活码不要求双绑定。"
    />

    <ConsoleSummaryGrid v-if="listReady">
      <a-card :bordered="false" class="summary-card"><a-statistic title="脚本数" :value="summary.total ?? '—'" /></a-card>
      <a-card :bordered="false" class="summary-card"><a-statistic title="启用脚本" :value="summary.enabled ?? '—'" /></a-card>
      <a-card :bordered="false" class="summary-card">
        <a-statistic v-if="isAdmin" title="旧版预扣额" :prefix="summary.reserved === null ? undefined : '¥'" :value="summary.reserved ?? '—'" :precision="6" />
        <a-statistic v-else title="当前冻结金额" :prefix="summary.escrowBalance === null ? undefined : '¥'" :value="summary.escrowBalance ?? '—'" :precision="6" />
      </a-card>
    </ConsoleSummaryGrid>
    <p v-if="summaryError" class="hint" role="status">脚本统计暂时不可用。<a-button type="link" size="small" :onClick="pageEntry.bind(loadScriptSummary)">重试统计</a-button></p>

    <ConsolePanel title="脚本指令" :description="scopeDescription">
      <p v-if="loading" role="status">正在加载…</p>
      <a-alert v-else-if="readError" type="error" show-icon :message="readError" class="page-alert" role="alert">
        <template #description><a-button :onClick="pageEntry.bind(loadScripts)">重试加载</a-button></template>
      </a-alert>
      <p v-if="hasClosingScripts" class="hint" role="status">正在等待已受理请求结算，列表会自动更新。</p>
      <!-- 通知区（2026-11-17 用户需求）。
           「显示因为没有心跳被撤销令牌等信息」——只展示需要用户知道的撤销，
           正常到寿与用户自己关闭都不出现（那时候说什么都是噪音）。
           排序由 collectScriptRevokeNotices 保证：warning 永远在最前。 -->
      <a-alert
        v-for="notice in revokeNotices"
        :key="'revoke-' + notice.scriptId + '-' + notice.reason"
        :type="scriptNoticeAlertType(notice.level)"
        show-icon
        :closable="notice.reason === 'remote_destruct'"
        class="page-alert"
        :message="'脚本「' + notice.scriptName + '」：' + notice.message"
        :description="notice.hint"
        @close="dismissRevokeNotice(notice)"
      />
      <ConsoleTableShell ref="scriptTableShell" label="脚本指令列表">
        <a-table bordered table-layout="fixed" :data-source="rows" :columns="columns" :loading="loading" :pagination="false"
          row-key="id" :show-header="isAdmin" :class="{ 'personal-scripts': !isAdmin }" :scroll="isAdmin ? { x: tableScrollX } : undefined">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name' || !isAdmin">
              <div class="script-name-cell"><strong>{{ record.name }}</strong><a-tag :color="isEscrowClosing(record) ? 'orange' : record.enabled ? 'green' : 'default'">{{ isEscrowClosing(record) ? (record.escrowNeedsReconciliation ? '待人工核对' : '待结算') : record.enabled ? '启用' : '停用' }}</a-tag><a-tag v-if="isAdministrator && record.parameterSnapshot?.['script.ui.debugMode'] === true" color="volcano" data-script-debug-badge>调试模式</a-tag></div>
              <p v-if="isEscrowClosing(record)" data-escrow-settlement class="table-hint">{{ settlementHint(record) }}</p>
              <p v-if="record.description" class="table-hint">{{ record.description }}</p>
              <div v-if="!isAdmin" class="script-meta">
                <span>预置参数 {{ Object.keys(record.presetParams || {}).length }} 个</span>
                <span>答题计费 {{ scriptBillingText(record) }}</span>
                <span v-if="record.billingMode === 'escrow' && scriptEscrowBalanceText(record)">当前冻结余额 ¥{{ scriptEscrowBalanceText(record) }}</span>
                <span>更新于 {{ formatDateTime(record.updatedAt) }}</span>
              </div>
            </template>
            <UserEntityLink v-else-if="column.key === 'owner'" :user-id="record.ownerId" :username="record.ownerName" :clickable="isAdmin" />
            <template v-if="column.key === 'command'">
              <div class="command-cell">
                <span v-if="record.agreementSigned === false" class="table-hint">考试模式协议未签收或已过期，无法启动。请新建脚本指令，重新签收当前协议。</span>
                <template v-else-if="isOwnScript(record) || isAdmin">
                  <span v-if="isScriptRunConsumed(record)" class="table-hint">一次性资格已使用（长、短命令共用）；不代表客户端已启动。<template v-if="isOwnScript(record)">本次运行结束后，可在「编辑」中换新激活码或改用冻结金。</template></span>
                  <div class="command-group" data-script-command-group="long">
                    <div class="command-group-header">
                      <strong class="command-group-title">{{ isAdmin ? '长命令' : '长地址' }}</strong>
                      <div v-if="isOwnScript(record)" class="command-actions">
                        <a-button v-if="record.launcherAuthorization?.status === 'replacement_required' || (!isAdmin && record.linkRevision)"
                          size="small" data-script-replace-launcher :loading="replacingLink" :disabled="!canReplaceEntry(record, 'launcher')"
                          :onClick="pageEntry.bind(replaceLink, record, 'launcher')">{{ isAdmin ? '重新生成长命令' : '重新生成长地址' }}</a-button>
                        <a-button v-if="record.launcherAuthorization?.status !== 'replacement_required'" size="small"
                          :onClick="pageEntry.bind(openShortAuthorization, record, 'full')"
                          :disabled="replacingLink || !canUseScriptEntry(record) || (record.scheme !== 'https' && !isLocalHTTPLauncherRecord(record))">长命令授权设置</a-button>
                      </div>
                    </div>
                    <a-alert v-if="record.launcherAuthorization?.status === 'replacement_required'" type="warning" message="旧版长命令已停用，需重新生成新版启动命令" />
                    <ScriptCommandVariants v-else-if="!isScriptRunConsumed(record)" kind="long" :script-name="record.name" :admin="isAdmin"
                      :commands="commandSetFor(record, 'long')"
                      :busy="replacingLink"
                      :onCopyCommand="pageEntry.bind(copyCommand, record, 'long')" />
                    <span v-if="record.scheme === 'http' && !isLocalHTTPLauncherRecord(record)" class="table-hint">授权指令仅支持 HTTPS</span>
                    <span v-if="record.launcherAuthorization" class="table-hint">长命令 · {{ shortAuthorizationStatus(record.launcherAuthorization.status) }} · {{ authorizationUsesText(record.launcherAuthorization) }}<template v-if="record.launcherAuthorization.expiresAt"> · 有效至 {{ formatDateTime(record.launcherAuthorization.expiresAt) }}</template></span>
                  </div>
                  <div class="command-group" data-script-command-group="short">
                    <div class="command-group-header">
                      <strong class="command-group-title">{{ isAdmin ? '短命令' : '短地址' }}</strong>
                      <div v-if="isOwnScript(record)" class="command-actions">
                        <a-button v-if="!isAdmin && record.linkRevision && record.shortAuthorization?.address"
                          size="small" data-script-replace-short :disabled="!canReplaceEntry(record, 'short') || replacingLink"
                          :onClick="pageEntry.bind(openShortAuthorization, record, 'short', true)">重新生成短地址</a-button>
                        <a-button size="small" :onClick="pageEntry.bind(openShortAuthorization, record, 'short')"
                          :disabled="replacingLink || !canUseScriptEntry(record) || record.scheme !== 'https'">{{ shortActionLabel(record) }}</a-button>
                      </div>
                    </div>
                    <a-alert v-if="record.shortAuthorization?.status === 'replacement_required'" type="warning" message="旧版短命令已停用，需重新生成新版短命令" />
                    <ScriptCommandVariants v-else-if="record.shortAuthorization?.address && !isScriptRunConsumed(record)" kind="short" :script-name="record.name" :admin="isAdmin"
                      :commands="commandSetFor(record, 'short')"
                      :busy="replacingLink"
                      :onCopyCommand="pageEntry.bind(copyCommand, record, 'short')" />
                    <span v-if="record.shortAuthorization" class="table-hint">短命令 · {{ shortAuthorizationStatus(record.shortAuthorization.status) }} · {{ authorizationUsesText(record.shortAuthorization, true) }}<template v-if="record.shortAuthorization.expiresAt"> · 有效至 {{ formatDateTime(record.shortAuthorization.expiresAt) }}</template></span>
                  </div>
                </template>
              </div>
            </template>
            <div v-else-if="column.key === 'billing'">
              <span>{{ scriptBillingText(record) }}</span>
              <p v-if="record.billingMode === 'escrow' && scriptEscrowBalanceText(record)" class="table-hint">当前冻结余额 ¥{{ scriptEscrowBalanceText(record) }}</p>
            </div>
            <span v-else-if="column.key === 'preset'">{{ Object.keys(record.presetParams || {}).length }} 个</span>
            <span v-else-if="column.key === 'updatedAt'">{{ formatDateTime(record.updatedAt) }}</span>
            <a-space v-if="column.key === 'operation' || !isAdmin" class="script-operations" wrap>
              <a-button type="link" style="padding: 0" :disabled="isEscrowClosing(record)" :onClick="pageEntry.bind(openEdit, record)">编辑</a-button>
              <!-- 远程自毁（2026-12-06 用户需求）：「销毁使用该脚本url激活的客户端」。
                   用户原话的语义是销毁该脚本 URL 的全部在线客户端 —— 服务端按脚本
                   下发指令，客户端在下一次心跳收到后删除自身痕迹并退出。 -->
              <a-popconfirm title="向使用该脚本激活的在线客户端发出自毁指令？" description="客户端只接受激活时绑定的源，收到后先隐藏面板再清理自身痕迹；执行结果以客户端实际状态为准，指令无法撤销。" ok-text="销毁客户端" cancel-text="取消" :disabled="destroying || saving || deleting || isEscrowClosing(record)" :onConfirm="pageEntry.bind(handleDestroyClients, record)">
                <a-button type="link" danger style="padding: 0" data-script-destroy-row :disabled="destroying || saving || deleting || isEscrowClosing(record)">销毁客户端</a-button>
              </a-popconfirm>
              <a-popconfirm title="删除此脚本？" :description="record.billingMode === 'escrow' ? '删除后停止受理新请求，已受理请求结算完成后返还剩余冻结金。' : '删除成功后无法继续启动；一次性资格不会重新发放。'" ok-text="删除" cancel-text="取消" :onConfirm="pageEntry.bind(handleDelete, record)">
                <a-button type="link" danger style="padding: 0" :disabled="deleting || saving || !!activeCloseConfirmation || isEscrowClosing(record)">删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
          <template #emptyText><a-empty v-if="listReady && !loading && !readError" description="暂无脚本指令" /></template>
        </a-table>
      </ConsoleTableShell>
      <ConsolePageControls label="脚本指令分页" :page="listPage" :has-next="listHasNext" :busy="scriptListBusy()" :onChange="pageEntry.bind(turnScriptPage)" />
    </ConsolePanel>
    </div>

    <a-modal v-if="modalOpen" :key="editorKey" :open="modalOpen" :title="editing ? '编辑脚本指令' : '新建脚本指令'" width="820px" wrap-class-name="script-editor-modal" ok-text="保存" cancel-text="取消" :confirm-loading="saving" :ok-button-props="{ disabled: (!editing && !scriptSigned) || (form.renewing && (!form.confirmReuse || (form.billingMode === 'escrow' ? !escrowPolicy : !form.entitlementId))) }" :closable="!saving && !activationBusy" :mask-closable="!saving && !activationBusy" :keyboard="!saving && !activationBusy" :cancel-button-props="{ disabled: saving || activationBusy }" :onOk="editorEntry.bind(handleSubmit)" :onCancel="editorEntry.bind(closeModal)" :wrap-props="{ 'aria-modal': true }">
      <div ref="modalSurface" class="script-editor-surface" :onInputCapture="editorEntry.guardNative" :onChangeCapture="editorEntry.guardNative" :onClickCapture="editorEntry.guardNative" :onKeydownCapture="editorEntry.guardNative">
      <a-form layout="vertical" :model="form" :disabled="saving" class="script-editor-form">
        <section class="editor-section editor-section--identity">
          <div class="editor-hero-row">
            <a-form-item label="脚本名称" :html-for="fieldId('name')" required class="editor-hero-name">
              <a-input :id="fieldId('name')" :value="form.name" :onUpdate:value="editorEntry.bind(setFormField, 'name')" :maxlength="80" placeholder="例如：超星答题助手" size="large" />
            </a-form-item>
            <div class="editor-status-tile">
              <div class="editor-status-tile__text">
                <label :for="fieldId('enabled')" class="editor-status-tile__label">启用状态</label>
                <span class="editor-status-tile__desc">{{ form.enabled ? '允许客户端接入' : '已暂停接入' }}</span>
              </div>
              <a-switch :id="fieldId('enabled')" :checked="form.enabled" :onUpdate:checked="editorEntry.bind(setFormField, 'enabled')" />
            </div>
          </div>
        </section>

        <section class="editor-section">
          <header class="editor-section__head">
            <div>
              <h3 class="editor-section__title">交互与运行体验</h3>
              <p class="editor-section__desc">配置答题触发方式、悬浮面板行为及快捷键。</p>
            </div>
            <span class="editor-section__badge">交互设置</span>
          </header>
          <div v-if="initialInteractionState === 'loading'" role="status" class="editor-inline-banner">正在读取管理员预置的交互设置…</div>
          <div v-else-if="initialInteractionState === 'error'" role="status" class="editor-inline-banner editor-inline-banner--warn">
            <span>未能读取管理员预置，请手动填写交互设置。</span>
            <a-button v-if="!form.interactionChanged" type="link" size="small" :onClick="editorEntry.bind(loadInitialInteraction)">重试读取</a-button>
          </div>
          <a-form-item label="答题模式" :html-for="fieldId('answerMode')" required>
            <a-radio-group :id="fieldId('answerMode')" data-script-answer-mode :value="form.answerMode"
              class="editor-choice-grid editor-choice-grid--2"
              :disabled="initialInteractionState === 'loading'" :onUpdate:value="editorEntry.bind(setInteractionField, 'answerMode')">
              <a-radio value="auto" class="editor-choice-card" :class="{ 'is-selected': form.answerMode === 'auto' }">
                <span class="editor-choice-card__title">自动答题</span>
                <span class="editor-choice-card__desc">页面就绪后自动搜题并填写答案</span>
              </a-radio>
              <a-radio value="manual" class="editor-choice-card" :class="{ 'is-selected': form.answerMode === 'manual' }">
                <span class="editor-choice-card__title">手动答题</span>
                <span class="editor-choice-card__desc">按下快捷键触发，自由控制每次作答题数</span>
              </a-radio>
            </a-radio-group>
          </a-form-item>
          <div v-if="form.answerMode === 'manual'" class="editor-subpanel">
            <div class="editor-field-grid">
              <a-form-item label="答题按键" :html-for="fieldId('answerKey')" required>
                <ScriptShortcutInput :id="fieldId('answerKey')" field="answerKey" :model-value="form.answerKey" :disabled="saving || initialInteractionState === 'loading'"
                  required :onUpdate:modelValue="editorEntry.bind(setInteractionField, 'answerKey')" />
              </a-form-item>
              <a-form-item data-script-manual-answer-count label="一次答几题" :html-for="fieldId('manualAnswerCount')" required>
                <a-input-number :id="fieldId('manualAnswerCount')" :value="form.manualAnswerCount" :min="1" style="width: 100%"
                  :disabled="saving || initialInteractionState === 'loading'" :onUpdate:value="editorEntry.bind(setInteractionField, 'manualAnswerCount')" />
                <p class="hint">按一次答题键处理指定题数；1–4 题同时搜题，超过 4 题时每批最多并发 4 题。</p>
              </a-form-item>
            </div>
          </div>
          <a-form-item label="面板显示模式" :html-for="fieldId('panelMode')" required>
            <a-radio-group :id="fieldId('panelMode')" data-script-panel-mode :value="form.panelMode"
              class="editor-choice-grid editor-choice-grid--3"
              :disabled="initialInteractionState === 'loading'"
              :onUpdate:value="editorEntry.bind(setInteractionField, 'panelMode')">
              <a-radio value="always" class="editor-choice-card" :class="{ 'is-selected': form.panelMode === 'always' }">
                <span class="editor-choice-card__title">一直显示</span>
                <span class="editor-choice-card__desc">常驻显示悬浮状态面板</span>
              </a-radio>
              <a-radio value="hold" class="editor-choice-card" :class="{ 'is-selected': form.panelMode === 'hold' }">
                <span class="editor-choice-card__title">按一次切换</span>
                <span class="editor-choice-card__desc">默认隐藏，按一次显示/隐藏，长按紧急隐藏</span>
              </a-radio>
              <a-radio value="never" class="editor-choice-card" :class="{ 'is-selected': form.panelMode === 'never' }">
                <span class="editor-choice-card__title">一直不显示</span>
                <span class="editor-choice-card__desc">完全静默运行，不显示界面</span>
              </a-radio>
            </a-radio-group>
          </a-form-item>
          <div class="editor-field-grid">
            <a-form-item v-if="form.panelMode === 'hold'" label="面板切换按键" :html-for="fieldId('panelKey')" required>
              <ScriptShortcutInput :id="fieldId('panelKey')" field="panelKey" :model-value="form.panelKey" :disabled="saving || initialInteractionState === 'loading'"
                :hint="panelShortcutHint" required :onUpdate:modelValue="editorEntry.bind(setInteractionField, 'panelKey')" />
            </a-form-item>
            <a-form-item label="自毁按键" :html-for="fieldId('exitKey')">
              <ScriptShortcutInput :id="fieldId('exitKey')" field="exitKey" :model-value="form.exitKey" :disabled="saving || initialInteractionState === 'loading'"
                clearable :onUpdate:modelValue="editorEntry.bind(setInteractionField, 'exitKey')" />
              <p class="hint">可留空。此处只记录按键设置，不启用客户端自毁操作。</p>
            </a-form-item>
          </div>
          <div class="editor-toggle-stack">
            <div class="editor-toggle-card">
              <div class="editor-toggle-card__body">
                <label :for="fieldId('deepThinking')" class="editor-toggle-card__title">深度思考</label>
                <p class="hint">开启时：脚本搜题请求会带 deepThinking，模型进行多轮推理与联网搜索，等待更久、费用更高。关闭后走普通搜题。</p>
              </div>
              <a-switch :id="fieldId('deepThinking')" data-script-deep-thinking :checked="form.deepThinking === true"
                :disabled="saving || initialInteractionState === 'loading'"
                :onUpdate:checked="editorEntry.bind(setInteractionField, 'deepThinking')" />
            </div>
            <div v-if="isAdministrator" class="editor-toggle-card" data-script-debug-card>
              <div class="editor-toggle-card__body">
                <label :for="fieldId('debugMode')" class="editor-toggle-card__title">调试模式（仅管理员可见）</label>
                <p class="hint">仅管理员可见。开启后将忽略日志白名单过滤、脱敏省略及日志开关限制，上传客户端与页面的全部运行日志（含完整控制台输出、原始错误信息与完整调用堆栈），用于开发调试；同时在原 PowerShell 窗口或 HTA 调试控制台显示调试输出，启动结束或失败后，交互式终端会暂停，按 Enter 键继续。重定向或非交互运行时不等待输入。</p>
              </div>
              <a-switch :id="fieldId('debugMode')" data-script-debug-mode :checked="form.debugMode"
                :disabled="saving"
                :onUpdate:checked="editorEntry.bind(setDebugMode)" />
            </div>
          </div>
        </section>

        <section class="editor-section">
          <header class="editor-section__head">
            <div>
              <h3 class="editor-section__title">脚本计费与运行</h3>
              <p v-if="canRenew" class="editor-section__desc">原激活码已使用。请选择续用方式，或仅编辑脚本信息。请先退出正在运行的客户端。</p>
              <p v-else-if="renewalCandidate" class="editor-section__desc">请更新服务端并刷新页面后再续用脚本。</p>
              <p v-else class="editor-section__desc">激活码用完后，脚本所有者可换码或改用冻结金。公网启动地址须使用 HTTPS。</p>
            </div>
            <span class="editor-section__badge">计费与租约</span>
          </header>
          <a-form-item :label="canRenew ? '续用方式' : '计费模式'" :html-for="fieldId('billingMode')">
            <a-button v-if="canRenew && form.renewing" type="link" :disabled="activationBusy || saving" :onClick="editorEntry.bind(cancelRenewal)">取消续用，仅编辑脚本信息</a-button>
            <div :id="fieldId('billingMode')" class="editor-mode-cards" data-script-billing-mode>
              <button
                type="button"
                class="editor-mode-card"
                :class="{ 'is-selected': form.billingMode === 'escrow' }"
                :aria-pressed="form.billingMode === 'escrow'"
                :data-script-renewal="canRenew ? 'escrow' : undefined"
                :disabled="(editing && !canRenew) || activationBusy || saving"
                @click="editorEntry.bind(setFormField, 'billingMode')('escrow')"
              >
                <span class="editor-mode-card__head">
                  <strong>{{ canRenew ? '改用冻结金' : '冻结金模式' }}</strong>
                  <span class="editor-mode-card__pill">可重复启动</span>
                </span>
                <span class="editor-mode-card__desc">按实际搜题消耗结算，关闭脚本后自动返还剩余冻结金。</span>
              </button>
              <button
                type="button"
                class="editor-mode-card"
                :class="{ 'is-selected': activationSelected }"
                :aria-pressed="activationSelected"
                :data-script-renewal="canRenew ? 'activation_code' : undefined"
                :disabled="(editing && !canRenew) || activationBusy || saving"
                @click="editorEntry.bind(setFormField, 'billingMode')('activation_code')"
              >
                <span class="editor-mode-card__head">
                  <strong>{{ canRenew ? '换新激活码' : '一次性激活码' }}</strong>
                  <span class="editor-mode-card__pill">0 倍率计费</span>
                </span>
                <span class="editor-mode-card__desc">每个激活码只能成功运行一次，长短命令共用这次资格，不冻结钱包余额。</span>
              </button>
              <div v-if="form.billingMode === 'legacy'" class="editor-mode-card is-selected is-readonly">
                <span class="editor-mode-card__head">
                  <strong>旧版脚本</strong>
                  <span class="editor-mode-card__pill">只读</span>
                </span>
                <span class="editor-mode-card__desc">沿用历史计费配置。</span>
              </div>
            </div>
          </a-form-item>
          <template v-if="form.billingMode === 'escrow'">
            <div v-if="escrowPolicy" class="editor-policy-strip">
              <div class="editor-policy-metric">
                <span>{{ form.renewing ? '续用冻结' : '创建冻结' }}</span>
                <strong>¥{{ displayMicros(escrowPolicy.targetMicros) }}</strong>
              </div>
              <div class="editor-policy-metric">
                <span>再次启动最低</span>
                <strong>¥{{ displayMicros(escrowPolicy.minimumMicros) }}</strong>
              </div>
              <div class="editor-policy-metric">
                <span>管理员倍率</span>
                <strong>{{ displayMicros(escrowPolicy.multiplierMicros) }}X</strong>
              </div>
            </div>
            <p v-else class="editor-inline-banner editor-inline-banner--warn">冻结金政策未读取成功。<a-button size="small" :onClick="editorEntry.bind(loadBillingSettings)">重新读取</a-button></p>
            <div class="editor-toggle-card editor-toggle-card--compact">
              <div class="editor-toggle-card__body">
                <label :for="fieldId('autoTopUp')" class="editor-toggle-card__title">再次启动时自动补足冻结金</label>
                <p class="hint">余额低于最低启动额时自动从钱包补齐至创建冻结额。</p>
              </div>
              <a-switch :id="fieldId('autoTopUp')" :checked="form.autoTopUp" :onUpdate:checked="editorEntry.bind(setFormField, 'autoTopUp')" />
            </div>
          </template>
          <template v-if="activationSelected">
            <div class="editor-subpanel">
              <p class="hint" style="margin-top: 0">一次性激活码按 0 倍率计费。</p>
              <template v-if="canRedeem">
                <p v-if="form.entitlementId" role="status" class="editor-inline-banner editor-inline-banner--ok">
                  <span>已兑换，待保存。<template v-if="activationFrozenUntil">请在 {{ formatDateTime(activationFrozenUntil) }} 前保存。</template>未绑定的资格将在兑换 30 分钟后释放。</span>
                  <a-button size="small" :onClick="editorEntry.bind(clearActivationSelection)">更换激活码</a-button>
                </p>
                <template v-else>
                  <div class="editor-activation-actions">
                    <a-popconfirm title="确认从钱包购买一次性激活码？" description="按显示价格扣除钱包余额，购买后可在购买记录找回或分享给他人。" ok-text="确认" cancel-text="取消" :onConfirm="editorEntry.bind(buyActivationCode)">
                      <a-button :loading="purchasingCode" :disabled="!canBuyActivationCode">{{ activationPrice?.enabled ? '钱包购买 ¥' + activationPrice.price : '购买暂未开放' }}</a-button>
                    </a-popconfirm>
                    <a-button :disabled="activationBusy" :onClick="editorEntry.bind(openPurchases)">从购买记录选择</a-button>
                  </div>
                  <a-form-item label="激活码" :html-for="fieldId('activationCode')" class="editor-activation-input">
                    <div class="editor-activation-redeem-row">
                      <a-input :id="fieldId('activationCode')" :value="activationCode" autocomplete="off" :maxlength="68" :disabled="activationBusy || Boolean(purchasedCode)" :onUpdate:value="editorEntry.bind(setActivationCode)" placeholder="输入激活码" />
                      <a-button type="primary" :loading="redeemingCode" :disabled="activationBusy || !activationCode" :onClick="editorEntry.bind(redeemActivationCode)">{{ form.renewing ? '兑换续用资格' : '兑换创建资格' }}</a-button>
                    </div>
                    <p v-if="purchasedCode" class="hint">激活码已填入，可直接兑换。<a-button size="small" type="link" :onClick="editorEntry.bind(clearActivationSelection)">更换激活码</a-button></p>
                  </a-form-item>
                </template>
              </template>
            </div>
          </template>
          <div v-if="form.renewing" class="editor-subpanel">
            <strong>原长短命令将继续有效</strong>
            <p class="hint">有效期内次数已用完的入口将各补 1 次，其他入口保留剩余次数。已过期的入口需手动续期，已撤销的入口不会恢复。</p>
            <label class="editor-agreement-consent" :class="{ 'is-checked': form.confirmReuse }">
              <input type="checkbox" data-script-confirm-reuse :checked="form.confirmReuse" :disabled="saving || activationBusy"
                :onChange="editorEntry.bind(confirmReuse)" />
              <span>我确认继续使用原地址，持有原命令的人仍可{{ form.billingMode === 'escrow' ? '消耗我的冻结金' : '使用新激活码的唯一一次运行资格' }}。</span>
            </label>
          </div>
          <div v-if="form.billingMode !== 'legacy'" class="editor-runtime-row">
            <a-form-item label="运行令牌有效期（分钟）" :html-for="fieldId('runDurationMinutes')" class="editor-runtime-duration">
              <div class="editor-duration-controls">
                <a-input-number :id="fieldId('runDurationMinutes')" :value="form.runDurationMinutes" :onUpdate:value="editorEntry.bind(setFormField, 'runDurationMinutes')" :min="1" :max="150" :precision="0" />
                <div class="editor-duration-presets" aria-label="快捷时长">
                  <button
                    v-for="mins in [60, 120, 150]"
                    :key="mins"
                    type="button"
                    class="editor-duration-chip"
                    :class="{ 'is-active': Number(form.runDurationMinutes) === mins }"
                    :disabled="saving"
                    @click="editorEntry.bind(setFormField, 'runDurationMinutes')(mins)"
                  >{{ mins }} 分钟</button>
                </div>
              </div>
            </a-form-item>
            <div class="editor-toggle-card editor-toggle-card--compact">
              <div class="editor-toggle-card__body">
                <label :for="fieldId('notifyOnDenied')" class="editor-toggle-card__title">启动被拒时在客户端提示</label>
                <p class="hint">令牌失效或额度不足时向客户端展示原因。</p>
              </div>
              <a-switch :id="fieldId('notifyOnDenied')" :checked="form.notifyOnDenied" :onUpdate:checked="editorEntry.bind(setFormField, 'notifyOnDenied')" />
            </div>
          </div>
        </section>

        <!-- 跳过手机号/微信绑定校验（2026-11-17 用户需求）。
             「仅管理员可见」：showSkipBindingButton 按**角色**判断（不是视图模式）。
             续用时仅在管理员的个人视图中提供此选项。 -->
        <section v-if="canRequestSkipBinding" class="editor-section editor-section--admin">
          <header class="editor-section__head">
            <div>
              <h3 class="editor-section__title">管理员选项</h3>
              <p class="editor-section__desc">仅管理员可见。用于在创建或续用脚本时跳过手机号和微信绑定校验。</p>
            </div>
            <span class="editor-section__badge editor-section__badge--warn">管理员专属</span>
          </header>
          <div class="editor-toggle-card editor-toggle-card--compact">
            <div class="editor-toggle-card__body">
              <label :for="fieldId('skipBinding')" class="editor-toggle-card__title">跳过绑定校验</label>
              <p class="hint">开启后本次操作不校验该账号是否绑定手机号和微信。普通用户看不到此开关，服务端也会按角色拒绝非管理员传入的跳过请求。</p>
            </div>
            <a-popconfirm
              :title="buildSkipBindingConfirmText({ isAdmin: true }).title"
              :description="buildSkipBindingConfirmText({ isAdmin: true }).content"
              :ok-text="buildSkipBindingConfirmText({ isAdmin: true }).okText"
              :cancel-text="buildSkipBindingConfirmText({ isAdmin: true }).cancelText"
              :onConfirm="editorEntry.bind(confirmSkipBinding)"
            >
              <a-switch
                :id="fieldId('skipBinding')"
                :checked="skipBindingCheck"
                :disabled="saving"
                checked-children="已跳过"
                un-checked-children="校验中"
              />
            </a-popconfirm>
          </div>
        </section>

        <section v-if="!editing" class="editor-section editor-section--agreement">
          <header class="editor-section__head">
            <div>
              <h3 class="editor-section__title">考试模式用户协议</h3>
              <p v-if="scriptAgreement" class="editor-section__desc">{{ scriptAgreement.summary }}</p>
            </div>
            <span v-if="scriptAgreement" class="editor-section__badge">{{ scriptAgreement.version }}</span>
          </header>
          <template v-if="scriptAgreement">
            <pre class="script-agreement-body" tabindex="0" aria-label="用户协议正文">{{ scriptAgreement.body }}</pre>
            <p v-if="automaticExamDiagnostics" :id="fieldId('diagnostic-notice')" class="script-diagnostic-note">
              <strong>交付脚本前，请告知实际使用者。</strong>
              使用此脚本启动考试模式（含静默启动）时，若签收、运行凭据和租约均有效，客户端会按管理员策略自动向题库服务回传必要的诊断日志，不采集题目、答案或页面内容。使用者无须另行签收或手动发送，不能单独关闭回传。
            </p>
            <label class="editor-agreement-consent" :class="{ 'is-checked': scriptSigned }">
              <input type="checkbox" data-script-sign :checked="scriptSigned" :disabled="saving"
                :aria-describedby="automaticExamDiagnostics ? fieldId('diagnostic-notice') : undefined"
                :onChange="editorEntry.bind(setScriptSignature)" />
              <span>我已阅读并同意此版本用户协议，签收后创建本条脚本指令</span>
            </label>
          </template>
          <p v-else-if="agreementLoading" role="status" class="editor-inline-banner">正在读取当前用户协议…</p>
          <div v-else role="alert" class="editor-inline-banner editor-inline-banner--warn">
            <span>未能取得已发布的协议，暂时无法新建脚本。</span>
            <a-button size="small" :onClick="editorEntry.bind(loadScriptAgreement)">重试读取</a-button>
          </div>
        </section>
      </a-form>
      <a-alert v-if="saveError" type="error" show-icon :message="saveError" class="editor-save-error" />
      </div>
    </a-modal>
    <a-modal v-if="shortAuthorizationRecord" :open="true" :title="replacingShort ? '重新生成短地址' : shortAuthorizationMode === 'full' ? '长命令授权设置' : '短命令授权设置'" width="660px" :footer="null" :closable="!authorizationBusy" :mask-closable="!authorizationBusy" :keyboard="!authorizationBusy" :onCancel="pageEntry.bind(closeShortAuthorization)" :wrap-props="{ 'aria-modal': true }">
      <div ref="shortAuthorizationSurface" :onInputCapture="pageEntry.guardNative" :onChangeCapture="pageEntry.guardNative" :onClickCapture="pageEntry.guardNative" :onKeydownCapture="pageEntry.guardNative">
        <a-alert type="info" show-icon message="同一脚本同时只允许一个客户端在线" description="长短命令共用在线名额。已有客户端在线时拒绝新接入，请先退出原客户端。命令地址即授权，请妥善保管。" />
        <a-alert v-if="isScriptRunConsumed(shortAuthorizationRecord)" type="warning" show-icon class="consumed-authorization-alert" message="一次性资格已使用（长、短命令共用）" description="不能复制命令、生成短命令或重新授权。此状态不代表客户端已启动。" />
        <p v-if="shortAuthorizationMode === 'full'" class="hint">更新授权会重新生成长命令，旧命令随即失效。更新后请重新复制。</p>
        <a-form layout="vertical" class="short-authorization-form" :disabled="authorizationBusy || isScriptRunConsumed(shortAuthorizationRecord)">
          <template v-if="shortAuthorizationMode === 'short'">
            <a-form-item label="短地址格式" :html-for="fieldId('shortFormat')" required>
              <a-select :id="fieldId('shortFormat')" :value="shortAuthorizationForm.domainFormat" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'domainFormat')" :options="authorizationFormatChoices" option-filter-prop="label" :show-search="authorizationFormatChoices.length > 5" data-script-short-format />
              <p class="hint">先选择管理员允许的格式，再填写子域名或路径。完整地址会自动补上 HTTPS。</p>
              <p class="hint">短地址全站唯一，已被占用的地址不能抢占，是否可用以保存结果为准。</p>
            </a-form-item>
            <a-form-item v-if="selectedAuthorizationFormat" :label="selectedAuthorizationFormat.kind === 'wildcard' ? '子域名' : '路径'" :html-for="fieldId('shortAddress')" required>
              <div class="short-address-slot">
                <span class="short-address-affix">{{ selectedAuthorizationFormat.kind === 'wildcard' ? 'https://' : 'https://' + selectedAuthorizationFormat.host + '/' }}</span>
                <a-input :id="fieldId('shortAddress')" :value="shortAuthorizationForm.slot" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'slot')" autocomplete="off" :maxlength="512" :placeholder="selectedAuthorizationFormat.kind === 'wildcard' ? '例如 a' : '例如 team/run'" data-script-short-address />
                <span v-if="selectedAuthorizationFormat.kind === 'wildcard'" class="short-address-affix">.{{ selectedAuthorizationFormat.host }}</span>
              </div>
              <p class="hint">{{ selectedAuthorizationFormat.kind === 'wildcard' ? '仅填写子域名前缀，例如 a；访问生成的子域名根地址即可，不要重复填写域名。' : '仅填写路径，例如 team/run；不要填写域名或协议。' }}</p>
            </a-form-item>
            <div v-else-if="shortAuthorizationForm.address" class="short-existing-address" data-script-short-existing>
              <span>现有短地址</span><code>{{ shortAuthorizationForm.address }}</code>
              <p class="hint">此地址不在当前允许格式中，已保留原值。选择上方的新格式后才会替换，是否可继续使用由服务端校验。</p>
            </div>
            <div v-if="domainFormatsFailed" class="editor-inline-banner editor-inline-banner--warn" role="alert">
              <span>可用短地址域名读取失败，请重试读取。</span>
              <a-button size="small" data-script-formats-retry :loading="domainFormatsLoading" :onClick="pageEntry.bind(reloadDomainFormatsForModal)">重新读取域名</a-button>
            </div>
            <p class="short-address-preview" data-script-short-preview>完整地址：<code>{{ authorizationAddress || '填写后显示完整地址' }}</code></p>
            <p v-if="authorizationReservedError" class="form-error" role="alert">{{ authorizationReservedError }}</p>
            <a-alert
              v-if="shortAuthorizationRetired"
              type="warning"
              show-icon
              class="retired-short-alert"
              data-script-short-retired-alert
              message="原短地址已撤销退役，重新启用需生成或填写新短地址"
              description="原短地址已永久退役不可复用，请填写新的子域名或路径并重新设置有效期。"
            />
          </template>
          <a-alert v-if="replacingShort" type="warning" show-icon class="replace-short-alert" message="更换后，原短地址的全部启动命令均失效。长地址不变，保留原有效期和剩余次数。" />
          <a-alert v-if="replacingShortNoRemainingUses" type="warning" show-icon class="replace-no-uses-alert" data-script-replace-no-uses-alert
            message="当前短地址已没有剩余使用次数（剩余 0 次）"
            description="重新生成短地址不会增加使用次数，更换后仍无法启动。如需继续使用，请先在「短命令授权设置」中增加剩余可用次数或开启不限次数。">
            <template v-if="selectedAuthorization?.status !== 'replacement_required'" #action>
              <a-button size="small" type="primary" ghost data-script-switch-short-authorization
                :disabled="authorizationBusy" :onClick="pageEntry.bind(switchReplaceToShortAuthorization)">去增加次数</a-button>
            </template>
          </a-alert>
          <template v-else>
          <p v-if="sameShortAddress" class="hint">
            <template v-if="selectedAuthorization?.status === 'expired' && !shortScheduleEdited">
              短命令已过期，请重新设置有效期。
              <a-button type="link" size="small" data-script-reset-schedule :onClick="pageEntry.bind(changeShortSchedule)">重新设置有效期</a-button>
            </template>
            <template v-else-if="preserveShortSchedule">
              仅修改次数会保留原有效期和时段。
              <a-button type="link" size="small" data-script-reset-schedule :onClick="pageEntry.bind(changeShortSchedule)">重新设置有效期</a-button>
            </template>
            <template v-else>保存时将按下方设置更新有效期。</template>
          </p>
          <a-form-item label="有效期" :html-for="fieldId('authorizationDurationMode')">
            <a-radio-group :id="fieldId('authorizationDurationMode')" class="authorization-mode-options" :value="shortAuthorizationForm.durationMode" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'durationMode')" button-style="solid">
              <a-radio-button value="limited">限时</a-radio-button>
              <a-radio-button value="permanent" :disabled="!authorizationAllowsForever">永久有效</a-radio-button>
              <a-radio-button value="windows">多个时段</a-radio-button>
            </a-radio-group>
            <a-alert
              v-if="isLegacyPermanentGrant"
              type="warning"
              show-icon
              class="legacy-permanent-alert"
              data-script-legacy-permanent-alert
              message="当前为历史永久有效（策略已关闭新增永久；修改有效期须选限时/时段）"
              :description="shortAuthorizationMode === 'full'
                ? '长命令更新授权不支持保留永久有效期；如需修改使用次数或重新授权，请先显式选择「限时」或「多个时段」并设置新的有效期。'
                : preserveShortSchedule
                  ? '仅修改剩余次数会保留原永久有效期；更换短地址或调整有效期须显式选择「限时」或「多个时段」。'
                  : '策略已关闭新增永久；更换短地址或调整有效期须显式选择「限时」或「多个时段」并设置新的有效期。'"
            />
            <p v-else-if="!authorizationAllowsForever" class="hint">管理员未允许此类命令永久有效，请设置时长或多个时段。</p>
          </a-form-item>
          <div v-if="shortAuthorizationForm.durationMode === 'windows'" class="authorization-windows">
            <p class="hint">在任一指定日期时段内可启动，时段之间暂停接入。最多 32 段，每段{{ shortAuthorizationMode === 'short' ? '最长 24 小时' : '最长 365 天' }}，开始时间不晚于未来 365 天；可以首尾相接，不能重叠。所有时段共用下方的可使用次数。</p>
            <div v-for="(window, index) in shortAuthorizationForm.windows" :key="window.key" class="authorization-window" data-script-authorization-window>
              <div class="authorization-window-heading"><strong>时段 {{ index + 1 }}</strong><a-button size="small" danger :disabled="shortAuthorizationForm.windows.length === 1" :onClick="pageEntry.bind(removeAuthorizationWindow, index)">删除</a-button></div>
              <div class="authorization-window-fields">
                <a-form-item label="开始时间" :html-for="fieldId('window-' + index + '-start')" required>
                  <a-input :id="fieldId('window-' + index + '-start')" type="datetime-local" step="any" :value="window.startsAt" :onUpdate:value="pageEntry.bind(setAuthorizationWindowField, index, 'startsAt')" />
                </a-form-item>
                <a-form-item label="结束时间" :html-for="fieldId('window-' + index + '-end')" required>
                  <a-input :id="fieldId('window-' + index + '-end')" type="datetime-local" step="any" :value="window.expiresAt" :onUpdate:value="pageEntry.bind(setAuthorizationWindowField, index, 'expiresAt')" />
                </a-form-item>
              </div>
            </div>
            <a-button :disabled="shortAuthorizationForm.windows.length >= 32" :onClick="pageEntry.bind(addAuthorizationWindow)">添加时段（{{ shortAuthorizationForm.windows.length }} / 32）</a-button>
            <p class="hint">所有时间使用本机时区；这里只设置指定日期，不会每天重复。</p>
          </div>
          <a-form-item v-if="shortAuthorizationForm.durationMode !== 'windows'" label="生效方式" :html-for="fieldId('authorizationStartMode')">
            <a-radio-group :id="fieldId('authorizationStartMode')" :value="shortAuthorizationForm.startMode" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'startMode')" button-style="solid">
              <a-radio-button value="immediate">立即生效</a-radio-button>
              <a-radio-button value="scheduled">指定时间</a-radio-button>
            </a-radio-group>
          </a-form-item>
          <a-form-item v-if="shortAuthorizationForm.durationMode !== 'windows' && shortAuthorizationForm.startMode === 'scheduled'" label="生效时间" :html-for="fieldId('authorizationStartsAt')" required>
            <a-input :id="fieldId('authorizationStartsAt')" type="datetime-local" step="any" :value="shortAuthorizationForm.startsAt" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'startsAt')" />
            <p class="hint">使用本机时区。</p>
          </a-form-item>
          <a-form-item v-if="shortAuthorizationForm.durationMode === 'limited'" label="持续时长（分钟）" :html-for="fieldId('shortDuration')" required>
            <a-space wrap>
              <a-input-number :id="fieldId('shortDuration')" :value="shortAuthorizationForm.durationMinutes" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'durationMinutes')" :min="1" :max="shortAuthorizationMode === 'short' ? 1440 : 525600" :precision="0" placeholder="请填写时长" />
              <a-button size="small" :onClick="pageEntry.bind(setShortAuthorizationField, 'durationMinutes', 15)">15 分钟</a-button>
              <a-button size="small" :onClick="pageEntry.bind(setShortAuthorizationField, 'durationMinutes', 60)">1 小时</a-button>
              <a-button size="small" :onClick="pageEntry.bind(setShortAuthorizationField, 'durationMinutes', 1440)">1 天</a-button>
            </a-space>
            <p class="hint">从生效时开始计时，{{ shortAuthorizationMode === 'short' ? '最长 24 小时。' : '最长 365 天。' }}</p>
          </a-form-item>
          <a-form-item v-if="shortAuthorizationMode === 'full'" label="可使用次数" :html-for="fieldId('authorizationMaxUses')">
            <a-input-number :id="fieldId('authorizationMaxUses')" :value="shortAuthorizationForm.maxUses" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'maxUses')" :min="0" :max="1000000" :precision="0" />
            <p class="hint">0 表示不限次数。{{ shortAuthorizationForm.durationMode === 'windows' ? '所有时段共用此次数，不会随时段重置。' : '' }}服务端成功激活会话时计 1 次；签发、兑换票据和下载不计次。计次不代表客户端已启动。</p>
          </a-form-item>
          <a-form-item v-else label="剩余可用次数" :html-for="fieldId('remainingUses')">
            <a-space wrap>
              <a-input-number :id="fieldId('remainingUses')" data-script-remaining-uses :value="shortAuthorizationForm.unlimited ? null : shortAuthorizationForm.remainingUses"
                :disabled="authorizationBusy || isScriptRunConsumed(shortAuthorizationRecord) || shortAuthorizationForm.unlimited"
                :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'remainingUses')" :min="0" :max="1000000" :precision="0" placeholder="不限" />
              <a-switch :id="fieldId('unlimitedUses')" data-script-unlimited-uses :checked="shortAuthorizationForm.unlimited"
                :onUpdate:checked="pageEntry.bind(setShortAuthorizationField, 'unlimited')" />
              <label :for="fieldId('unlimitedUses')">不限次数</label>
            </a-space>
            <p class="hint">0 表示已用完，填 3 表示还能用 3 次。{{ shortAuthorizationForm.durationMode === 'windows' ? '所有时段共用剩余次数。' : '' }}服务端成功激活会话时计 1 次，签发、兑换票据和下载不计次。计次不代表客户端已启动。</p>
          </a-form-item>
          </template>
          <p v-if="authorizationError" class="form-error" role="alert">{{ authorizationError }}</p>
        </a-form>
        <div v-if="selectedAuthorization" class="short-authorization-result">
          <a-tag :color="selectedAuthorization.status === 'active' ? 'green' : 'default'">{{ shortAuthorizationStatus(selectedAuthorization.status) }}</a-tag>
          <p class="hint">{{ authorizationUsesText(selectedAuthorization, shortAuthorizationMode === 'short') }}<template v-if="selectedAuthorization.windows?.length"> · 已设置 {{ selectedAuthorization.windows.length }} 个时段，共用次数</template><template v-else-if="selectedAuthorization.startsAt"> · 生效于 {{ formatDateTime(selectedAuthorization.startsAt) }}</template><template v-if="selectedAuthorization.expiresAt"> · 有效至 {{ formatDateTime(selectedAuthorization.expiresAt) }}</template><template v-else> · 永久有效</template></p>
          <ScriptCommandVariants v-if="!replacingShort && hasAnyScriptCommand(selectedCommandSet)"
            modal :admin="isAdmin" :kind="selectedCommandKind" :script-name="shortAuthorizationRecord.name"
            :commands="selectedCommandSet" :busy="authorizationBusy"
            :onCopyCommand="pageEntry.bind(copyCommand, shortAuthorizationRecord, selectedCommandKind)" />
        </div>
        <a-space wrap class="short-authorization-actions">
          <a-button :disabled="authorizationBusy" :onClick="pageEntry.bind(closeShortAuthorization)">关闭</a-button>
          <a-button v-if="!replacingShort && ['active', 'scheduled', 'paused'].includes(selectedAuthorization?.status)" danger :disabled="isScriptRunConsumed(shortAuthorizationRecord)" :loading="shortAuthorizationBusy" :onClick="pageEntry.bind(saveShortAuthorization, false)">撤销授权</a-button>
          <template v-if="replacingShort">
            <a-button :disabled="!selectedAuthorizationFormat || isScriptRunConsumed(shortAuthorizationRecord)" :loading="replacingLink" :onClick="pageEntry.bind(replaceLink, shortAuthorizationRecord, 'short')">随机重新生成</a-button>
            <a-button type="primary" :disabled="!authorizationAddress || authorizationAddress === selectedAuthorization?.address || !!authorizationReservedError || isScriptRunConsumed(shortAuthorizationRecord)" :loading="replacingLink" :onClick="pageEntry.bind(replaceLink, shortAuthorizationRecord, 'short', true)">更换为填写的地址</a-button>
          </template>
          <a-button v-else type="primary" :disabled="isScriptRunConsumed(shortAuthorizationRecord)" :loading="shortAuthorizationBusy" :onClick="pageEntry.bind(saveShortAuthorization, true)">{{ sameShortAddress || ['active', 'scheduled', 'paused'].includes(selectedAuthorization?.status) ? '更新授权' : shortAuthorizationMode === 'short' ? '生成短命令' : '启用授权' }}</a-button>
        </a-space>
      </div>
    </a-modal>
    <ScriptActivationPurchases v-if="purchasesOpen" :key="principal()" :can-use="canAct" :renewing="form.renewing" @close="purchasesOpen = false" @use="usePurchasedCode" />
    <FirmwareUpdateModal
      :open="firmwareModalOpen && canUse()"
      :scripts="firmwareScripts"
      :is-admin="isAdministrator"
      :page="listPage"
      :has-next="listHasNext"
      :list-busy="loading"
      :onChangePage="pageEntry.bind(turnScriptPage)"
      @close="closeFirmwareUpdate"
    />
    <a-modal v-if="activeCloseConfirmation" :open="true" title="客户端正在运行，仍要关闭脚本？" ok-text="确认关闭" cancel-text="取消" :ok-button-props="{ danger: true }" :mask-closable="false" :onOk="pageEntry.bind(confirmActiveScriptClose)" :onCancel="pageEntry.bind(cancelActiveScriptClose)" :wrap-props="{ 'aria-modal': true }">
      <p>立即吊销令牌并通知客户端退出，等已受理请求结清后返还余额。</p>
    </a-modal>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useId, watch } from 'vue'
import { onBeforeRouteLeave, useRoute } from 'vue-router'
import { Collapse as ACollapse, CollapsePanel as ACollapsePanel, message } from 'ant-design-vue'
import { UploadOutlined } from '@ant-design/icons-vue'
import { getCurrentUserLogoutEpoch, getStoredCurrentUser, isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { useUnsavedDraft } from '@/utils/useUnsavedDraft'
import { isWebAgreementRelease } from '@/api/WebAgreementApi'
import { replaceScriptLink, getScriptCreationAgreement, createScript, deleteScript, destroyScriptClients, destroyAllScriptClients, getCurrentUser, getScripts, getScriptsSummary, getScriptInteractionDefaults, updateScriptInteractionDefaults, getScriptDomainFormats, getScriptDomainSettings, getScriptVersions, deleteScriptUploadRecord, clearScriptUploadHistory, updateScript, updateScriptDomainSettings, uploadScriptVersion, getScriptEscrowPolicy, updateScriptEscrowPolicy, getScriptActivationCodePrice, updateScriptActivationCodePrice, purchaseScriptActivationCode, redeemScriptActivationCode, configureScriptShortAuthorization, configureScriptLauncherAuthorization } from '@/api/TikuComponentApi'
import { isRedeemableScriptCode, isScriptGrantUsable, isScriptRunConsumed, isLocalHTTPLauncherRecord, buildScriptBillingText, buildScriptCommand, getScriptCommandSet, getScriptShortCommandSet, hasAnyScriptCommand, SCRIPT_COMMAND_FORMATS, DEFAULT_SCRIPT_COMMAND_FORMAT, buildScriptListParams, normalizeScriptRecord } from '@/utils/scriptManagementHelpers.mjs'
import { CONSOLE_LIST_PAGE_SIZE, readConsoleListPage } from '@/utils/consoleListPage.mjs'
import { collectScriptRevokeNotices, filterDismissedScriptNotices, scriptNoticeAlertType, scriptNoticeIdentity } from '@/utils/scriptRevokeNotice.mjs'
import { shouldShowSkipBindingButton, buildCreateScriptPayload, buildSkipBindingConfirmText } from '@/utils/scriptSkipBinding.mjs'
import { normalizeScriptServerAddress, parseScriptDomainFormat, buildScriptDomainFromFormat, splitScriptDomainForFormat, isBuiltinScriptHostReserved } from '@/utils/scriptDomainFormats.mjs'
import { validateScriptAuthorizationWindows } from '@/utils/scriptAuthorizationWindows.mjs'
import { describeScriptAdminAction, describeScriptUploadGate, validateScriptUploadFile } from '@/utils/scriptUploadGate.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'
import ScriptActivationPurchases from './ScriptActivationPurchases.vue'
import ScriptCommandVariants from './ScriptCommandVariants.vue'
import OrdinaryNativePreset from './OrdinaryNativePreset.vue'
import ScriptShortcutInput from './ScriptShortcutInput.vue'
import FirmwareUpdateModal from './FirmwareUpdateModal.vue'
import AuxDeviceManagementPanel from './AuxDeviceManagementPanel.vue'
import ConsolePageControls from '@/components/ConsolePageControls.vue'
import ConsolePageTabs from '@/components/ConsolePageTabs.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import { useQuerySyncedTab } from '@/composables/useQuerySyncedTab.mjs'
import { SCRIPT_PARAMETERS_SCHEMA, buildScriptDebugParameters, buildScriptInteractionParameters, isManualAnswerCount, scriptInteractionFromParameters, validateScriptInteraction } from '@/utils/scriptInteraction.mjs'
import { scriptPurchaseIntent, clearScriptPurchaseIntent } from '@/utils/scriptPurchaseIntent.mjs'

defineOptions({ name: 'ScriptManagement' })

const route = useRoute()
const { activeTab: adminTab, setActiveTab: setAdminTab } = useQuerySyncedTab({
  validTabs: ['scripts', 'devices', 'client', 'domains', 'billing'],
  defaultTab: 'scripts',
})
const adminTabs = [
  { key: 'scripts', label: '脚本列表' },
  { key: 'devices', label: '辅助设备与固件' },
  { key: 'client', label: '客户端与默认交互' },
  { key: 'domains', label: '域名与授权策略' },
  { key: 'billing', label: '计费政策' },
]

// ── 为什么不能用 route.path === mountedPath 做授权判据（2026-11-14 实测缺陷）──────
//
// 本页被 **两条路由共用同一个组件**：
//     scripts        (meta.viewMode='self')  → 普通用户菜单「我的脚本」
//     script-admin   (meta.viewMode='admin') → 管理员菜单「脚本管理」
// 两条路由指向同一个 component，所以 Vue 在两者之间切换时**复用同一个实例、不会重跑 setup**
// （实测 uid 不变：3 → 3）。于是 setup 期间固化的 `mountedPath` 永远停在挂载时那条路径上，
// 换到另一条后 `route.path === mountedPath` 恒为 false ⇒ canUse() 恒 false ⇒ 顶部出现
// 「当前身份无法管理脚本，请重新登录。」并且所有操作被静默拦掉。用户看到的是"权限没了"，
// 实际是判据把自己判成了外人。
//
// 正确判据是「**当前路由是否仍是本页自己的路由之一**」，而不是「路径有没有变」：
// 路径相等只能表达"还停在同一处"，而本页合法地拥有两个地址。用 route.name 白名单表达
// 「属于本页」既覆盖两条路由，又不会因为换 URL 而误判；路由改名时这里会跟着名字一起改，
// 不会像 mountedPath 那样悄悄失效。
//
// 若同一个组件被复制出第三条路由，必须把它的 name 也加进这个集合 —— 否则那条路由会
// 重新踩同一个坑。sidebarSectionSource 那类"拆路由引入的坑"都源于此：拆路由时只想着
// 侧边栏能单独选中，忘了组件内任何"挂载时快照"都会变成一次性快照。
const OWN_ROUTE_NAMES = Object.freeze(['scripts', 'script-admin'])

// 用 route.name 判「是否仍属本页」。route.name 为空（未命名路由/初次解析中）时
// 退回 matched 比对：当前匹配链里是否还挂着本页组件的路由记录。
const stillOwnRoute = () => {
  const name = String(route?.name || '')
  if (name) return OWN_ROUTE_NAMES.includes(name)
  const matched = route?.matched || []
  return matched.some(record => OWN_ROUTE_NAMES.includes(String(record?.name || '')))
}
const { currentUser } = useCurrentUserDisplay()
const fieldPrefix = 'script-' + useId(), fieldId = field => fieldPrefix + '-' + field
const pageSurface = ref(null), modalSurface = ref(null), frameKey = ref(0), editorKey = ref(0), draining = ref(false)
const deleting = ref(false), listReady = ref(false), readError = ref('')
// 远程自毁：单脚本按钮与一键销毁共用一个忙碌位 —— 它们都会改写会话状态，
// 并发触发只会让回执计数互相污染。
const destroying = ref(false)
const activeCloseConfirmation = shallowRef(null)
const firmwareModalOpen = ref(false)
const shortAuthorizationRecord = ref(null), shortAuthorizationBusy = ref(false), shortAuthorizationSurface = ref(null)
const replacingLink = ref(false)
const authorizationBusy = computed(() => replacingLink.value || shortAuthorizationBusy.value)
const shortAuthorizationMode = ref('short')
const replaceActiveShort = ref(false)
const replacingShort = computed(() => shortAuthorizationMode.value === 'short'
  && (replaceActiveShort.value || shortAuthorizationRecord.value?.shortAuthorization?.status === 'replacement_required'))
const selectedAuthorization = computed(() => shortAuthorizationRecord.value?.[shortAuthorizationMode.value === 'full' ? 'launcherAuthorization' : 'shortAuthorization'])
const replacingShortNoRemainingUses = computed(() => replacingShort.value
  && !isScriptRunConsumed(shortAuthorizationRecord.value)
  && shortAuthorizationNoRemainingUses(selectedAuthorization.value))
let authorizationWindowKey = 0
const emptyAuthorizationWindow = () => ({ key: ++authorizationWindowKey, startsAt: '', expiresAt: '' })
const emptyAuthorizationForm = () => ({ address: '', domainFormat: '', slot: '', durationMode: 'limited', durationMinutes: 5, startMode: 'immediate', startsAt: '', maxUses: 0, remainingUses: 1, unlimited: false, windows: [emptyAuthorizationWindow()] })
const shortAuthorizationForm = reactive(emptyAuthorizationForm())
const authorizationError = ref('')
const DEFAULT_RESERVED_SHORT_PREFIXES = Object.freeze(['api', 'adapter-service', 'sqp', 'health', 'healthz', 'readyz', 'metrics', 'assets', 'static', 'dist', 'css', 'js', 'img', 'fonts', 'adapter', 'firmware', 'downloads', 'favicon.ico', 'index.html', 'theme-init.js'])
const reservedShortPrefixes = ref([...DEFAULT_RESERVED_SHORT_PREFIXES])
const authorizationAddress = computed(() => {
  if (selectedAuthorizationFormat.value) return normalizeShortAuthorizationAddress(buildScriptDomainFromFormat(selectedAuthorizationFormat.value, shortAuthorizationForm.slot))
  return ''
})
const shortScheduleEdited = ref(false)
let shortBasis
const shortAuthorizationRetired = computed(() => shortAuthorizationMode.value === 'short' && selectedAuthorization.value?.status === 'disabled')
const sameShortAddress = computed(() => shortAuthorizationMode.value === 'short' && !shortAuthorizationRetired.value
  && Boolean(authorizationAddress.value)
  && authorizationAddress.value === normalizeShortAuthorizationAddress(selectedAuthorization.value?.address))
const preserveShortSchedule = computed(() => sameShortAddress.value && !shortScheduleEdited.value
  && !['disabled', 'expired'].includes(selectedAuthorization.value?.status))
const allowFullNeverExpire = ref(true), allowShortNeverExpire = ref(false)
const savedExpiryPolicy = ref('true:false')
const authorizationAllowsForever = computed(() => shortAuthorizationMode.value === 'full' ? allowFullNeverExpire.value : allowShortNeverExpire.value)
const isLegacyPermanentGrant = computed(() => {
  const grant = selectedAuthorization.value
  if (!grant || authorizationAllowsForever.value) return false
  if (['disabled', 'replacement_required', 'expired'].includes(grant.status)) return false
  return !grant.expiresAt && !grant.windows?.length
})
const selectedCommandKind = computed(() => shortAuthorizationMode.value === 'full' ? 'long' : 'short')
const selectedCommandSet = computed(() => commandSetFor(shortAuthorizationRecord.value, selectedCommandKind.value))
let alive = true, mounted = false, epoch = 0, readTicket = 0, domainRevision = 0, retry = null
let closingPollTimer, formatReadTicket = 0
const principal = () => {
  const user = currentUser.value, id = Number(user?.id)
  return Number.isSafeInteger(id) && id > 0 && !['disabled', '0'].includes(String(user?.status ?? 'enabled'))
    ? JSON.stringify([id, String(user.role || '').trim().toLowerCase(), user.status ?? '']) : ''
}
let observedPrincipal = principal(), observedLogout = getCurrentUserLogoutEpoch(), authorizedLogout = observedLogout
const canUse = () => alive && stillOwnRoute() && authorizedLogout === getCurrentUserLogoutEpoch() && Boolean(principal())
const canAct = () => canUse() && !draining.value
function captureOwner() {
  const ticket = epoch, identity = principal(), logout = getCurrentUserLogoutEpoch()
  return () => {
    getStoredCurrentUser()
    return canAct() && epoch === ticket && identity === principal() && logout === getCurrentUserLogoutEpoch()
  }
}
function makeEntry(extra = () => true) {
  const owns = captureOwner(), frame = frameKey.value
  const isCurrent = () => owns() && frame === frameKey.value && extra()
  return {
    isCurrent,
    guardNative(event) { if (!isCurrent()) { event.preventDefault(); event.stopImmediatePropagation() } },
    bind: (fn, ...args) => (...events) => isCurrent() ? fn(...args, ...events) : undefined,
  }
}
const pageEntry = computed(() => { frameKey.value; return makeEntry() })
const editorEntry = shallowRef(makeEntry(() => false))
function hidePrivate(element) {
  if (!(element instanceof HTMLElement)) return
  element.style.visibility = 'hidden'; element.setAttribute('aria-hidden', 'true')
  if (element.contains(document.activeElement)) document.activeElement.blur?.()
  element.querySelectorAll('input,textarea').forEach(node => { node.value = ''; node.defaultValue = ''; node.removeAttribute('value') })
  const texts = document.createTreeWalker(element, 4)
  while (texts.nextNode()) texts.currentNode.nodeValue = ''
}
// 视图模式由**入口**决定，不是只由角色决定（2026-11-14 用户实测报出的同类缺陷）。
//
// 管理员侧边栏同时有「我的脚本」（普通用户可见区）与「脚本管理」（仅管理员可见区）。
// 原来只判角色 ⇒ 管理员点「我的脚本」看到的仍是管理视图（含上传 EXE、计费政策），
// 而「脚本管理」那个入口因共用同一 name 也无法被单独选中。
//
// 现在：`scripts` → meta.viewMode='self'，`script-admin` → 'admin'。
// 权限边界不在前端 —— `script-admin` 已登记进 router 的 ADMIN_ONLY_ROUTE_NAMES，
// 服务端仍按角色校验上传与计费政策写入。
const routeViewMode = computed(() => {
  const meta = route?.meta || {}
  return typeof meta.viewMode === 'string' ? meta.viewMode : ''
})
// The route selects a view; it cannot grant administrator privileges during a role change.
const isAdministrator = computed(() => isAdminUser(currentUser.value))
const isAdmin = computed(() => routeViewMode.value !== 'self' && isAdministrator.value)
const rows = ref([])
const listPage = ref(1)
const listHasNext = ref(false)
let listAbort
const firmwareScripts = computed(() => rows.value.map(record => ({
  id: record.id,
  name: record.name,
  longCommands: commandSetFor(record, 'long'),
  longGrant: record.launcherAuthorization || null,
  shortCommands: commandSetFor(record, 'short'),
  shortGrant: record.shortAuthorization || null,
})).filter(record => hasAnyScriptCommand(record.longCommands) || hasAnyScriptCommand(record.shortCommands)))
function settlementHint(record) {
  if (record.escrowNeedsReconciliation) {
    switch (record.escrowSettlementState) {
      case 'unknown': return '尚无法确认请求的实际费用，冻结金待人工核对。'
      case 'rejected': return '计费未通过额度或账号校验，冻结金待人工核对。'
      case 'conflict': return '结算凭据缺失或不一致，冻结金待人工核对。'
      default: return '历史结算记录不完整，剩余冻结金待人工核对。'
    }
  }
  return record.escrowSettlementState === 'retry'
    ? '系统正在自动重试结算，请勿重复提交。'
    : '正在等待已受理的请求完成结算。'
}
const hasClosingScripts = computed(() => rows.value.some(row => isEscrowClosing(row) && !row.escrowNeedsReconciliation))
// 通知区数据（2026-11-17）。从 rows 派生而不是独立请求：
//   1. 撤销状态本来就随列表一起返回（后端 revokeNotice 字段），再查一次会不一致；
//   2. rows 刷新时通知自动跟着更新，不需要额外维护失效逻辑。
// warning 排在 info 前的排序由 collectScriptRevokeNotices 负责（见其单测）。
const SCRIPT_NOTICE_DISMISSED_KEY = 'dsh.scriptManagement.dismissedRevokeNotices.v1'
function readDismissedNoticeKeys() {
  try {
    const parsed = JSON.parse(window.localStorage.getItem(SCRIPT_NOTICE_DISMISSED_KEY) || '[]')
    return Array.isArray(parsed) ? parsed.filter(key => typeof key === 'string').slice(-200) : []
  } catch {
    return []
  }
}
const dismissedNoticeKeys = reactive(new Set(readDismissedNoticeKeys()))
function persistDismissedNoticeKeys() {
  try {
    window.localStorage.setItem(SCRIPT_NOTICE_DISMISSED_KEY, JSON.stringify([...dismissedNoticeKeys].slice(-200)))
  } catch {
    // 存储不可用时仍保留本次页面内的关闭效果。
  }
}
function dismissRevokeNotice(notice) {
  const key = scriptNoticeIdentity(notice)
  if (!key) return
  dismissedNoticeKeys.add(key)
  persistDismissedNoticeKeys()
}
const revokeNotices = computed(() => filterDismissedScriptNotices(
  collectScriptRevokeNotices(rows.value),
  dismissedNoticeKeys,
))
const loading = ref(false)
const uploading = ref(false)
const uploadVersion = ref('')
const uploadError = ref('')
const uploadHistoryBusy = ref(false)
const removedUploadIds = reactive(new Set())
const versions = ref([])
const versionReadState = ref('loading')
let versionReadTicket = 0
const saving = ref(false)
const saveError = ref('')
const modalOpen = ref(false)
const editing = ref(false)
// 「跳过手机号/微信绑定校验」按钮的勾选状态（2026-11-17 用户需求）。
//
// 新建与明确续用需要校验绑定，普通编辑不触发。
// 默认 false —— 忘记初始化时必须保持门槛生效，不能因为「没读到」而放行。
const skipBindingCheck = ref(false)
// 按钮可见性：仅管理员。
//
// ⚠️ 这里必须用 `isAdminUser(currentUser.value)`（角色），**不能**用上面的
// `isAdmin` computed —— 后者按**视图模式**判断：管理员切到「我的脚本」
// （routeViewMode==='self'）时它返回 false，而那个场景恰恰是本按钮要服务的
// （用户在「我的脚本」里创建自己的脚本时被绑定门槛拦住）。
// 用错会表现为「按钮在别的视图里有、在自己要用的视图里消失」。
const showSkipBindingButton = computed(() => shouldShowSkipBindingButton({ isAdmin: isAdminUser(currentUser.value) }))
const summary = reactive({ total: null, enabled: null, reserved: null, escrowBalance: null })
const summaryError = ref(false)
let summaryTicket = 0
let summaryAbort
const serverAddress = ref(''), savedServerAddress = ref('')
const normalizedServerAddress = computed(() => normalizeScriptServerAddress(serverAddress.value))
const serverAddressError = computed(() => {
  if (normalizedServerAddress.value === null) return '请填写域名或 IP，可带端口，不含路径、凭据、通配符或查询参数。公网地址须使用 HTTPS。'
  if (!normalizedServerAddress.value && savedServerAddress.value) return '已设置的长地址服务器地址不能为空。'
  return ''
})
const domainText = ref('')
const reservedSiteHosts = ref([])
const fallbackAllowed = ref(false)
const deniedDomainText = ref('')
const domainReady = ref(false)
const domainLoading = ref(false)
const domainSaving = ref(false)
const domainFormatsFailed = ref(false)
const domainFormatsLoading = ref(false)
// 诉求 ④：`domainAllowWildcard` 已删除（泛域名可用性由列表内容表达）。
const domainError = ref('')
// 保存按钮的 dirty 判据：只有内容真的变了才允许保存，避免「点了一下但什么都没改」的无效往返。
const domainSavedText = ref('')
const deniedDomainSavedText = ref('')
const domainDirty = computed(() => normalizedServerAddress.value !== savedServerAddress.value
  || domainText.value.trim() !== domainSavedText.value.trim()
  || deniedDomainText.value.trim() !== deniedDomainSavedText.value.trim()
  || savedExpiryPolicy.value !== `${allowFullNeverExpire.value}:${allowShortNeverExpire.value}`)
const canSaveDomainSettings = computed(() => domainReady.value && !domainSaving.value && domainDirty.value && !serverAddressError.value)
// Only short addresses use the administrator's templates.
const domainFormats = ref([])
const scriptAdminAction = describeScriptAdminAction()
const escrowPolicy = ref(null), activationPrice = ref(null), policyError = ref(''), billingLoading = ref(false)
const policyForm = reactive({ target: '', minimum: '', multiplier: '' }), priceForm = ref('')
const savingPolicy = ref(false), savingPrice = ref(false)
let billingReadTicket = 0, policyRevision = 0, priceRevision = 0
const activationCode = ref(''), purchasedCode = ref(false), purchaseUncertain = ref(false)
const activationFrozenUntil = ref(null), purchasesOpen = ref(false)
const purchasingCode = ref(false), redeemingCode = ref(false)
const activationBusy = computed(() => purchasingCode.value || redeemingCode.value)
const uploadGate = computed(() => describeScriptUploadGate({ uploading: uploading.value }))
// 版本接口按发布记录 ID 倒序返回；旧协议版本不计入托管 EXE 的历史。
const nativeVersions = computed(() => versions.value.filter((item) => item.nativeLeaseProtocol === true))
const currentNativeVersion = computed(() => nativeVersions.value.find((item) => item.isCurrent === true))
const visibleUploads = computed(() => nativeVersions.value.filter(item => item.uploadHistoryHidden !== true && !removedUploadIds.has(item.id)))
const previousNativeVersions = computed(() => visibleUploads.value.filter((item) => item.isCurrent === false).slice(0, 2))
const uploadRecordColumns = [
  { title: '版本号', dataIndex: 'version', width: 130 },
  { title: '上传时间', dataIndex: 'uploadedAt', width: 170 },
  { title: '上传用户', dataIndex: 'uploader', width: 180 },
  { title: '操作', key: 'operation', width: 72 },
]
const uploadRecordRows = computed(() => visibleUploads.value.map(release => ({
  id: release.id,
  version: release.version || '未填写',
  uploadedAt: formatDateTime(release.createdAt),
  uploader: formatAdminUserIdentity(release.uploaderUsername, release.createdBy),
})))
// 诉求 ⑤：用户可选的格式来自管理员配置，且只保留能解析的新语法条目。
const domainFormatOptions = computed(() => domainFormats.value.filter(Boolean))
const authorizationDomainFormats = computed(() => domainFormatOptions.value.length ? domainFormatOptions.value : !fallbackAllowed.value ? [] : [{ raw: `${window.location.host}/*`, host: window.location.host, kind: 'path', slot: 'suffix' }])
const selectedAuthorizationFormat = computed(() => authorizationDomainFormats.value.find(format => format.raw === shortAuthorizationForm.domainFormat))
const authorizationFormatChoices = computed(() => [

  ...authorizationDomainFormats.value.map(format => ({ value: format.raw, label: `${format.kind === 'wildcard' ? '子域名' : '路径'} · ${format.raw}` })),
])
const authorizationReservedError = computed(() => {
  if (shortAuthorizationMode.value !== 'short') return ''
  if (!authorizationDomainFormats.value.length) return '暂无可用短地址域名，请联系管理员。'
  if (authorizationAddress.value && reservedSiteHosts.value.includes(new URL(authorizationAddress.value).hostname.toLowerCase().replace(/\.$/, ''))) return '该 Host 已保留给站点，请更换短地址域名。'
  if (isBuiltinScriptHostReserved(authorizationAddress.value)) {
    return 'localhost、回环地址和未指定地址不能分配给脚本，但仍可用于访问 WebUI/API。请更换为可公开访问的域名。'
  }
  let path = ''
  if (selectedAuthorizationFormat.value?.kind === 'path') path = shortAuthorizationForm.slot
  const prefix = String(path || '').trim().replace(/^\/+/, '').split('/')[0].toLowerCase()
  return prefix && reservedShortPrefixes.value.includes(prefix) ? `路径首段“${prefix}”为系统保留路径，请更换后再保存。` : ''
})
let purchaseIntentKey = '', purchaseIntentQuote = ''
const emptyForm = () => ({ id: undefined, name: '', enabled: true, parameterSnapshot: {}, interactionChanged: false, manualAnswerCountEdited: false, debugMode: false, ...scriptInteractionFromParameters(), billingMode: 'escrow', entitlementId: undefined, renewing: false, confirmReuse: false, autoTopUp: false, runDurationMinutes: 150, notifyOnDenied: false })
const form = reactive(emptyForm())
const editingRecord = shallowRef(null)
const renewalCandidate = computed(() => editing.value && editingRecord.value && isOwnScript(editingRecord.value)
  && isScriptRunConsumed(editingRecord.value) && editingRecord.value.agreementSigned !== false)
const canRenew = computed(() => renewalCandidate.value && editingRecord.value.shortRemainingSupported === true && Boolean(editingRecord.value.linkRevision))
const activationSelected = computed(() => form.billingMode === 'activation_code' && (!canRenew.value || form.renewing))
const canRedeem = computed(() => activationSelected.value && (!editing.value || (canRenew.value && form.renewing)))
const canRequestSkipBinding = computed(() => showSkipBindingButton.value && (!editing.value || (form.renewing && !isAdmin.value)))
const canBuyActivationCode = computed(() => modalOpen.value && canRedeem.value
  && !saving.value && !activationBusy.value && !purchasedCode.value && !form.entitlementId
  && (purchaseUncertain.value || activationPrice.value?.enabled === true))
watch(escrowPolicy, () => {
  if (form.renewing && form.billingMode === 'escrow') form.confirmReuse = false
})
const initialInteractionState = ref('')
const adminInteraction = ref(scriptInteractionFromParameters())
const adminInteractionSaved = shallowRef(null)
const adminInteractionBusy = ref(false)
const adminInteractionError = ref('')
const baseInteractionFields = ['answerMode', 'answerKey', 'exitKey', 'panelMode', 'panelKey']
const panelShortcutHint = '录制组合键时先按修饰键，再按主键。按一次切换面板显示/隐藏，长按紧急隐藏。'
const interactionFields = [...baseInteractionFields, 'manualAnswerCount', 'deepThinking']
const adminInteractionDirty = computed(() => adminInteractionSaved.value &&
  interactionFields.some(name => adminInteraction.value[name] !== adminInteractionSaved.value[name]))
const interactionDirty = computed(() => !editing.value || form.interactionChanged)
const debugModeChanged = computed(() => isAdministrator.value && form.debugMode !== (form.parameterSnapshot?.['script.ui.debugMode'] === true))
const managedInteraction = computed(() => interactionDirty.value || debugModeChanged.value)
const parameters = computed(() => {
  const snapshot = interactionDirty.value && form.answerMode
    ? buildScriptInteractionParameters(form.parameterSnapshot, form, {
        preserveLegacyManualAnswerCount: Boolean(editing.value) && !form.manualAnswerCountEdited,
      }) : form.parameterSnapshot
  return isAdministrator.value ? buildScriptDebugParameters(snapshot, form.debugMode) : snapshot
})
const draft = useUnsavedDraft(form, { focusTriggerAfterClose: false })
const scopeDescription = computed(() => isAdmin.value ? '当前显示全部用户的脚本；删除和编辑仍由服务端校验权限。' : '当前只显示自己的脚本。')
// Keep a complete address and its actions visible when this column is
// scrolled into view, even with a narrow viewport or a docked sidebar.
const scriptTableShell = shallowRef(null)
const commandColumnWidth = ref(430)
watch(scriptTableShell, (shell, _, onCleanup) => {
  if (!shell || typeof ResizeObserver === 'undefined') return
  const observer = new ResizeObserver(([entry]) => {
    if (scriptTableShell.value !== shell || !entry?.contentRect.width) return
    commandColumnWidth.value = Math.min(430, Math.max(180, Math.floor(entry.contentRect.width) - 2))
  })
  observer.observe(shell.$el)
  onCleanup(() => observer.disconnect())
}, { flush: 'post' })
// Personal scripts use the whole row for the two platforms. The administrator
// keeps separate columns for comparing records across different owners.
const columns = computed(() => isAdmin.value ? [
  { title: '脚本', key: 'name', dataIndex: 'name', width: 220 },
  { title: '用户', key: 'owner', dataIndex: 'ownerName', width: 150 },
  { title: '地址、命令与授权', key: 'command', dataIndex: 'command', width: commandColumnWidth.value },
  { title: '预置参数', key: 'preset', dataIndex: 'preset', width: 100 },
  { title: '答题计费', key: 'billing', dataIndex: 'billing', width: 180 },
  { title: '更新时间', key: 'updatedAt', dataIndex: 'updatedAt', width: 150 },
  // 宽度 200 是给三个按钮（编辑 / 销毁客户端 / 删除）留位：130 会让最长的
  // 「销毁客户端」折行，操作列在窄屏下更易错点。
  { title: '操作', key: 'operation', dataIndex: 'operation', width: 200 },
] : [{ title: '脚本指令', key: 'command' }])
const tableScrollX = computed(() => sumTableColumnWidths(columns.value))

function resetForm(record) {
  const fields = emptyForm()
  if (record) {
    const normalized = normalizeScriptRecord(record)
    for (const name of Object.keys(fields)) {
      if (!['renewing', 'confirmReuse', 'entitlementId'].includes(name) && Object.hasOwn(normalized, name)) fields[name] = normalized[name]
    }
    fields.billingMode = ['escrow', 'activation_code'].includes(normalized.billingMode) ? normalized.billingMode : 'legacy'
    Object.assign(fields, scriptInteractionFromParameters(fields.parameterSnapshot, {
      defaultManualAnswerCount: fields.billingMode === 'legacy' ? 4 : 1,
    }))
    fields.debugMode = fields.parameterSnapshot?.['script.ui.debugMode'] === true
    if (!fields.runDurationMinutes) fields.runDurationMinutes = 150
  }
  Object.assign(form, fields)
  draft.savedConfigSnapshot.value = draft.currentConfigSnapshot.value
}

function isInteractionFieldValue(name, value) {
  if (name === 'answerMode') return ['auto', 'manual'].includes(value)
  if (name === 'panelMode') return ['always', 'hold', 'never'].includes(value)
  if (name === 'deepThinking') return typeof value === 'boolean'
  if (name === 'manualAnswerCount') return value === null || typeof value === 'number'
  return ['answerKey', 'exitKey', 'panelKey'].includes(name) && typeof value === 'string'
}

function setInteractionField(name, value) {
  if (!editorEntry.value.isCurrent() || saving.value || initialInteractionState.value === 'loading' ||
      !isInteractionFieldValue(name, value)) return
  if (name === 'answerMode') initialInteractionState.value = ''
  if (name === 'manualAnswerCount' && value !== form.manualAnswerCount) form.manualAnswerCountEdited = true
  form[name] = value
  form.interactionChanged = true
}

function setDebugMode(value) {
  if (!isAdministrator.value || !editorEntry.value.isCurrent() || saving.value) return
  form.debugMode = value === true
}

function responseInteractionDefaults(response) {
  const data = response?.data
  if (response?.status !== 200 || !isInteractionFieldValue('answerMode', data?.answerMode)) return null
  const fallback = scriptInteractionFromParameters()
  // Both older response formats lack the new defaults; keep the existing 1 / on behavior.
  if (Object.keys(data).length === 1) return { ...fallback, answerMode: data.answerMode }
  if (!baseInteractionFields.every(name => isInteractionFieldValue(name, data[name]))) return null
  const hasCount = Object.hasOwn(data, 'manualAnswerCount')
  const hasDeepThinking = Object.hasOwn(data, 'deepThinking')
  if (hasCount !== hasDeepThinking ||
      (hasCount && (!isManualAnswerCount(data.manualAnswerCount) || typeof data.deepThinking !== 'boolean'))) return null
  return Object.fromEntries(interactionFields.map(name => [name, Object.hasOwn(data, name) ? data[name] : fallback[name]]))
}

async function loadInitialInteraction() {
  const owns = editorEntry.value.isCurrent
  if (!owns() || editing.value || form.interactionChanged || initialInteractionState.value === 'loading') return
  initialInteractionState.value = 'loading'
  let defaults = null
  try {
    defaults = responseInteractionDefaults(await getScriptInteractionDefaults())
  } catch {
    // A failed read leaves the settings editable, with an explicit retry in the form.
  }
  if (!owns()) return
  if (defaults) {
    // Presets are not user edits; keep unrelated edits made while the request was in flight.
    const saved = JSON.parse(draft.savedConfigSnapshot.value)
    Object.assign(form, defaults)
    draft.savedConfigSnapshot.value = JSON.stringify({ ...saved, ...defaults })
  }
  initialInteractionState.value = defaults ? '' : 'error'
}

function setAdminInteractionField(name, value) {
  if (!isAdmin.value || !adminInteractionSaved.value || adminInteractionBusy.value || !isInteractionFieldValue(name, value)) return
  if (name === 'answerMode' && value === 'auto' && !isManualAnswerCount(adminInteraction.value.manualAnswerCount)) {
    adminInteraction.value.manualAnswerCount = adminInteractionSaved.value.manualAnswerCount
  }
  adminInteraction.value[name] = value
  adminInteractionError.value = ''
}

async function transferAdminInteraction(write) {
  if (!canAct() || !isAdmin.value || adminInteractionBusy.value || (write && !adminInteractionDirty.value)) return
  const payload = write
    ? Object.fromEntries(interactionFields.map(name => [name, adminInteraction.value[name]]))
    : null
  if (write) {
    adminInteractionError.value = isManualAnswerCount(payload.manualAnswerCount)
      ? validateScriptInteraction(payload) : '默认一次答几题必须填写正整数。'
    if (adminInteractionError.value) return
  }
  const owns = captureOwner()
  adminInteractionBusy.value = true
  adminInteractionError.value = ''
  try {
    const response = write ? await updateScriptInteractionDefaults(payload) : await getScriptInteractionDefaults()
    if (!owns()) return
    const defaults = responseInteractionDefaults(response)
    if (!defaults || (write && interactionFields.some(name => defaults[name] !== payload[name]))) {
      throw new Error('defaults not confirmed')
    }
    adminInteraction.value = { ...defaults }
    adminInteractionSaved.value = defaults
    if (write) message.success('新建脚本默认交互设置已保存')
  } catch {
    if (owns()) adminInteractionError.value = write ? '保存未确认，请重试。' : '无法读取默认交互设置。'
  } finally {
    if (owns()) adminInteractionBusy.value = false
  }
}
function loadAdminInteraction() { return transferAdminInteraction(false) }
function saveAdminInteraction() { return transferAdminInteraction(true) }
function resetAdminInteractionFallback() {
  if (!canAct() || !isAdmin.value || adminInteractionBusy.value) return
  adminInteraction.value = scriptInteractionFromParameters()
  adminInteractionSaved.value = {}
  adminInteractionError.value = ''
}
function unlockDomainSettingsForRecovery() {
  if (!canAct() || !isAdmin.value || domainLoading.value || domainSaving.value) return
  domainError.value = ''
  domainReady.value = true
}
async function reloadDomainFormatsForModal() {
  await loadDomainFormats()
  if (shortAuthorizationRecord.value && !shortAuthorizationForm.domainFormat && authorizationDomainFormats.value.length) {
    restoreShortAddress(shortAuthorizationRecord.value.shortAuthorization?.address || '')
  }
}

function setFormField(name, value) {
  if (!editorEntry.value.isCurrent() || saving.value || !Object.hasOwn(form, name) || ['renewing', 'confirmReuse', 'entitlementId'].includes(name)) return
  if (name === 'billingMode') {
    if ((editing.value && !canRenew.value) || activationBusy.value || !['escrow', 'activation_code'].includes(value)) return
    if (editing.value) {
      form.renewing = true
      form.confirmReuse = false
      saveError.value = ''
    }
  }
  form[name] = value
}
function confirmReuse(event) {
  if (canRenew.value && form.renewing && !saving.value && !activationBusy.value) form.confirmReuse = event.target.checked
}
function cancelRenewal() {
  if (!canRenew.value || saving.value || activationBusy.value) return
  form.billingMode = 'activation_code'
  form.renewing = form.confirmReuse = false
  resetSkipBinding()
  saveError.value = ''
}
function clearActivationSelection() {
  if (!canRedeem.value || saving.value || activationBusy.value) return
  form.entitlementId = undefined
  form.confirmReuse = false
  activationCode.value = ''
  purchasedCode.value = false
  activationFrozenUntil.value = null
  saveError.value = ''
}
function setUploadVersion(value) {
  if (isAdmin.value && !uploading.value && value !== uploadVersion.value) {
    uploadVersion.value = value
    uploadError.value = ''
  }
}

function setServerAddress(value) {
  if (!canAct() || !isAdmin.value || !domainReady.value || domainSaving.value) return
  domainRevision++
  serverAddress.value = value
  domainError.value = ''
}
function setDomainText(value) { if (canAct() && isAdmin.value && !domainSaving.value) { domainRevision++; domainText.value = value } }
function setDeniedDomainText(value) { if (canAct() && isAdmin.value && !domainSaving.value) { domainRevision++; deniedDomainText.value = value } }
function setExpiryPolicy(kind, value) {
  if (!canAct() || !isAdmin.value || domainSaving.value) return
  domainRevision++
  if (kind === 'full') allowFullNeverExpire.value = Boolean(value)
  else allowShortNeverExpire.value = Boolean(value)
}

const scriptAgreement = shallowRef(null), scriptSigned = ref(false), agreementLoading = ref(false)
// Older notices also use v1.0 and retain their original diagnostic choices.
const automaticExamDiagnostics = computed(() => {
  const notice = scriptAgreement.value
  return notice?.version === 'v1.0' && notice.summary === '用户协议与必要运行日志告知' &&
    (notice.content_hash === '6a855f29b3c3fcbf05f517d721493baeff46d5251a840de76a1014ab382aa4d3' ||
      notice.content_hash === '3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0' ||
      notice.content_hash === '30c6544c1425ede959e7ce6f5611990a67e7f2c83665e0b6f328d8c567caa305' ||
      notice.content_hash === '9e404caaa8c9a65b0362d0d2dc86e701848d38bcd8c1c26fd28ccc991f5c8a13')
})
async function loadScriptAgreement() {
  const owns = editorEntry.value.isCurrent
  if (!owns() || editing.value || agreementLoading.value) return
  scriptSigned.value = false
  scriptAgreement.value = null
  agreementLoading.value = true
  try {
    const { status, data } = await getScriptCreationAgreement()
    if (owns() && status === 200 && data?.userId === Number(currentUser.value.id) &&
        (data.scope === undefined || data.scope === 'exam_client') && isWebAgreementRelease(data.agreement, 'exam_client')) {
      scriptAgreement.value = data.agreement
    }
  } catch {
    // Keep the editor and its retry control available.
  } finally { if (owns()) agreementLoading.value = false }
}
function setScriptSignature(event) {
  if (!saving.value && !editing.value && scriptAgreement.value) scriptSigned.value = event.target.checked
}

function startEditor(record) {
  if (!canAct() || modalOpen.value || saving.value || deleting.value || activeCloseConfirmation.value || isEscrowClosing(record)) return
  editing.value = Boolean(record)
  editingRecord.value = record ? { ...record } : null
  resetForm(record)
  if (!record) form.answerMode = ''
  draft.savedConfigSnapshot.value = draft.currentConfigSnapshot.value
  const key = ++editorKey.value
  editorEntry.value = makeEntry(() => modalOpen.value && key === editorKey.value)
  modalOpen.value = true
  if (!record) { void loadInitialInteraction(); void loadScriptAgreement() }
}
function openCreate() { startEditor() }
function openPurchases() { if (canAct()) purchasesOpen.value = true }
function usePurchasedCode(code) {
  if (!canAct() || !isRedeemableScriptCode(code) || saving.value || activationBusy.value) return
  if (editing.value && !canRedeem.value) return
  purchasesOpen.value = false
  if (!modalOpen.value) startEditor()
  if (!editorEntry.value.isCurrent()) return
  form.confirmReuse = false
  form.billingMode = 'activation_code'; form.entitlementId = undefined
  activationCode.value = code; purchasedCode.value = true; activationFrozenUntil.value = null
}
function openEdit(record) { if (rows.value.includes(record)) startEditor(record) }
function retireEditor() {
  editingRecord.value = null
  scriptAgreement.value = null; scriptSigned.value = false; agreementLoading.value = false
  hidePrivate(modalSurface.value)
  activationCode.value = ''; purchasedCode.value = false; purchaseUncertain.value = false; purchaseIntentKey = ''; purchaseIntentQuote = ''
  activationFrozenUntil.value = null
  purchasingCode.value = false; redeemingCode.value = false
  // 清掉「跳过绑定校验」状态。放在这里而不是只放 openCreate：
  // retireEditor 是所有关闭路径的共同出口（保存成功、取消、路由离开），
  // 只在 openCreate 清会漏掉「保存失败后关弹窗再开」这类路径。
  resetSkipBinding()
  saveError.value = ''
  editorKey.value += 1; editorEntry.value = makeEntry(() => false); modalOpen.value = false; saving.value = false; editing.value = false
  initialInteractionState.value = ''; draft.cancelPendingLeave(); resetForm()
}
async function closeModal() {
  if (saving.value || activationBusy.value || !editorEntry.value.isCurrent()) return
  const owns = editorEntry.value.isCurrent
  // 传给 requestRouteLeave 的只是「是否登录页」的判据（它内部只比 to.path === '/login'）。
  // 这里用活的 route.path 而不是挂载快照：本页有两个地址，快照会指向另一条路由。
  if (await draft.requestRouteLeave({ path: route.path }) && owns()) retireEditor()
}

async function loadScriptSummary() {
  if (!canAct()) return
  const owns = captureOwner(), ticket = ++summaryTicket
  const current = () => owns() && ticket === summaryTicket
  summaryAbort?.abort()
  summaryAbort = new AbortController()
  summaryError.value = false
  try {
    const response = await getScriptsSummary(buildScriptListParams(isAdmin.value), summaryAbort.signal)
    if (!current()) return
    const source = response?.status === 200 ? response.data : null
    if (!source || !['total', 'enabled', 'reserved'].every(key => Number.isFinite(source[key]))) {
      summaryError.value = true
      return
    }
    Object.assign(summary, { total: source.total, enabled: source.enabled, reserved: source.reserved })
  } catch {
    if (current()) summaryError.value = true
  }
}

async function loadFrozenAmount(ownerId, current) {
  try {
    const response = await getCurrentUser({ errorFeedback: 'local' })
    if (!current() || response?.status !== 200 || String(response.data?.id) !== ownerId) return
    const amount = response.data.scriptEscrowBalance
    // Keep the authoritative six-place string; converting it to Number can lose micros.
    if (typeof amount === 'string' && /^\d+\.\d{6}$/.test(amount)) summary.escrowBalance = amount
  } catch {
    // Optional display only; the script list is independently usable.
  }
}

const scriptListBusy = () => loading.value || replacingLink.value || deleting.value || destroying.value || saving.value
  || modalOpen.value || Boolean(activeCloseConfirmation.value) || Boolean(shortAuthorizationRecord.value)

function stopClosingPoll() {
  clearTimeout(closingPollTimer)
  closingPollTimer = undefined
}

function scheduleClosingPoll() {
  stopClosingPoll()
  if (!mounted || !canAct() || !hasClosingScripts.value || document.visibilityState === 'hidden') return
  const owns = captureOwner()
  closingPollTimer = setTimeout(async () => {
    closingPollTimer = undefined
    if (!owns() || document.visibilityState === 'hidden') return
    if (!scriptListBusy()) await loadScripts({ quiet: true })
    if (owns()) scheduleClosingPoll()
  }, 5000)
}

function setScriptPage(page) {
  listAbort?.abort()
  listPage.value = page
  listHasNext.value = false
  rows.value = []
}

function turnScriptPage(page) {
  if (!canAct() || scriptListBusy() || page < 1 || (page > listPage.value && !listHasNext.value)) return
  setScriptPage(page)
  return loadScripts({ refreshSummary: false })
}

async function loadScripts({ quiet = false, refreshSummary = !quiet, retreatOnEmpty = quiet } = {}) {
  if (!canAct()) return
  const owns = captureOwner(), ticket = ++readTicket
  const scope = buildScriptListParams(isAdmin.value)
  const page = listPage.value
  listAbort?.abort()
  listAbort = new AbortController()
  const { signal } = listAbort
  const current = () => owns() && ticket === readTicket && (!quiet || !scriptListBusy())
  if (!quiet) {
    loading.value = true; readError.value = ''
    if (refreshSummary && !isAdmin.value) {
      summary.escrowBalance = null
      void loadFrozenAmount(String(currentUser.value.id), current)
    }
  }
  try {
    const response = await getScripts({ ...scope, page, pageSize: CONSOLE_LIST_PAGE_SIZE }, signal)
    if (!current()) return
    // A malformed success response (for example from an upstream proxy)
    // must not be mistaken for an authoritative empty list.
    const result = response?.status === 200 ? readConsoleListPage(response.data, page, CONSOLE_LIST_PAGE_SIZE) : null
    if (!result) {
      if (!quiet) readError.value = response?.status === 403 ? '无权限查看脚本列表。请核对当前账号。' : '加载脚本列表失败，请重试。'
      return
    }
    if (retreatOnEmpty && !result.items.length && page > 1) {
      setScriptPage(page - 1)
      return loadScripts({ refreshSummary: refreshSummary || quiet })
    }
    const normalized = result.items.map(normalizeScriptRecord)
    if (quiet) {
      if (!normalized.every(row => Number.isSafeInteger(Number(row.id)) && Number(row.id) > 0)) return
      const existing = new Map(rows.value.map(row => [row.id, row]))
      const summaryMayHaveChanged = normalized.length !== existing.size || normalized.some(row => {
        const before = existing.get(row.id)
        return !before || before.enabled !== row.enabled || before.reservedFee !== row.reservedFee
      })
      rows.value = normalized.map(row => {
        const before = existing.get(row.id)
        return before && JSON.stringify(before) === JSON.stringify(row) ? before : row
      })
      if (summaryMayHaveChanged) void loadScriptSummary()
      if (!isAdmin.value) void loadFrozenAmount(String(currentUser.value.id), current)
    } else rows.value = normalized
    listHasNext.value = result.hasNext
    readError.value = ''
    listReady.value = true
  } catch {
    if (!quiet && current()) readError.value = '加载脚本列表失败，请重试。'
  } finally {
    if (!quiet && current()) {
      loading.value = false
      if (refreshSummary) {
        void loadScriptSummary()
      }
    }
  }
}

async function handleUpload({ file, onSuccess, onError }) {
  if (!canAct() || !isAdmin.value || uploading.value || uploadHistoryBusy.value) return
  const owns = captureOwner()
  const fileError = validateScriptUploadFile(file)
  if (fileError) {
    onError?.(new Error(fileError))
    message.error(fileError)
    return
  }
  const version = uploadVersion.value
  const beforeUpload = versions.value
  uploadError.value = ''
  uploading.value = true
  try {
    const response = await uploadScriptVersion(file, version, true)
    if (!owns()) return
    if (response?.status !== 200) throw response
    const data = response.data || {}
    if (!data.id || data.nativeLeaseProtocol !== true || data.isCurrent !== true) {
      throw new Error('上传成功但服务端没有返回当前托管版本')
    }
    // An existing release can be made current without getting a new ID.
    // Do not overwrite a version list already refreshed during this upload.
    if (versions.value === beforeUpload) {
      const known = beforeUpload.find(item => item.id === data.id)
      const published = { ...known, ...data, filename: data.filename || known?.filename || file.name }
      versions.value = [published, ...beforeUpload.filter(item => item.id !== data.id).map(item =>
        item.nativeLeaseProtocol === true && item.isCurrent ? { ...item, isCurrent: false } : item)]
        .sort((a, b) => b.id - a.id)
    }
    // A fresh no-store read is authoritative, even when another admin publishes concurrently.
    void loadVersions()
    onSuccess?.(data)
    message.success('EXE 已发布为当前版本')
  } catch {
    if (owns()) {
      uploadError.value = '上传 EXE 结果未确认，请刷新版本后再试。'
      onError?.(new Error(uploadError.value))
    }
  } finally { if (owns()) uploading.value = false }
}

async function removeUploadHistory(id) {
  if (!canAct() || !isAdmin.value || uploading.value || uploadHistoryBusy.value || versionReadState.value !== 'ready') return
  const targets = uploadRecordRows.value.filter(row => id === undefined || row.id === id)
  if (!targets.length) return
  const owns = captureOwner()
  uploadHistoryBusy.value = true
  try {
    const response = await (id === undefined ? clearScriptUploadHistory() : deleteScriptUploadRecord(id))
    if (!owns()) return
    if (response?.status !== 204) throw response
    // 204 已确认这些记录被隐藏。按发布 ID 排除旧查询结果，同名的新上传仍可显示。
    for (const row of targets) removedUploadIds.add(row.id)
    versionReadState.value = 'ready'
    message.success(id === undefined ? '上传记录已清空' : '上传记录已删除')
    void loadVersions({ quiet: true })
  } catch {
    if (owns()) {
      message.error('上传记录操作结果未确认，请刷新核对。')
      await loadVersions()
    }
  } finally { if (owns()) uploadHistoryBusy.value = false }
}

function secureIntentKey(prefix) {
  const bytes = new Uint8Array(16)
  globalThis.crypto.getRandomValues(bytes)
  return prefix + Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
}
function createRetryKey(payload) {
  const signature = JSON.stringify(payload)
  if (retry?.signature === signature) return retry.key
  const key = secureIntentKey(payload.renewal ? 'script-renew-' : 'script-create-')
  retry = { signature, key }
  return key
}
function scriptErrorCode(error) {
  return String(error?.response?.data?.code || error?.data?.code || '')
}
function setActivationCode(value) {
  if (!editorEntry.value.isCurrent() || !canRedeem.value || saving.value || activationBusy.value || purchasedCode.value || form.entitlementId) return
  activationCode.value = String(value ?? '').slice(0, 68)
}
function showActivationPurchaseFailure(error) {
  const reason = scriptErrorCode(error)
  if (reason === 'SCRIPT_ACTIVATION_PRICE_CHANGED') {
    clearScriptPurchaseIntent(currentUser.value?.id)
    purchaseUncertain.value = false; purchaseIntentKey = ''; purchaseIntentQuote = ''
    activationPrice.value = null
    message.warning('激活码售价已变化，请确认最新售价后再购买。')
    void loadBillingSettings()
    return
  }
  purchaseUncertain.value = true
  message.error(reason === 'SCRIPT_ACTIVATION_BALANCE_INSUFFICIENT' ? '钱包余额不足，请补足后再购买。' : '购买结果未确认，请先在购买记录核对。再次点击购买会核对原交易，避免重复扣款。')
}
async function buyActivationCode() {
  const owns = editorEntry.value.isCurrent
  if (!owns() || !canBuyActivationCode.value) return
  purchasingCode.value = true
  try {
    if (!purchaseIntentKey) {
      purchaseIntentQuote = activationPrice.value?.price || ''
      if (!purchaseIntentQuote) return
      const intent = scriptPurchaseIntent(currentUser.value?.id, purchaseIntentQuote)
      purchaseIntentKey = intent.key; purchaseIntentQuote = intent.quote
    }
    const response = await purchaseScriptActivationCode(purchaseIntentKey, purchaseIntentQuote)
    if (!owns()) return
    const code = response?.data?.code
    if (response?.status !== 200 || typeof code !== 'string' || !/^sac_[a-f0-9]{64}$/.test(code) ||
      decimalMicros(response.data?.price) !== decimalMicros(purchaseIntentQuote)) {
      showActivationPurchaseFailure(response)
      return
    }
    clearScriptPurchaseIntent(currentUser.value?.id)
    activationCode.value = code; purchasedCode.value = true; purchaseUncertain.value = false; purchaseIntentKey = ''; purchaseIntentQuote = ''
    message.success(form.renewing ? '购买成功，请兑换续用资格。' : '购买成功，请兑换创建资格。')
  } catch (error) {
    if (owns()) showActivationPurchaseFailure(error)
  } finally {
    if (owns()) purchasingCode.value = false
  }
}
async function redeemActivationCode() {
  const owns = editorEntry.value.isCurrent, code = activationCode.value.trim()
  if (!owns() || !canRedeem.value || saving.value || activationBusy.value || form.entitlementId) return
  if (!isRedeemableScriptCode(code)) return message.warning('请输入有效激活码。')
  redeemingCode.value = true
  try {
    const response = await redeemScriptActivationCode({ code })
    if (!owns()) return
    const id = Number(response?.data?.id)
    if (response?.status !== 200 || !Number.isSafeInteger(id) || id <= 0 || response?.data?.scriptId) {
      message.error('未取得可用资格，请确认激活码状态。'); return
    }
    form.entitlementId = id; activationCode.value = ''; purchasedCode.value = false
    activationFrozenUntil.value = response.data.frozenUntil || null
    message.success(form.renewing ? '已兑换新资格，保存后生效。' : '已兑换一次脚本创建资格。')
  } catch {
    if (owns()) message.error('兑换未完成，请核对激活码或重试。')
  } finally {
    if (owns()) redeemingCode.value = false
  }
}
function scriptBillingText(record) {
  if (record.billingMode === 'escrow') return '冻结金模式'
  if (record.billingMode === 'activation_code') return '一次性激活码（0X）'
  return buildScriptBillingText(record)
}

// 用户点 a-popconfirm 的「仍然跳过」后才真正打开开关（2026-11-17）。
//
// 为什么不在 switch 上直接双向绑定：a-switch 的 onUpdate:checked 会在用户
// 点击瞬间就翻转，确认弹窗还没出现状态就已经变了。放在 popconfirm 的
// onConfirm 里，语义是「确认后才生效」，与用户的心理模型一致。
function confirmSkipBinding() {
  if (!editorEntry.value.isCurrent() || !canRequestSkipBinding.value || saving.value) return
  skipBindingCheck.value = true
}

// 关闭并重置编辑器时清掉跳过状态（2026-11-17）。
//
// ⚠️ 必须清：否则「上一个脚本勾了跳过，关掉弹窗后新建另一个」会带着
// 上次的 true 静默绕过门槛。纯函数 buildCreateScriptPayload 只能清 payload，
// 清不掉组件状态。
function resetSkipBinding() {
  skipBindingCheck.value = false
}

const scriptSaveMessages = new Map([
  ['SCRIPT_NAME_REQUIRED', '请输入脚本名称。'],
  ['SCRIPT_NAME_TOO_LONG', '脚本名称最多 128 个字符。'],
  ['SCRIPT_VERSION_UNAVAILABLE', '当前 EXE 版本不可用，请刷新页面或联系管理员。'],
  ['SCRIPT_NATIVE_VERSION_REQUIRED', '当前 EXE 版本不支持所选计费方式，请联系管理员更新版本。'],
  ['SCRIPT_DOMAIN_UNAVAILABLE', '脚本地址不可用，请联系管理员检查站点设置。'],
  ['SCRIPT_ADDRESS_IN_USE', '命令地址已被占用，请重试。'],
  ['SCRIPT_DURATION_INVALID', '令牌有效期须为 1 至 150 分钟的整数。'],
  ['SCRIPT_BILLING_MODE_INVALID', '所选计费方式不可用，请重新选择。'],
  ['SCRIPT_ESCROW_INSUFFICIENT', '余额不足以支付冻结金，请充值后重试。'],
  ['SCRIPT_ESCROW_POLICY_UNAVAILABLE', '当前暂不能使用冻结金，请稍后重试或联系管理员。'],
  ['SCRIPT_ACTIVATION_UNAVAILABLE', '一次性脚本创建资格已使用或不可用，请重新兑换。'],
  ['SCRIPT_IDEMPOTENCY_PENDING', '上一次保存正在处理，请稍后刷新列表核对。'],
  ['SCRIPT_IDEMPOTENCY_CONFLICT', '保存请求与上一次提交不一致，请刷新列表核对后重试。'],
  ['SCRIPT_ESCROW_CLOSE_PENDING', '脚本正在关闭结算，请稍后刷新列表。'],
  ['SCRIPT_RENEWAL_BUSY', '客户端仍在运行，请先退出客户端，再重试续用。'],
  ['SCRIPT_RENEWAL_STALE', '脚本授权或资格已变化，请刷新列表后重新编辑。'],
  ['SCRIPT_RENEWAL_POLICY_CHANGED', '冻结金政策已变化，请核对最新金额并重新确认。'],
  ['SCRIPT_RENEWAL_CONFIRM_REQUIRED', '请确认原命令的持有人可以继续使用本次额度。'],
  ['SCRIPT_LAUNCHER_HTTPS_REQUIRED', '请使用 HTTPS 打开此页面后重试。'],
])

// Use only known codes and statuses. The response's free-form text may contain private data.
function describeScriptSaveFailure(error, isEditing) {
  const response = error?.response ?? error
  const { status, data } = response ?? {}
  if (Number.isInteger(status) && status >= 400 && status < 500) {
    if (form.renewing) {
      if (data?.code === 'SCRIPT_ACTIVATION_UNAVAILABLE') return '新激活码已使用或资格过期，请更换激活码后重新兑换。'
      if (data?.code === 'SCRIPT_AGREEMENT_REQUIRED') return '脚本协议已失效，请按当前协议重新创建脚本。'
      if (data?.code === 'SCRIPT_BINDINGS_REQUIRED') return canRequestSkipBinding.value
        ? '续用前请绑定手机号和微信，或在「管理员选项」中跳过本次校验。' : '续用前请绑定手机号和微信。'
      if (data?.code === 'SCRIPT_RENEWAL_POLICY_CHANGED') {
        form.confirmReuse = false
        escrowPolicy.value = null
        void loadBillingSettings()
      }
    }
    if (!isEditing && status === 403 && data?.code === 'SCRIPT_BINDINGS_REQUIRED') {
      return showSkipBindingButton.value
        ? '创建脚本前请绑定手机号和微信，或在「管理员选项」中跳过本次校验。'
        : '创建脚本前请绑定手机号和微信。'
    }
    const known = scriptSaveMessages.get(data?.code)
    if (known) return known
    if (status === 400 || status === 422) return '表单信息不符合要求，请检查表单后重试。'
    if (status === 401) return '登录已失效，请重新登录。'
    if (status === 403) return '当前账号无权保存此脚本，请核对账号权限。'
    if (status === 404 && isEditing) return '脚本已不存在或不可编辑，请刷新列表。'
    if (status === 409) return '脚本状态已变化，请刷新列表核对后重试。'
    if (status === 429) return '操作过于频繁，请稍后重试。'
  }
  return '保存结果未确认，请刷新列表核对后重试。'
}

async function handleSubmit() {
  const owns = editorEntry.value.isCurrent
  if (!owns() || saving.value || deleting.value || activationBusy.value) return
  saveError.value = ''
  if (initialInteractionState.value === 'loading') return message.warning('正在读取管理员预置，请稍候。')
  if (!form.answerMode) return message.warning('请先选择答题模式。')
  if (interactionDirty.value) {
    const error = validateScriptInteraction(form)
    if (error) return message.warning(error)
  }
  // 普通编辑只更改元数据，只有新建或明确续用时可提交跳过校验意向。
  //
  // 二次确认由模板里的 a-popconfirm 承担（与页面其它危险操作同一交互范式），
  // 用户点「仍然跳过」后才会把 skipBindingCheck 置真再来调用本函数。
  // 这里不再弹窗 —— 嵌套 confirm 会让「取消」出现在两个层级，用户分不清。
  const requestSkipBinding = skipBindingCheck.value && canRequestSkipBinding.value
  // buildCreateScriptPayload 负责「只有显式 true 才写字段」，
  // 并清掉可能残留的脏值（上一次勾过、这次取消）。
  const payload = buildCreateScriptPayload({
    name: form.name.trim(),
    enabled: form.enabled,
    ...(managedInteraction.value ? { parameters: parameters.value, parametersSchema: SCRIPT_PARAMETERS_SCHEMA } : {}),
  }, requestSkipBinding)
  if (!payload.name) return message.warning('请输入脚本名称')
  const isEditing = editing.value, sentSnapshot = draft.currentConfigSnapshot.value
  if (isEditing) payload.id = form.id
  if (form.billingMode !== 'legacy') {
    const minutes = Number(form.runDurationMinutes)
    if (form.runDurationMinutes === null || !Number.isSafeInteger(minutes) || minutes < 1 || minutes > 150) return message.warning('令牌有效期须为 1 至 150 分钟的整数')
    payload.runDurationMinutes = minutes
    payload.notifyOnDenied = form.notifyOnDenied === true
    if (form.billingMode === 'escrow') {
      if ((!isEditing || form.renewing) && !escrowPolicy.value) return message.warning('请刷新并确认当前冻结金政策。')
      payload.autoTopUp = form.autoTopUp === true
    }
  }
  if (isEditing && form.renewing) {
    if (!canRenew.value || editingRecord.value.id !== form.id) return message.warning('脚本状态已变化，请刷新后重新编辑。')
    if (form.billingMode === 'activation_code' && !form.entitlementId) return message.warning('请先兑换新激活码。')
    if (!form.confirmReuse) return message.warning('请先确认原命令可继续使用本次额度。')
    payload.renewal = {
      billingMode: form.billingMode, revision: editingRecord.value.linkRevision, confirmReuse: true,
      ...(form.billingMode === 'escrow' ? escrowPolicy.value : { entitlementId: form.entitlementId }),
    }
  }
  if (!isEditing) {
    if (!scriptSigned.value || !scriptAgreement.value) {
      saveError.value = '请先阅读并签收本次新建脚本的用户协议。'
      return
    }
    const { version, content_hash } = scriptAgreement.value
    payload.agreement = { accepted: true, version, content_hash }
    payload.billingMode = form.billingMode
    if (form.billingMode === 'activation_code') {
      if (!form.entitlementId) return message.warning('请先兑换一次性脚本创建资格。')
      payload.entitlementId = form.entitlementId
    }
  }
  saving.value = true
  try {
    const response = isEditing
      ? await updateScript(payload, payload.renewal ? createRetryKey(payload) : undefined, isAdmin.value)
      : await createScript(payload, createRetryKey(payload))
    if (!owns()) return
    if (response?.status !== 200) {
      if (!isEditing && response?.data?.code === 'SCRIPT_AGREEMENT_REQUIRED') {
        saveError.value = '当前协议已变更或签收无效，请重新阅读并签收。'
        void loadScriptAgreement()
        return
      }
      saveError.value = describeScriptSaveFailure(response, isEditing)
      return
    }
    if (payload.renewal && (response.data?.id !== payload.id || response.data.billingMode !== payload.renewal.billingMode
      || !response.data.linkRevision || response.data.linkRevision === payload.renewal.revision)) {
      saveError.value = '续用结果未确认，请刷新列表核对后重试。'
      return
    }
    if (!isEditing || payload.renewal) retry = null
    draft.savedConfigSnapshot.value = sentSnapshot
    const sameDraft = draft.currentConfigSnapshot.value === sentSnapshot
    if (sameDraft) retireEditor()
    message.success(payload.renewal ? '脚本已续用' : isEditing ? '脚本已更新' : '脚本已创建')
    if (!isEditing && listPage.value > 1) setScriptPage(1)
    await loadScripts()
  } catch (error) {
    if (owns()) saveError.value = describeScriptSaveFailure(error, isEditing)
  } finally { if (owns()) saving.value = false }
}

function isEscrowClosing(record) {
  return record?.billingMode === 'escrow' && Boolean(record.escrowClosingAt)
}

function showScriptCloseFailure(record, response, owns) {
  const failure = response?.response || response
  const code = scriptErrorCode(response)
  if (record.billingMode === 'escrow' && failure?.status === 409 && code === 'SCRIPT_ACTIVE_LEASE_CONFIRM_REQUIRED') {
    const sessionId = failure.data?.activeRunSessionId
    if (typeof sessionId === 'string' && /^[1-9][0-9]{0,18}$/.test(sessionId) && rows.value.includes(record)) {
      activeCloseConfirmation.value = { record, sessionId, owns }
      return
    }
    message.warning('客户端状态已变化，请刷新后重新确认删除。')
    return
  }
  message.error(code === 'SCRIPT_ESCROW_CLOSE_PENDING'
    ? '冻结金仍待结算，请刷新查看状态。' : '删除脚本结果未确认，请刷新列表核对。')
}

function handleDelete(record) {
  if (!canAct() || !rows.value.includes(record) || deleting.value || saving.value || modalOpen.value || activeCloseConfirmation.value || isEscrowClosing(record)) return
  return submitScriptClose(record, captureOwner())
}

// 远程自毁（2026-12-06 用户需求）：「销毁使用该脚本url激活的客户端」与
// 「一键销毁所有客户端」。回执语义：destroyed = 被下达指令的在线客户端数，
// 删除发生在客户端下一次心跳 —— 文案不承诺立刻删完（服务端看不到客户端）。
async function submitDestroy(request, owns) {
  destroying.value = true
  try {
        const response = await request
        if (!owns()) return
        if (response?.status === 200) {
          const count = Number(response?.data?.destroyed) || 0
          const pending = Number(response?.data?.pending) || 0
          const clearedTokens = Number(response?.data?.clearedTokens) || 0
          const serverMessage = String(response?.data?.message || '').trim()
          if (count > 0) {
            message.success(serverMessage || `已向 ${count} 个在线客户端发出自毁指令，等待客户端处理；结果以客户端实际状态为准。`)
          } else if (clearedTokens > 0) {
            message.success(serverMessage || (pending > 0
              ? `已清理 ${clearedTokens} 个未使用的启动令牌；另有 ${pending} 个客户端待处理本次自毁指令，不重复下达。`
              : `当前没有在线客户端，已清理 ${clearedTokens} 个未使用的启动令牌，现在可以重新启动。`))
          } else if (pending > 0) {
            message.info(serverMessage || `已有 ${pending} 个客户端待处理本次自毁指令，不重复下达。`)
          } else {
            message.info(serverMessage || '当前没有需要销毁的在线客户端。')
          }
          await loadScripts()
          return
        }
    const detail = String(response?.data?.message || response?.message || '').trim()
    message.error(detail || '下达自毁指令失败，请刷新列表核对后重试。')
  } catch (error) {
    if (!owns()) return
    if (error?.code === 'UNKNOWN_OUTCOME') {
      message.warning('自毁指令下达结果未确认，请刷新列表核对客户端状态。')
    } else {
      const detail = String(error?.response?.data?.message || error?.message || '').trim()
      message.error(detail || '下达自毁指令失败，请稍后重试。')
    }
  } finally { if (owns()) destroying.value = false }
}

function handleDestroyClients(record) {
  if (!canAct() || !rows.value.includes(record) || destroying.value || saving.value || deleting.value || isEscrowClosing(record)) return
  return submitDestroy(destroyScriptClients(record.id), captureOwner())
}

function handleDestroyAllClients() {
  if (!canAct() || destroying.value || saving.value || deleting.value) return
  // 范围按入口视图：isAdmin 是「脚本管理」视图（全站），否则「我的脚本」
  //（本账号）。角色判定留在后端 —— 前端只决定调用哪个范围。
  const scope = isAdmin.value ? 'all' : 'account'
  return submitDestroy(destroyAllScriptClients(scope), captureOwner())
}

function cancelActiveScriptClose() {
  activeCloseConfirmation.value = null
}

function confirmActiveScriptClose() {
  const confirmation = activeCloseConfirmation.value
  if (!confirmation || !confirmation.owns() || deleting.value) return
  cancelActiveScriptClose()
  if (!rows.value.includes(confirmation.record) || isEscrowClosing(confirmation.record)) {
    message.warning('脚本列表已变化，请重新确认删除。')
    return
  }
  return submitScriptClose(confirmation.record, confirmation.owns, confirmation.sessionId)
}

async function submitScriptClose(record, owns, confirmActiveSessionId) {
  deleting.value = true
  try {
    const response = await deleteScript({ id: record.id, ...(confirmActiveSessionId ? { confirmActiveSessionId } : {}) })
    if (!owns()) return
    const state = response?.data?.state
    if (record.billingMode === 'escrow' && [200, 202].includes(response?.status) && state === 'settling') {
      const closing = {
        escrowNeedsReconciliation: response.data.needsReconciliation === true,
        escrowSettlementState: response.data.escrowSettlementState,
      }
      rows.value = rows.value.map(item => item.id === record.id
        ? { ...item, enabled: false, escrowClosingAt: item.escrowClosingAt || true, ...closing }
        : item)
      message.info('脚本已停止接单。' + settlementHint(closing))
    } else if (response?.status === 200 && (record.billingMode !== 'escrow' || state === 'closed')) {
      message.success(record.billingMode === 'escrow' ? '脚本已关闭，结算完成。' : '脚本已删除')
    } else {
      showScriptCloseFailure(record, response, owns)
      return
    }
    await loadScripts({ retreatOnEmpty: true })
  } catch (error) {
    if (owns()) showScriptCloseFailure(record, error, owns)
  } finally { if (owns()) deleting.value = false }
}

function canViewScriptEntry(record) {
  return (isOwnScript(record) || isAdmin.value) && record.agreementSigned !== false && record.enabled !== false
    && !isScriptRunConsumed(record) && !isEscrowClosing(record)
}
function canUseScriptEntry(record) {
  return isOwnScript(record) && record.agreementSigned !== false && record.enabled !== false
    && !isScriptRunConsumed(record) && !isEscrowClosing(record)
}
function shortActionLabel(record) {
  if (record.shortAuthorization?.status === 'replacement_required') return isAdmin.value ? '更换短地址' : '重新生成短地址'
  if (record.shortAuthorization?.address) return '短命令授权设置'
  return isAdmin.value ? '生成短命令' : '生成短地址'
}
function canReplaceEntry(record, kind) {
  if (!record?.linkRevision || !canUseScriptEntry(record)) return false
  if (kind === 'short') return record.scheme === 'https'
    && Boolean(record.shortAuthorization?.address || record.shortAuthorization?.status === 'replacement_required')
  return kind === 'launcher' && (record.scheme === 'https' || isLocalHTTPLauncherRecord(record))
}
// The two Windows commands share one "launcher" (or "short") entry and its existing grant.
async function replaceLink(record, kind, manual = false) {
  if (!canAct() || replacingLink.value || shortAuthorizationBusy.value || !rows.value.includes(record) || !record.linkRevision) return
  if (!canReplaceEntry(record, kind)) return
  if (kind === 'short' && (shortAuthorizationRecord.value !== record || !replacingShort.value || !selectedAuthorizationFormat.value
    || (manual === true && (!authorizationAddress.value || authorizationReservedError.value || authorizationAddress.value === record.shortAuthorization?.address)))) return
  const owns = captureOwner()
  const shortNoRemainingUses = kind === 'short' && shortAuthorizationNoRemainingUses(record.shortAuthorization)
  if (kind === 'launcher' && record.launcherAuthorization?.status !== 'replacement_required'
    && !window.confirm('原长地址的全部启动指令将同时失效。短地址、有效期和剩余次数不变。确认重新生成长地址？')) return
  if (shortNoRemainingUses
    && !window.confirm('当前短地址已没有剩余使用次数，重新生成不会增加使用次数，更换后仍无法启动。是否仍要重新生成短地址？')) return
  if (!owns()) return
  replacingLink.value = true
  if (kind === 'short') authorizationError.value = ''
  try {
    const data = { kind, revision: record.linkRevision }
    if (kind === 'short') {
      if (domainFormatOptions.value.length) data.domainFormat = shortAuthorizationForm.domainFormat
      if (manual === true) data.address = authorizationAddress.value
    }
    const res = await replaceScriptLink(record.id, data)
    if (!owns()) return
    if (res?.status !== 200) {
      const text = res?.data?.message || res?.message || '更换失败，请刷新后重试'
      if (kind === 'short' && shortAuthorizationRecord.value === record) authorizationError.value = text
      message.error(text)
      return
    }
    if (kind === 'short') closeShortAuthorization(true)
    // Do not keep a revoked command copyable if the follow-up list read fails.
    if (kind === 'short') record.shortAuthorization = null
    else {
      record.command = record.htaCommand = record.instruction = record.downloadUrl = ''
      record.commands = null
      record.launcherAuthorization = null
    }
    record.linkRevision = ''
    await loadScripts()
    if (!owns()) return
    if (readError.value) message.warning('地址已更换，请刷新列表后再复制。')
    else if (shortNoRemainingUses) message.warning('短地址已更换，但当前剩余使用次数为 0，暂不可用；请在「短命令授权设置」中增加次数后再使用。')
    else message.success('已更换，请重新复制。原有效期和使用次数未改变。')
  } catch (error) {
    if (owns()) {
      const text = error?.response?.data?.message || '无法确认更换结果，请刷新核对'
      if (kind === 'short' && shortAuthorizationRecord.value === record) authorizationError.value = text
      message.error(text)
    }
  }
  finally { if (owns()) replacingLink.value = false }
}

async function copyText(value, kind = '指令', plaintextHttpWarning = false) {
  if (!value || !canAct()) return
  const owns = captureOwner()
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(value)
    else {
      const input = document.createElement('textarea'), opener = document.activeElement
      input.value = value; input.style.position = 'fixed'; input.style.opacity = '0'
      input.setAttribute('aria-hidden', 'true'); input.tabIndex = -1
      document.body.appendChild(input)
      try {
        input.focus(); input.select()
        if (!document.execCommand('copy')) throw new Error('Clipboard copy unavailable')
      } finally {
        input.value = ''; input.remove()
        if (owns() && opener instanceof HTMLElement && opener.isConnected) opener.focus({ preventScroll: true })
      }
    }
    if (owns()) {
      if (plaintextHttpWarning) message.warning('HTA 命令已复制（明文 HTTP，存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用）')
      else message.success(kind + '已复制')
    }
  } catch {
    if (owns()) message.error('复制失败，请手动选择' + kind)
  }
}

function isOwnScript(record) { return Boolean(currentUser.value?.id) && String(record?.ownerId ?? '') === String(currentUser.value.id) }
function mayCopyCommand(record, command = buildScriptCommand(record)) {
  return canViewScriptEntry(record) && Boolean(command)
    && (!record.launcherAuthorization || isScriptGrantUsable(record.launcherAuthorization))
}
function commandSetFor(record, kind = 'long') {
  const empty = { defaultFormat: DEFAULT_SCRIPT_COMMAND_FORMAT, bootstrapHttp: '', bootstrapHttps: '', bootstrapCurl: '' }
  if (!record || !canViewScriptEntry(record)) return empty
  if (kind === 'short') return getScriptShortCommandSet(record)
  const set = getScriptCommandSet(record)
  return mayCopyCommand(record, set.bootstrapHttp || set.bootstrapHttps || set.bootstrapCurl) ? set : empty
}
function commandFor(record, kind, format = DEFAULT_SCRIPT_COMMAND_FORMAT) {
  const set = commandSetFor(record, kind)
  return set[format] || ''
}
function openFirmwareUpdate() {
  if (!canAct()) return
  firmwareModalOpen.value = true
}
function closeFirmwareUpdate() {
  firmwareModalOpen.value = false
}
function copyCommand(record, kind = 'long', format = DEFAULT_SCRIPT_COMMAND_FORMAT) {
  if (!canAct() || replacingLink.value || shortAuthorizationBusy.value || !rows.value.includes(record)) return
  const command = commandFor(record, kind, format)
  if (!command) return message.warning('当前指令不可用，请刷新或重新授权。')
  const meta = SCRIPT_COMMAND_FORMATS.find(item => item.key === format)
  return copyText(command, meta ? `${meta.shortLabel}命令` : '启动命令')
}
function shortAuthorizationStatus(status) { return ({ replacement_required: '已暂停，需更换或重新生成', active: '已启用', scheduled: '待生效', paused: '等待下一时段', consumed: '不可再次启动', used: '已使用', exhausted: '次数已用完', expired: '已过期', disabled: '已撤销' })[status] || '未启用' }
function remainingUses(grant) { return Math.max(0, Number(grant.maxUses) - (Number(grant.usedCount) || 0)) }
function shortAuthorizationNoRemainingUses(grant) {
  if (!grant) return false
  if (grant.status === 'exhausted' || grant.status === 'used') return true
  const maxUses = Number(grant.maxUses)
  return Number.isFinite(maxUses) && maxUses > 0 && remainingUses(grant) <= 0
}
function authorizationUsesText(grant, short = false) {
  const used = Number(grant?.usedCount) || 0
  if (!(Number(grant?.maxUses) > 0)) return `入口已计 ${used} 次 · 不限次数`
  return `入口已计 ${used} / ${grant.maxUses} 次` + (short ? ` · 剩余 ${remainingUses(grant)} 次` : '')
}
function localDateTimeInput(value) {
  if (!value) return ''
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, -1).replace(/\.000$/, '').replace(/:00$/, '')
}
function normalizeShortAuthorizationAddress(raw) {
  const value = String(raw ?? '').trim()
  if (!value) return ''
  const address = value.includes('://') ? value : `https://${value}`
  if (!/^https:\/\/(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[0-9]+)?(?:\/[A-Za-z0-9_~.-]+)*\/?$/i.test(address)) return ''
  if (/(?:^|\/)\.{1,2}(?:\/|$)/.test(address)) return ''
  try {
    const url = new URL(address)
    if (url.protocol !== 'https:' || url.username || url.password || url.search || url.hash || /(?:^|\/)\.{1,2}(?:\/|$)/.test(url.pathname)) return ''
    return url.origin + (url.pathname === '/' ? '' : url.pathname.replace(/\/$/, ''))
  } catch { return '' }
}
function restoreShortAddress(address = '') {
  shortAuthorizationForm.address = address
  const normalized = normalizeShortAuthorizationAddress(address)
  const domain = normalized.replace(/^https:\/\//, '')
  for (const format of authorizationDomainFormats.value) {
    const slot = splitScriptDomainForFormat(format, domain)
    if (slot !== null) { shortAuthorizationForm.domainFormat = format.raw; shortAuthorizationForm.slot = slot; return }
  }
  shortAuthorizationForm.domainFormat = authorizationDomainFormats.value[0]?.raw || ''
  shortAuthorizationForm.slot = ''
}
function openShortAuthorization(record, mode = 'short', replace = false) {
  const schemeAllowed = record.scheme === 'https' || (mode === 'full' && isLocalHTTPLauncherRecord(record))
  if (!canAct() || replacingLink.value || shortAuthorizationBusy.value || !rows.value.includes(record) || !canUseScriptEntry(record) || !schemeAllowed) return
  if (replace === true && !canReplaceEntry(record, 'short')) return
  replaceActiveShort.value = replace === true
  shortAuthorizationMode.value = mode === 'full' ? 'full' : 'short'
  shortAuthorizationRecord.value = record
  restoreAuthorizationForm(record)
}
function restoreAuthorizationForm(record) {
  const grant = selectedAuthorization.value
  const shortRetired = shortAuthorizationMode.value === 'short' && grant?.status === 'disabled'
  const activeGrant = shortRetired ? null : grant
  const hasExistingPermanent = Boolean(activeGrant) && !activeGrant.expiresAt && !activeGrant.windows?.length
    && !['disabled', 'replacement_required', 'expired'].includes(activeGrant.status)
  const legacyPermanent = hasExistingPermanent && !authorizationAllowsForever.value
  const permanent = hasExistingPermanent || (authorizationAllowsForever.value && shortAuthorizationMode.value === 'full' && !activeGrant?.expiresAt && !activeGrant?.windows?.length)
  const durationMinutes = activeGrant?.expiresAt
    ? Math.min(shortAuthorizationMode.value === 'full' ? 525600 : 1440, Math.max(1, Math.ceil((Date.parse(activeGrant.expiresAt) - Math.max(Date.now(), Date.parse(activeGrant.startsAt) || 0)) / 60000)))
    : legacyPermanent ? null : (permanent ? 0 : 5)
  shortScheduleEdited.value = false
  shortBasis = { revision: record.linkRevision, expectedUsedCount: record.shortAuthorization?.usedCount ?? 0 }
  Object.assign(shortAuthorizationForm, {
    durationMode: activeGrant?.windows?.length ? 'windows' : permanent ? 'permanent' : 'limited',
    durationMinutes, startMode: activeGrant?.startsAt ? 'scheduled' : 'immediate', startsAt: localDateTimeInput(activeGrant?.startsAt),
    maxUses: activeGrant?.maxUses ?? 0, remainingUses: activeGrant?.maxUses > 0 ? remainingUses(activeGrant) : 1, unlimited: activeGrant?.maxUses === 0,
    windows: activeGrant?.windows?.length ? activeGrant.windows.map(window => ({ ...emptyAuthorizationWindow(), startsAt: localDateTimeInput(window.startsAt), expiresAt: localDateTimeInput(window.expiresAt), startsAtSource: window.startsAt, expiresAtSource: window.expiresAt })) : [emptyAuthorizationWindow()],
  })
  restoreShortAddress(shortRetired ? '' : (record.shortAuthorization?.address || ''))
  if (replaceActiveShort.value) shortAuthorizationForm.slot = ''
  authorizationError.value = ''
}
function switchReplaceToShortAuthorization() {
  const record = shortAuthorizationRecord.value
  if (!canAct() || authorizationBusy.value || !record || !replacingShort.value || record.shortAuthorization?.status === 'replacement_required') return
  replaceActiveShort.value = false
  restoreAuthorizationForm(record)
}
function closeShortAuthorization(force = false) {
  if (authorizationBusy.value && force !== true) return
  hidePrivate(shortAuthorizationSurface.value)
  shortAuthorizationRecord.value = null; shortAuthorizationBusy.value = false; replaceActiveShort.value = false
  shortBasis = undefined
  Object.assign(shortAuthorizationForm, emptyAuthorizationForm())
  authorizationError.value = ''
}
function setShortAuthorizationField(field, value) {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || !Object.hasOwn(shortAuthorizationForm, field)) return
  if (field === 'durationMode') {
    if (!['limited', 'permanent', 'windows'].includes(value) || (value === 'permanent' && !authorizationAllowsForever.value)) return
    if (value === 'limited' && !(Number(shortAuthorizationForm.durationMinutes) > 0) && !isLegacyPermanentGrant.value) shortAuthorizationForm.durationMinutes = 5
  }
  if (field === 'startMode' && !['immediate', 'scheduled'].includes(value)) return
  if (field === 'windows') return
  if (field === 'domainFormat' && !authorizationDomainFormats.value.some(format => format.raw === value)) return
  if (field === 'address') { restoreShortAddress(String(value || '')); authorizationError.value = ''; return }
  if (['durationMode', 'durationMinutes', 'startsAt', 'startMode'].includes(field)) changeShortSchedule()
  shortAuthorizationForm[field] = value
  if (field === 'durationMinutes') shortAuthorizationForm.durationMode = value !== null && value !== '' && Number(value) === 0 && authorizationAllowsForever.value ? 'permanent' : 'limited'
  if (field === 'startsAt') shortAuthorizationForm.startMode = value ? 'scheduled' : 'immediate'
  authorizationError.value = ''
}
function changeShortSchedule() {
  shortScheduleEdited.value = true
  authorizationError.value = ''
}
function addAuthorizationWindow() {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || shortAuthorizationForm.windows.length >= 32) return
  shortAuthorizationForm.windows.push(emptyAuthorizationWindow()); changeShortSchedule()
}
function removeAuthorizationWindow(index) {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || shortAuthorizationForm.windows.length <= 1 || !Number.isInteger(index) || index < 0 || index >= shortAuthorizationForm.windows.length) return
  shortAuthorizationForm.windows.splice(index, 1); changeShortSchedule()
}
function setAuthorizationWindowField(index, field, value) {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || !Number.isInteger(index) || !shortAuthorizationForm.windows[index] || !['startsAt', 'expiresAt'].includes(field)) return
  shortAuthorizationForm.windows[index][field] = String(value || '')
  shortAuthorizationForm.windows[index][field + 'Source'] = ''
  changeShortSchedule()
}
function buildAuthorizationPayload(record, full, enabled) {
  const fail = text => { authorizationError.value = text; return null }
  if (!full && (record.shortRemainingSupported !== true || !shortBasis?.revision)) {
    // An old server would interpret an absent maxUses as an unlimited grant.
    return fail('请更新服务端并刷新页面后再设置短命令。')
  }
  const payload = full ? { enabled } : { enabled, ...shortBasis }
  if (!enabled) return payload
  if (full) {
    payload.maxUses = shortAuthorizationForm.maxUses
    if (!Number.isSafeInteger(payload.maxUses) || payload.maxUses < 0 || payload.maxUses > 1000000) return fail('请填写有效的使用次数。')
  } else {
    if (!authorizationAddress.value) return fail('请填写有效的 HTTPS 短地址：选择格式后填写子域名或路径。')
    if (authorizationReservedError.value) return null
    payload.address = authorizationAddress.value
    payload.unlimited = shortAuthorizationForm.unlimited === true
    payload.remainingUses = payload.unlimited ? 0 : shortAuthorizationForm.remainingUses
    payload.preserveSchedule = preserveShortSchedule.value
    if (!Number.isSafeInteger(payload.remainingUses) || payload.remainingUses < 0 || payload.remainingUses > 1000000) {
      return fail('剩余次数须为 0 至 1000000 的整数。')
    }
    if (!payload.unlimited && payload.remainingUses === 0 && (!sameShortAddress.value || !payload.expectedUsedCount)) {
      return fail('尚未使用的短命令请至少设置 1 次，或选择不限次数。')
    }
    if (record.shortAuthorization?.status === 'disabled') {
      if (payload.preserveSchedule || authorizationAddress.value === normalizeShortAuthorizationAddress(record.shortAuthorization.address)) {
        return fail('原短地址已撤销退役，重新启用需生成或填写新短地址。')
      }
    }
    if (sameShortAddress.value && !shortScheduleEdited.value && record.shortAuthorization?.status === 'expired') {
      return fail('短命令已过期，请重新设置有效期。')
    }
    if (payload.preserveSchedule) {
      return payload
    }
  }
  const maxDurationMinutes = full ? 525600 : 1440
  if (shortAuthorizationForm.durationMode === 'windows') {
    const checked = validateScriptAuthorizationWindows(shortAuthorizationForm.windows.map(window => ({
      startsAt: window.startsAtSource || window.startsAt, expiresAt: window.expiresAtSource || window.expiresAt,
    })), { maxDurationMinutes })
    return checked.error ? fail(checked.error) : { ...payload, windows: checked.windows }
  }
  const permanent = shortAuthorizationForm.durationMode === 'permanent'
  if (permanent && !authorizationAllowsForever.value) {
    return fail(full
      ? '当前长命令为历史永久有效，策略已关闭新增永久；更新授权前请先显式选择「限时」或「多个时段」并设置新的有效期。'
      : '当前短命令为历史永久有效，策略已关闭新增永久；修改地址或有效期前请先显式选择「限时」或「多个时段」并设置新的有效期。')
  }
  const durationMinutes = permanent ? 0 : (shortAuthorizationForm.durationMinutes === null || shortAuthorizationForm.durationMinutes === '' ? NaN : Number(shortAuthorizationForm.durationMinutes))
  const scheduled = shortAuthorizationForm.startMode === 'scheduled'
  const startsAt = scheduled && shortAuthorizationForm.startsAt ? new Date(shortAuthorizationForm.startsAt) : null
  if ((!permanent && (!Number.isSafeInteger(durationMinutes) || durationMinutes < 1 || durationMinutes > maxDurationMinutes))
      || (scheduled && !startsAt)
      || (startsAt && (Number.isNaN(startsAt.getTime()) || startsAt.getTime() > Date.now() + 365 * 86400000))) {
    return fail('请填写有效的授权时间，生效时间不晚于未来 365 天。')
  }
  return { ...payload, durationMinutes, startsAt: startsAt?.toISOString() || null }
}
async function saveShortAuthorization(enabled) {
  const record = shortAuthorizationRecord.value
  if (!canAct() || replacingShort.value || replacingLink.value || shortAuthorizationBusy.value || !rows.value.includes(record) || !canUseScriptEntry(record)) return
  const full = shortAuthorizationMode.value === 'full'
  const payload = buildAuthorizationPayload(record, full, enabled)
  if (!payload) return
  const owns = captureOwner(), current = () => owns() && shortAuthorizationRecord.value === record
  shortAuthorizationBusy.value = true
  try {
    const response = await (full ? configureScriptLauncherAuthorization : configureScriptShortAuthorization)(record.id, payload)
    if (!current()) return
    if (response?.status !== 200 || !response.data?.status) { authorizationError.value = response?.data?.message || '命令授权结果未确认，请刷新核对。'; message.error(authorizationError.value); return }
    if (response.data.linkRevision) record.linkRevision = response.data.linkRevision
    record[full ? 'launcherAuthorization' : 'shortAuthorization'] = response.data
    if (full) {
      record.command = response.data.command || ''; record.instruction = record.command
      record.commands = response.data.commands || null
      record.htaCommand = ''
      if (response.data.address) record.downloadUrl = response.data.address
    } else restoreAuthorizationForm(record)
    message.success(!enabled ? '命令授权已撤销' : payload.preserveSchedule ? '剩余次数已更新，原地址和有效期不变。' : '命令授权已更新，请使用新的指令。')
  } catch (error) {
    if (current()) { authorizationError.value = error?.response?.data?.message || '命令授权结果未确认，请刷新核对。'; message.error(authorizationError.value) }
  } finally { if (current()) shortAuthorizationBusy.value = false }
}
function formatDateTime(value) {
  if (!value) return '-'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? String(value) : date.toLocaleString('zh-CN', { hour12: false })
}

async function loadVersions({ quiet = false } = {}) {
  if (!canAct() || !isAdmin.value) return
  const owns = captureOwner(), ticket = ++versionReadTicket
  const current = () => owns() && ticket === versionReadTicket
  if (!quiet) versionReadState.value = 'loading'
  try {
    const response = await getScriptVersions()
    if (!current()) return
    const items = Array.isArray(response?.data) ? response.data : response?.data?.items
    if (response?.status !== 200 || !Array.isArray(items)) throw response
    versions.value = items
    versionReadState.value = 'ready'
  } catch (error) {
    if (!current()) return
    if (quiet && error?.status !== 401 && error?.status !== 403) {
      message.warning('上传记录已更新，暂时无法同步最新 EXE 版本。')
      return
    }
    versionReadState.value = 'error'
  }
}

function applySavedDomainSettings(policy, origin) {
  serverAddress.value = savedServerAddress.value = origin
  domainText.value = domainSavedText.value = policy.domains.join('\n')
  reservedSiteHosts.value = Array.isArray(policy.reservedSiteHosts) ? policy.reservedSiteHosts : []
  deniedDomainText.value = deniedDomainSavedText.value = (policy.deniedDomains ?? []).join('\n')
  allowFullNeverExpire.value = policy.allowFullNeverExpire !== false
  allowShortNeverExpire.value = policy.allowShortNeverExpire === true
  savedExpiryPolicy.value = `${allowFullNeverExpire.value}:${allowShortNeverExpire.value}`
  domainReady.value = true
}

async function loadDomainSettings() {
  if (!canAct() || !isAdmin.value || domainSaving.value || (domainReady.value && domainDirty.value)) return
  const owns = captureOwner(), ticket = ++domainRevision
  domainLoading.value = true
  if (!domainReady.value) domainError.value = ''
  try {
    const response = await getScriptDomainSettings()
    if (!owns() || ticket !== domainRevision) return
    const policy = response?.data
    const origin = normalizeScriptServerAddress(policy?.serverAddress ?? '')
    if (response?.status !== 200 || origin === null || !Array.isArray(policy?.domains)
      || !Array.isArray(policy.deniedDomains ?? [])) {
      domainError.value = '域名设置未读取成功，请重试读取。'
      message.warning('域名设置未读取成功，请刷新页面。')
      return
    }
    domainError.value = ''
    applySavedDomainSettings(policy, origin)
  } catch {
    if (owns() && ticket === domainRevision) {
      domainError.value = '域名设置未读取成功，请重试读取。'
      message.warning('域名设置未读取成功，请刷新页面。')
    }
  } finally {
    if (owns() && ticket === domainRevision) domainLoading.value = false
  }
}

// The admin editor owns its draft and saved policy. The read-only formats
// response may arrive later and must never overwrite those values.
async function loadDomainFormats() {
  if (!canAct()) return
  const owns = captureOwner(), ticket = ++formatReadTicket
  const current = () => owns() && ticket === formatReadTicket
  domainFormatsLoading.value = true
  try {
    const response = await getScriptDomainFormats()
    if (!current()) return
    if (response?.status !== 200) {
      domainFormats.value = []; fallbackAllowed.value = false; reservedShortPrefixes.value = [...DEFAULT_RESERVED_SHORT_PREFIXES]
      domainFormatsFailed.value = true
      return
    }
    domainFormatsFailed.value = false
    if (!isAdmin.value) {
      allowFullNeverExpire.value = response.data?.allowFullNeverExpire !== false
      allowShortNeverExpire.value = response.data?.allowShortNeverExpire === true
    }
    reservedShortPrefixes.value = [...new Set([...DEFAULT_RESERVED_SHORT_PREFIXES, ...(Array.isArray(response.data?.reservedPrefixes) ? response.data.reservedPrefixes : [])].map(prefix => String(prefix || '').trim().toLowerCase()).filter(Boolean))]
    fallbackAllowed.value = response.data?.allowCurrentHostFallback === true
    const list = Array.isArray(response.data?.formats) ? response.data.formats : []
    domainFormats.value = list
      .map((item) => parseScriptDomainFormat(item?.raw ?? item?.pattern ?? ''))
      .filter(Boolean)
  } catch {
    if (current()) {
      domainFormats.value = []; fallbackAllowed.value = false; reservedShortPrefixes.value = [...DEFAULT_RESERVED_SHORT_PREFIXES]
      domainFormatsFailed.value = true
    }
  } finally {
    if (current()) domainFormatsLoading.value = false
  }
}

function splitDomainSettingsLines(text) {
  // 后端按数组下标报告错误行号；有内容时保留空行，全空白时仍用空数组清空配置。
  return text.trim() ? text.split(/\r?\n/).map(value => value.trim()) : []
}

async function saveDomainSettings() {
  if (!canAct() || !isAdmin.value || !canSaveDomainSettings.value) return
  const owns = captureOwner(), ticket = ++domainRevision
  domainSaving.value = true
  domainError.value = ''
  try {
    const domains = splitDomainSettingsLines(domainText.value)
    const deniedDomains = splitDomainSettingsLines(deniedDomainText.value)
    const requestedOrigin = normalizedServerAddress.value
    const response = await updateScriptDomainSettings({
      serverAddress: requestedOrigin, domains, deniedDomains,
      allowFullNeverExpire: allowFullNeverExpire.value, allowShortNeverExpire: allowShortNeverExpire.value, allowHtaHttp: false,
    })
    if (!owns() || ticket !== domainRevision) return
    const policy = response?.data
    const origin = normalizeScriptServerAddress(policy?.serverAddress ?? '')
    if (response?.status !== 200 || origin !== requestedOrigin || !Array.isArray(policy?.domains) || !Array.isArray(policy?.deniedDomains)) {
      const detail = response?.status === 200 ? '域名设置保存结果未确认：未收到完整策略，请刷新核对。' : response?.data?.message || '保存域名设置未完成，请刷新核对。'
      domainError.value = detail
      message.error(detail)
      return
    }
    applySavedDomainSettings(policy, origin)
    void loadDomainFormats()
    message.success('脚本域名设置已保存')
  } catch (error) {
    if (owns() && ticket === domainRevision) {
      const detail = error?.response?.data?.message || '域名设置保存结果未确认，请刷新核对。'
      domainError.value = detail
      message.error(detail)
    }
  } finally { if (owns() && ticket === domainRevision) domainSaving.value = false }
}

function decimalMicros(value) {
  const parts = /^(\d{1,12})(?:\.(\d{1,6}))?$/.exec(String(value ?? '').trim())
  if (!parts) return null
  const micros = Number(parts[1]) * 1000000 + Number((parts[2] ?? '').padEnd(6, '0'))
  return Number.isSafeInteger(micros) ? micros : null
}
function scriptEscrowBalanceText(record) {
  return typeof record.escrowBalance === 'string' && /^\d+\.\d{6}$/.test(record.escrowBalance)
    ? record.escrowBalance
    : displayMicros(record.escrowAvailableMicros)
}

function displayMicros(value) {
  const micros = Number(value)
  if (!Number.isSafeInteger(micros) || micros < 0) return ''
  const fraction = String(micros % 1000000).padStart(6, '0').replace(/0+$/, '')
  return String(Math.floor(micros / 1000000)) + (fraction ? '.' + fraction : '')
}
function normalizeEscrowPolicy(data) {
  const targetMicros = Number(data?.targetMicros), minimumMicros = Number(data?.minimumMicros), multiplierMicros = Number(data?.multiplierMicros)
  if (![targetMicros, minimumMicros, multiplierMicros].every(value => Number.isSafeInteger(value) && value > 0) || minimumMicros > targetMicros) return null
  return { targetMicros, minimumMicros, multiplierMicros }
}
function showEscrowPolicy(policy) {
  escrowPolicy.value = policy
  if (!policy) return
  Object.assign(policyForm, {
    target: displayMicros(policy.targetMicros), minimum: displayMicros(policy.minimumMicros), multiplier: displayMicros(policy.multiplierMicros),
  })
}
function normalizeActivationPrice(data) {
  const price = decimalMicros(data?.price)
  if (price === null || data?.enabled !== (price > 0)) return null
  return { enabled: price > 0, price: displayMicros(price) }
}
function showActivationPrice(price) {
  activationPrice.value = price
  if (price) priceForm.value = price.price
}
async function loadBillingSettings() {
  if (!canAct()) return
  const owns = captureOwner(), ticket = ++billingReadTicket, policyAt = policyRevision, priceAt = priceRevision
  billingLoading.value = true
  try {
    const [policy, price] = await Promise.allSettled([getScriptEscrowPolicy(), getScriptActivationCodePrice()])
    if (!owns() || ticket !== billingReadTicket) return
    if (policyAt === policyRevision) showEscrowPolicy(policy.value?.status === 200 ? normalizeEscrowPolicy(policy.value.data) : null)
    if (priceAt === priceRevision) showActivationPrice(price.value?.status === 200 ? normalizeActivationPrice(price.value.data) : null)
    policyError.value = !escrowPolicy.value || !activationPrice.value ? '部分计费设置未读取成功，请重试读取。' : ''
  } finally {
    if (owns() && ticket === billingReadTicket) billingLoading.value = false
  }
}
function setPolicyField(name, value) {
  if (canAct() && isAdmin.value && escrowPolicy.value && !savingPolicy.value && Object.hasOwn(policyForm, name)) {
    policyRevision++; policyForm[name] = value
  }
}
function setPriceForm(value) {
  if (canAct() && isAdmin.value && activationPrice.value && !savingPrice.value) { priceRevision++; priceForm.value = value }
}
async function saveEscrowPolicy() {
  if (!canAct() || !isAdmin.value || !escrowPolicy.value || savingPolicy.value) return
  const payload = normalizeEscrowPolicy({
    targetMicros: decimalMicros(policyForm.target), minimumMicros: decimalMicros(policyForm.minimum), multiplierMicros: decimalMicros(policyForm.multiplier),
  })
  if (!payload) return message.warning('金额与倍率最多六位小数且必须大于零；最低额不能高于冻结目标。')
  const owns = captureOwner(), revision = ++policyRevision
  savingPolicy.value = true
  try {
    const response = await updateScriptEscrowPolicy(payload)
    if (!owns() || revision !== policyRevision) return
    if (response?.status !== 200) { message.error('保存结果未确认，请刷新核对。'); return }
    showEscrowPolicy(normalizeEscrowPolicy(response.data) || payload)
    message.success('冻结金政策已保存')
  } catch {
    if (owns() && revision === policyRevision) message.error('保存结果未确认，请刷新核对。')
  } finally { if (owns() && revision === policyRevision) savingPolicy.value = false }
}
async function saveActivationPrice() {
  if (!canAct() || !isAdmin.value || !activationPrice.value || savingPrice.value) return
  const micros = decimalMicros(priceForm.value)
  if (micros === null || micros >= 1000000000000000) return message.warning('请输入非负售价（最多六位小数）。')
  const owns = captureOwner(), revision = ++priceRevision
  savingPrice.value = true
  try {
    const response = await updateScriptActivationCodePrice({ price: displayMicros(micros) })
    if (!owns() || revision !== priceRevision) return
    const price = response?.status === 200 ? normalizeActivationPrice(response.data) : null
    if (!price) { message.error('保存结果未确认，请刷新核对。'); return }
    showActivationPrice(price)
    message.success('激活码售价已保存')
  } catch {
    if (owns() && revision === priceRevision) message.error('保存结果未确认，请刷新核对。')
  } finally { if (owns() && revision === priceRevision) savingPrice.value = false }
}
function refreshScripts() {
  void loadVersions(); void loadDomainSettings(); void loadDomainFormats(); void loadBillingSettings(); void loadAdminInteraction()
  return loadScripts()
}
function startReads() {
  if (!canAct()) return
  void refreshScripts()
}
function retireScope() {
  const ticket = ++epoch
  stopClosingPoll()
  readTicket += 1; summaryTicket += 1; summaryAbort?.abort(); domainRevision += 1; billingReadTicket += 1; policyRevision += 1; priceRevision += 1; retry = null; draining.value = true
  hidePrivate(pageSurface.value); retireEditor(); cancelActiveScriptClose(); purchasesOpen.value = false
  closeShortAuthorization(true); closeFirmwareUpdate(); setScriptPage(1); versions.value = []; removedUploadIds.clear()
  Object.assign(summary, { total: null, enabled: null, reserved: null, escrowBalance: null })
  summaryError.value = false
  readError.value = ''; listReady.value = false; loading.value = false; deleting.value = false; destroying.value = false
  domainSavedText.value = deniedDomainSavedText.value = ''
  serverAddress.value = savedServerAddress.value = ''
  allowFullNeverExpire.value = true; allowShortNeverExpire.value = false; savedExpiryPolicy.value = 'true:false'
  domainText.value = ''; deniedDomainText.value = ''; domainReady.value = false; domainLoading.value = false; domainSaving.value = false; domainError.value = ''
  domainFormats.value = []; domainFormatsFailed.value = false; domainFormatsLoading.value = false; fallbackAllowed.value = false; reservedSiteHosts.value = []; replacingLink.value = false
  adminInteraction.value = scriptInteractionFromParameters(); adminInteractionSaved.value = null
  adminInteractionBusy.value = false; adminInteractionError.value = ''
  reservedShortPrefixes.value = [...DEFAULT_RESERVED_SHORT_PREFIXES]
  versionReadState.value = 'loading'; uploadVersion.value = ''; uploadError.value = ''; uploading.value = false; uploadHistoryBusy.value = false
  escrowPolicy.value = null; activationPrice.value = null; policyError.value = ''; billingLoading.value = false; priceForm.value = ''
  reservedHostsAbort?.abort(); reservedHostsAbort = null; reservedHostsInFlight = false; lastFocusRefreshAt = 0
  Object.assign(policyForm, { target: '', minimum: '', multiplier: '' }); savingPolicy.value = false; savingPrice.value = false
  void nextTick().then(() => nextTick()).then(() => {
    if (!alive || epoch !== ticket) return
    frameKey.value += 1; draining.value = false
    if (mounted) startReads()
  })
}

watch(() => [principal(), getCurrentUserLogoutEpoch()], ([next, logout]) => {
  if (next === observedPrincipal && logout === observedLogout) return
  if (logout === observedLogout && next && next !== observedPrincipal) authorizedLogout = logout
  observedPrincipal = next; observedLogout = logout
  retireScope()
}, { flush: 'sync' })
watch([() => route.name, () => route.path], retireScope, { flush: 'sync' })
watch(hasClosingScripts, scheduleClosingPoll)
onBeforeRouteLeave(to => ['/login', '/admin-login'].includes(to.path) || !modalOpen.value || (!saving.value && !activationBusy.value && draft.requestRouteLeave(to)))
const FOCUS_REFRESH_COOLDOWN_MS = 5000
let siteRead = 0, lastFocusRefreshAt = 0, reservedHostsInFlight = false, reservedHostsAbort = null
async function refreshReservedHosts(event) {
  if (!canAct() || (event.type === 'storage' && event.key !== 'tiku-site-hosts-revision')) return
  if (event.type === 'focus') {
    const now = Date.now()
    if (reservedHostsInFlight || (lastFocusRefreshAt > 0 && now - lastFocusRefreshAt < FOCUS_REFRESH_COOLDOWN_MS)) return
    lastFocusRefreshAt = now
  }
  const owns = captureOwner(), ticket = ++siteRead
  reservedHostsAbort?.abort()
  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
  reservedHostsAbort = controller
  reservedHostsInFlight = true
  try {
    const formatsPromise = loadDomainFormats()
    if (event.type === 'storage') void loadScripts({ quiet: true })
    if (isAdmin.value) {
      const res = await getScriptDomainSettings()
      if (!controller?.signal?.aborted && owns() && ticket === siteRead && res.status === 200) {
        reservedSiteHosts.value = res.data?.reservedSiteHosts || []
      }
    }
    await formatsPromise
  } catch { /* The saved policy remains enforced by the server. */ }
  finally {
    if (reservedHostsAbort === controller) reservedHostsAbort = null
    if (ticket === siteRead) reservedHostsInFlight = false
  }
}
onMounted(() => {
  mounted = true
  window.addEventListener('storage', refreshReservedHosts)
  window.addEventListener('focus', refreshReservedHosts)
  document.addEventListener('visibilitychange', scheduleClosingPoll)
  startReads()
})
onBeforeUnmount(() => {
  alive = false; mounted = false
  document.removeEventListener('visibilitychange', scheduleClosingPoll)
  window.removeEventListener('storage', refreshReservedHosts)
  window.removeEventListener('focus', refreshReservedHosts)
  retireScope()
})
</script>

<style scoped>
.locked-hosts { padding: 10px 12px; margin-bottom: 8px; border: 1px solid var(--console-border); border-radius: 6px; overflow-wrap: anywhere; }
.locked-hosts strong { display: block; margin-bottom: 6px; }
.locked-hosts :deep(.ant-tag) { margin-bottom: 4px; white-space: normal; }

.script-agreement-body { max-height: 11.5rem; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; font: 400 13px/1.7 var(--console-font); padding: 14px 16px; border: 1px solid var(--console-border); border-radius: 10px; background: var(--console-surface-muted); color: var(--console-text); margin: 0; }
.script-diagnostic-note { margin: 12px 0 0; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--warning-border); background: var(--warning-bg); color: var(--warning-fg); font-size: 13px; line-height: 1.7; overflow-wrap: anywhere; }
.script-editor-surface { display: flex; flex-direction: column; gap: 14px; }
.script-editor-form { display: flex; flex-direction: column; gap: 16px; }
.script-editor-form :deep(.ant-form-item) { margin-bottom: 14px; }
.script-editor-form :deep(.ant-form-item:last-child) { margin-bottom: 0; }
.script-editor-form :deep(.ant-form-item-label > label) { font-weight: 600; color: var(--console-text); }
.editor-section { padding: 18px 20px; border: 1px solid var(--console-border); border-radius: 14px; background: var(--console-surface); box-shadow: var(--shadow-1); }
.editor-section--identity { padding: 16px 20px; background: var(--console-surface-muted); }
.editor-section--admin { border-color: var(--warning-border); background: var(--warning-bg); }
.editor-section__head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; margin-bottom: 16px; padding-bottom: 12px; border-bottom: 1px solid var(--console-border); }
.editor-section__title { margin: 0; font-size: 15px; font-weight: 650; line-height: 1.4; color: var(--console-text); }
.editor-section__desc { margin: 4px 0 0; font-size: 12px; line-height: 1.6; color: var(--console-muted); }
.editor-section__badge { flex-shrink: 0; display: inline-flex; align-items: center; padding: 2px 10px; border-radius: 999px; font-size: 11px; font-weight: 600; color: var(--console-muted); background: var(--console-surface-muted); border: 1px solid var(--console-border); }
.editor-section__badge--warn { color: var(--warning-fg); background: var(--console-surface); border-color: var(--warning-border); }
.editor-hero-row { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 16px; align-items: end; }
.editor-hero-name { margin-bottom: 0 !important; }
.editor-status-tile { display: flex; align-items: center; justify-content: space-between; gap: 14px; min-width: 176px; padding: 10px 14px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface); }
.editor-status-tile__text { display: flex; flex-direction: column; gap: 2px; }
.editor-status-tile__label { font-size: 13px; font-weight: 600; color: var(--console-text); cursor: pointer; }
.editor-status-tile__desc { font-size: 11px; color: var(--console-muted); }
.editor-inline-banner { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin: 0 0 14px; padding: 10px 12px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface-muted); color: var(--console-muted); font-size: 12px; line-height: 1.6; }
.editor-inline-banner--warn { border-color: var(--warning-border); background: var(--warning-bg); color: var(--warning-fg); }
.editor-inline-banner--ok { border-color: var(--success-border); background: var(--success-bg); color: var(--success-fg); }
.editor-choice-grid { display: grid !important; gap: 10px; width: 100%; }
.editor-choice-grid--2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.editor-choice-grid--3 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.editor-choice-card { display: flex !important; align-items: flex-start; margin: 0 !important; padding: 12px 14px; border: 1px solid var(--console-border); border-radius: 10px; background: var(--console-surface); transition: border-color 0.16s ease, background-color 0.16s ease, box-shadow 0.16s ease; }
.editor-choice-card:hover { border-color: var(--console-primary); background: var(--hover); }
.editor-choice-card.is-selected { border-color: var(--console-primary); background: var(--console-selected); box-shadow: inset 0 0 0 1px var(--console-primary); }
.editor-choice-card :deep(.ant-radio) { margin-top: 2px; }
.editor-choice-card :deep(span:last-child) { display: flex; flex-direction: column; gap: 3px; min-width: 0; padding-inline-end: 0; }
.editor-choice-card__title { font-size: 13px; font-weight: 600; color: var(--console-text); line-height: 1.4; }
.editor-choice-card__desc { font-size: 12px; color: var(--console-muted); line-height: 1.5; white-space: normal; }
.editor-subpanel { padding: 14px 16px; margin-bottom: 14px; border-radius: 10px; border: 1px dashed var(--console-border); background: var(--console-surface-muted); }
.editor-field-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px 16px; }
.editor-toggle-stack { display: flex; flex-direction: column; gap: 10px; margin-top: 4px; }
.editor-toggle-card { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface-muted); }
.editor-toggle-card--compact { align-items: center; }
.editor-toggle-card__body { min-width: 0; flex: 1; }
.editor-toggle-card__body .hint { margin-top: 4px; }
.editor-toggle-card__title { display: block; font-size: 13px; font-weight: 600; color: var(--console-text); cursor: pointer; }
.editor-mode-cards { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
.editor-mode-card { display: flex; flex-direction: column; gap: 6px; text-align: start; padding: 13px 15px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface); color: var(--console-text); cursor: pointer; font: inherit; transition: border-color 0.16s ease, background-color 0.16s ease, box-shadow 0.16s ease; }
.editor-mode-card:hover:not(:disabled) { border-color: var(--console-primary); background: var(--hover); }
.editor-mode-card.is-selected { border-color: var(--console-primary); background: var(--console-selected); box-shadow: inset 0 0 0 1px var(--console-primary); }
.editor-mode-card:disabled { cursor: not-allowed; opacity: 0.72; }
.editor-mode-card__head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.editor-mode-card__head strong { font-size: 14px; font-weight: 650; }
.editor-mode-card__pill { font-size: 11px; padding: 1px 8px; border-radius: 999px; border: 1px solid var(--console-border); color: var(--console-muted); background: var(--console-surface); }
.editor-mode-card__desc { font-size: 12px; line-height: 1.55; color: var(--console-muted); }
.editor-policy-strip { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 10px; margin-bottom: 12px; }
.editor-policy-metric { display: flex; flex-direction: column; gap: 3px; padding: 10px 12px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface-muted); }
.editor-policy-metric span { font-size: 11px; color: var(--console-muted); }
.editor-policy-metric strong { font-size: 15px; font-weight: 650; color: var(--console-text); font-variant-numeric: tabular-nums; }
.editor-activation-actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 10px; }
.editor-activation-input { margin-top: 12px; }
.editor-activation-redeem-row { display: flex; gap: 8px; align-items: center; }
.editor-activation-redeem-row :deep(.ant-input) { flex: 1 1 auto; min-width: 0; }
.editor-runtime-row { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 14px 16px; align-items: start; margin-top: 14px; padding-top: 14px; border-top: 1px solid var(--console-border); }
.editor-runtime-duration { margin-bottom: 0 !important; }
.editor-duration-controls { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.editor-duration-presets { display: flex; flex-wrap: wrap; gap: 6px; }
.editor-duration-chip { padding: 4px 10px; border-radius: 999px; border: 1px solid var(--console-border); background: var(--console-surface-muted); color: var(--console-text); font: 500 12px/1.4 var(--console-font); cursor: pointer; transition: border-color 0.15s ease, background-color 0.15s ease; }
.editor-duration-chip:hover:not(:disabled) { border-color: var(--console-primary); background: var(--hover); }
.editor-duration-chip.is-active { border-color: var(--console-primary); background: var(--console-primary); color: var(--on-primary); }
.editor-duration-chip:disabled { cursor: not-allowed; opacity: 0.6; }
.editor-agreement-consent { display: flex; align-items: center; gap: 10px; margin-top: 12px; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface-muted); font-size: 13px; font-weight: 500; color: var(--console-text); cursor: pointer; transition: border-color 0.15s ease, background-color 0.15s ease; }
.editor-agreement-consent.is-checked { border-color: var(--success-border); background: var(--success-bg); color: var(--success-fg); }
.editor-agreement-consent input[type='checkbox'] { width: 16px; height: 16px; margin: 0; flex-shrink: 0; accent-color: var(--console-primary); cursor: pointer; }
.editor-save-error { margin-top: 4px; }
.script-page-heading { margin-block-end: 8px; }
.script-admin-tab-stack { display: flex; flex-direction: column; gap: var(--section-gap); min-width: 0; }
.script-admin-tab-stack > :is(.page-alert, .hint) { margin: 0; }
.page-alert { margin-bottom: 20px; }
.hint, .table-hint { margin: 8px 0 0; color: var(--console-muted); font-size: 12px; line-height: 1.7; overflow-wrap: anywhere; }
.hint + .interaction-actions, .upload-history, .exe-upload-records,
.exe-upload-records :deep(.ant-table-wrapper) { margin-block-start: 8px; }
.exe-upload-records :deep(.ant-table-cell) { overflow-wrap: anywhere; }
.upload-result { max-width: 100%; overflow-wrap: anywhere; }
.domain-settings-actions { margin-top: 12px; }
.domain-field + .domain-field { margin-top: 20px; }
.domain-field > label { display: block; margin-bottom: 8px; font-weight: 500; }
.command-cell { text-align: start; }
.short-authorization-form, .short-authorization-actions { margin-top: 20px; }
.short-authorization-result { padding: 16px; border: 1px solid var(--console-border); border-radius: 12px; }
.consumed-authorization-alert, .replace-no-uses-alert, .legacy-permanent-alert { margin-top: 12px; }
.retired-short-alert { margin-bottom: 16px; }
.replace-short-alert + .replace-no-uses-alert { margin-top: 12px; }
.short-authorization-form .replace-short-alert:last-child, .short-authorization-form .replace-no-uses-alert:last-child { margin-bottom: 16px; }
.short-address-slot { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; min-width: 0; }
.short-address-slot :deep(.ant-input) { flex: 1 1 120px; min-width: 0; }
.short-address-affix { color: var(--console-muted); font-size: 13px; overflow-wrap: anywhere; }
.short-address-preview, .short-existing-address { margin: 0 0 24px; padding: 12px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-surface-muted, #f8faf9); overflow-wrap: anywhere; }
.short-existing-address > code { display: block; margin-top: 6px; }
.authorization-mode-options { display: flex; flex-wrap: wrap; row-gap: 8px; }
.authorization-windows { display: grid; gap: 12px; margin-bottom: 24px; }
.authorization-window { padding: 14px; border: 1px solid var(--console-border); border-radius: 12px; }
.authorization-window-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 12px; }
.authorization-window-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
.authorization-window-fields :deep(.ant-form-item) { margin-bottom: 0; min-width: 0; }
.authorization-window-fields :deep(.ant-input) { min-width: 0; width: 100%; }
.form-error { color: var(--console-danger, #cf1322); margin: 8px 0 16px; }
.script-name-cell, .command-cell { display: flex; align-items: center; gap: 8px; min-width: 0; }
.script-name-cell { flex-wrap: wrap; }
.personal-scripts :deep(.ant-table-tbody > tr > td) { text-align: start; overflow-wrap: anywhere; }
.personal-scripts .script-name-cell { font-size: 17px; }
.script-meta { display: flex; flex-wrap: wrap; gap: 4px 18px; margin: 6px 0 16px; font-size: 13px; color: var(--console-muted); }
.personal-scripts .command-group { gap: 10px; }
.personal-scripts .command-group + .command-group { margin-top: 6px; padding-top: 14px; }
.personal-scripts .command-group .table-hint { margin: 0; }
.personal-scripts .script-operations { display: flex; justify-content: flex-end; margin-top: 12px; border-top: 1px solid var(--border); padding-top: 8px; }
.command-cell { align-items: flex-start; flex-direction: column; }
.command-group { display: flex; flex-direction: column; gap: 6px; width: 100%; min-width: 0; }
.command-group + .command-group { padding-top: 8px; border-top: 1px solid var(--border); }
.command-group-header { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 8px; }
.command-group-title { font-size: 15px; font-weight: 600; color: var(--text); }
.command-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.command-preview code { display: block; width: 100%; font-family: var(--console-mono); white-space: pre-wrap; overflow-wrap: anywhere; user-select: all; color: var(--text); }
.form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 16px; }
.switch-description { margin-left: 10px; color: var(--console-muted); }
.billing-panel, .preview-panel { margin-top: 16px; }
.command-preview { display: flex; align-items: flex-start; gap: 12px; padding: 12px; border: 1px solid var(--console-border); border-radius: 8px; background: var(--console-surface-muted, #f8faf9); }
@media (max-width: 700px) {
  .form-grid, .authorization-window-fields, .editor-hero-row, .editor-choice-grid--2, .editor-choice-grid--3,
  .editor-field-grid, .editor-mode-cards, .editor-policy-strip, .editor-runtime-row { grid-template-columns: minmax(0, 1fr); }
  .editor-activation-redeem-row { flex-direction: column; align-items: stretch; }
  .command-preview { flex-direction: column; }
}
</style>
