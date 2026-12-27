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

    <OrdinaryNativePreset v-if="isAdmin" :entry="pageEntry" admin />
    <ConsolePanel v-if="isAdmin" title="新建脚本默认交互设置" description="只作为新建脚本的初始值；用户可以更改，不更新已保存的脚本。">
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
            <a-radio value="hold">按下按键才显示</a-radio>
            <a-radio value="never">一直不显示</a-radio>
          </a-radio-group>
        </a-form-item>
        <a-form-item v-if="adminInteraction.panelMode === 'hold'" label="默认显示面板按键" :html-for="fieldId('adminPanelKey')" required>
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
      <a-button v-if="adminInteractionError && !adminInteractionSaved" :onClick="pageEntry.bind(loadAdminInteraction)">重试读取</a-button>
      <a-button data-script-admin-answer-save type="primary" :loading="adminInteractionBusy"
        :disabled="!adminInteractionDirty" :onClick="pageEntry.bind(saveAdminInteraction)">保存默认交互设置</a-button>
    </ConsolePanel>

    <!-- 诉求 ②：这行绑定提示只属于用户侧「我的脚本」。
         管理员视图（script-admin）是运维入口，提示他去绑手机/微信没有意义 ——
         服务端也按同一判据放行（CreateScript 的 SkipOwnerBindingCheck）。 -->
    <a-alert
      v-if="!isAdmin"
      type="info"
      show-icon
      class="page-alert"
      message="创建脚本前须绑定手机号和微信"
      description="冻结金模式可重复启动，每次使用新的运行令牌；一次性激活码只允许创建并运行一条脚本，不冻结余额。购买和兑换激活码不要求双绑定。"
    />

    <!-- 诉求 ③：管理员的动作是「上传新版本 EXE」，不是「新建脚本」。
         这个面板就是管理视图的主操作，标题与提示都按这个语义写死。 -->
    <ConsolePanel v-if="isAdmin" title="管理员上传 EXE" description="上传后自动发布为最新版本；已有托管脚本会原子切换到新版本，正在下载的旧版本会继续完成。">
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
        <p v-else class="hint">{{ versionReadState === 'error' ? 'EXE 版本读取失败，请刷新重试。' : '正在读取 EXE 版本…' }}</p>
      </div>
      <p class="hint">版本号仅作标记，可留空或重复使用。脚本使用最后一次成功上传的 EXE，不按版本号排序。</p>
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
          <p v-else class="hint">上传记录读取失败，请刷新重试。</p>
        </a-collapse-panel>
      </a-collapse>
    </ConsolePanel>

    <ConsolePanel v-if="isAdmin" title="脚本地址设置" description="长地址用于登录后查询脚本状态，短地址沿用下方域名规则。修改服务器地址不会更改已签发的启动命令。">
      <div class="domain-field">
        <label :for="fieldId('serverAddress')">长地址服务器地址</label>
        <a-input :id="fieldId('serverAddress')" :value="serverAddress" :onUpdate:value="pageEntry.bind(setServerAddress)"
          aria-label="长地址服务器地址" :aria-invalid="!!serverAddressError" :aria-describedby="fieldId('serverAddressHint')"
          placeholder="https://example.test:8443" :disabled="domainSaving || !domainReady" autocomplete="off" />
        <p v-if="serverAddressError" :id="fieldId('serverAddressHint')" class="form-error" role="alert">{{ serverAddressError }}</p>
        <p v-else :id="fieldId('serverAddressHint')" class="hint">
          填写域名、IPv4 或方括号内的 IPv6，可带端口，不含路径。省略协议时使用 HTTPS。
          本机或可信局域网可填写 HTTP 地址，如 <code>http://127.0.0.1:8060</code>。HTTP 传输不加密。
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
          <p class="hint">保留站点不能分配短地址，其他匹配泛域名的主机仍可用。长地址 API 不受影响。</p>
        </div>
        <a-textarea :id="fieldId('deniedDomains')" :value="deniedDomainText" :onUpdate:value="pageEntry.bind(setDeniedDomainText)" aria-label="禁止设置的域名" :rows="4" placeholder="每行一条，例如：&#10;api.example.test&#10;*.internal.example.test" :disabled="domainSaving || !domainReady" />
        <p class="hint">每行填写完整域名或最左通配域名，不含协议、端口或路径。<code>*.internal.example.test</code> 只匹配它的子域名。</p>
        <p class="hint">手填规则与「系统设置」中的保留站点分别保存。同步项只能在系统设置中修改。</p>
        <p class="hint"><code>localhost</code>、其子域名、<code>localhost.localdomain</code>、回环 IP 和未指定 IP 不能分配给短地址，仍可访问管理界面与常规 API。</p>
        <p class="hint">禁止规则仅限制脚本，优先于可用规则，两份列表可交叠。保存后对新命令和已有命令立即生效。</p>
      </div>
      <a-alert v-if="domainError" type="error" show-icon :message="domainError" class="page-alert" role="alert" />
      <a-space wrap class="domain-settings-actions">
        <a-button type="primary" :loading="domainSaving" :disabled="!domainReady || !domainDirty || !!serverAddressError" :onClick="pageEntry.bind(saveDomainSettings)">保存域名设置</a-button>
      </a-space>
    </ConsolePanel>

    <ConsolePanel v-if="isAdmin" title="命令授权与兼容设置" description="分别控制长、短命令是否允许永不过期，以及旧版 Windows 的 HTA 明文 HTTP 兼容开关。修改后限制新建或更新授权，已有授权保留原有效期。">
      <a-form layout="vertical">
        <div class="form-grid">
          <a-form-item label="允许长命令永不过期" :html-for="fieldId('fullForever')">
            <a-switch :id="fieldId('fullForever')" :checked="allowFullNeverExpire" :disabled="!domainReady || domainSaving" :onUpdate:checked="pageEntry.bind(setExpiryPolicy, 'full')" />
          </a-form-item>
          <a-form-item label="允许短命令永不过期" :html-for="fieldId('shortForever')">
            <a-switch :id="fieldId('shortForever')" :checked="allowShortNeverExpire" :disabled="!domainReady || domainSaving" :onUpdate:checked="pageEntry.bind(setExpiryPolicy, 'short')" />
          </a-form-item>
          <a-form-item label="允许 HTA 使用明文 HTTP（Win7 等旧版系统）" :html-for="fieldId('allowHtaHttp')">
            <a-popconfirm
              title="开启 HTA 明文 HTTP 兼容？"
              description="明文 HTTP 下发易受网络劫持或篡改，仅限不支持 TLS 1.2 的旧版 Windows。此开关仅影响 HTA 引导与下载。"
              ok-text="确认开启"
              cancel-text="取消"
              :disabled="allowHtaHttp || !domainReady || domainSaving"
              :onConfirm="pageEntry.bind(setAllowHtaHttp, true)"
            >
              <a-switch
                :id="fieldId('allowHtaHttp')"
                data-script-allow-hta-http
                :checked="allowHtaHttp"
                :disabled="!domainReady || domainSaving"
                :onUpdate:checked="pageEntry.bind(handleAllowHtaHttpToggle)"
              />
            </a-popconfirm>
            <p class="hint">默认关闭。开启后仅允许标准域名下的 Win7 等旧版系统（HTA）引导与下载使用明文 HTTP，不放宽 PS1 或其他接口的 HTTPS 要求。</p>
          </a-form-item>
        </div>
        <a-alert
          v-if="allowHtaHttp"
          type="warning"
          show-icon
          role="alert"
          data-script-hta-http-warning
          class="page-alert"
          message="已开启 HTA 明文 HTTP 兼容（存在明文传输风险）"
          description="当前允许标准域名下的 Win7 等旧版系统（HTA）引导与下载走明文 HTTP，易受网络劫持或篡改，仅限不支持 TLS 1.2 的旧版 Windows 使用。此开关不影响长地址、PS1 或其他接口。"
        />
        <a-button type="primary" :loading="domainSaving" :disabled="!domainReady || !domainDirty || !!serverAddressError" :onClick="pageEntry.bind(saveDomainSettings)">保存授权期限设置</a-button>
      </a-form>
    </ConsolePanel>

    <ConsolePanel v-if="isAdmin" title="脚本计费政策" description="冻结金目标、重启最低额和倍率由管理员统一设置。">
      <a-alert v-if="policyError" type="error" show-icon :message="policyError" class="page-alert" />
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

    <ConsoleSummaryGrid v-if="listReady">
      <a-card :bordered="false" class="summary-card"><a-statistic title="脚本数" :value="summary.total" /></a-card>
      <a-card :bordered="false" class="summary-card"><a-statistic title="启用脚本" :value="summary.enabled" /></a-card>
      <a-card :bordered="false" class="summary-card">
        <a-statistic v-if="isAdmin" title="旧版预扣额" prefix="¥" :value="summary.reserved" :precision="6" />
        <a-statistic v-else title="当前冻结金额" :prefix="summary.escrowBalance === null ? undefined : '¥'" :value="summary.escrowBalance ?? '—'" :precision="6" />
      </a-card>
    </ConsoleSummaryGrid>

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
        class="page-alert"
        :message="'脚本「' + notice.scriptName + '」：' + notice.message"
        :description="notice.hint"
      />
      <ConsoleTableShell ref="scriptTableShell" label="脚本指令列表">
        <a-table bordered table-layout="fixed" :data-source="rows" :columns="columns" :loading="loading" :pagination="false" row-key="id" :scroll="{ x: tableScrollX }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name'">
              <div class="script-name-cell"><strong>{{ record.name }}</strong><a-tag :color="isEscrowClosing(record) ? 'orange' : record.enabled ? 'green' : 'default'">{{ isEscrowClosing(record) ? (record.escrowNeedsReconciliation ? '待人工核对' : '待结算') : record.enabled ? '启用' : '停用' }}</a-tag></div>
              <p v-if="isEscrowClosing(record)" data-escrow-settlement class="table-hint">{{ settlementHint(record) }}</p>
              <p v-if="record.description" class="table-hint">{{ record.description }}</p>
            </template>
            <span v-else-if="column.key === 'owner'">{{ formatAdminUserIdentity(record.ownerName, record.ownerId) }}</span>
            <template v-else-if="column.key === 'command'">
              <div class="long-address" data-script-long-address>
                <div class="long-address-title">
                  <strong>长地址</strong>
                  <a-button v-if="record.linkRevision && savedServerAddress" size="small" :loading="replacingLink" :onClick="pageEntry.bind(replaceLink, record, 'long')">重新生成长地址</a-button>
                  <a-button v-if="longAddress(record)" size="small" data-script-copy-address :onClick="pageEntry.bind(copyLongAddress, record)">复制长地址</a-button>
                </div>
                <code v-if="longAddress(record)">{{ longAddress(record) }}</code>
                <span class="table-hint">{{ longAddressHint(record) }}</span>
              </div>
              <div class="command-cell">
                <span v-if="record.agreementSigned === false" class="table-hint">考试模式协议未签收或已过期，无法启动。请新建脚本指令，重新签收当前协议。</span>
                <template v-else-if="isOwnScript(record)">
                  <span v-if="isScriptRunConsumed(record)" class="table-hint">一次性资格已使用（长、短命令共用）；不代表客户端已启动。</span>
                  <div class="command-group" data-script-command-group="long">
                    <div class="command-group-header">
                      <span v-if="!isScriptRunConsumed(record)" class="table-hint command-group-title">长命令</span>
                      <a-space wrap class="command-actions">
                        <a-button v-if="record.launcherAuthorization?.status === 'replacement_required'" size="small" :loading="replacingLink" :disabled="isScriptRunConsumed(record) || isEscrowClosing(record)" :onClick="pageEntry.bind(replaceLink, record, 'launcher')">重新生成长命令</a-button>
                        <a-button v-if="record.launcherAuthorization?.status !== 'replacement_required'" size="small" :onClick="pageEntry.bind(openShortAuthorization, record, 'full')" :disabled="isScriptRunConsumed(record) || isEscrowClosing(record) || (record.scheme !== 'https' && !isLocalHTTPLauncherRecord(record))">长命令授权设置</a-button>
                      </a-space>
                    </div>
                    <a-alert v-if="record.launcherAuthorization?.status === 'replacement_required'" type="warning" message="旧长命令已暂停，需重新生成" />
                    <template v-else>
                      <div class="command-variant" data-script-command-variant="long-ps1">
                        <div class="command-variant-header">
                          <span class="command-variant-label">Win10 及以上（PS1）</span>
                          <a-button size="small" data-script-copy-long-ps1 :aria-label="'复制 ' + record.name + ' 的 Win10 及以上 PS1 长命令'" :onClick="pageEntry.bind(copyCommand, record)" :disabled="!mayCopyCommand(record)">复制长命令（PS1）</a-button>
                        </div>
                        <code v-if="!isScriptRunConsumed(record)">{{ mayCopyCommand(record) ? buildScriptCommand(record) : buildScriptDownloadURL(record) || '暂无地址' }}</code>
                      </div>
                      <div v-if="!isScriptRunConsumed(record) && longHTACommand(record)" class="command-variant" data-script-command-variant="long-hta">
                        <div class="command-variant-header">
                          <span class="command-variant-label">Win7 等旧版系统（HTA）<span v-if="isPlaintextHTACommand(longHTACommand(record))" class="hta-http-badge" data-script-hta-http-badge>明文 HTTP</span></span>
                          <a-button size="small" data-script-copy-long-hta :aria-label="'复制 ' + record.name + ' 的 Win7 等旧版系统 HTA 长命令'" :onClick="pageEntry.bind(copyLongHTACommand, record)" :disabled="!mayCopyHTACommand(record)">复制长命令（HTA）</a-button>
                        </div>
                        <code>{{ longHTACommand(record) }}</code>
                        <p v-if="isPlaintextHTACommand(longHTACommand(record))" class="hta-http-hint" role="status">明文 HTTP 存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用。</p>
                      </div>
                    </template>
                    <span v-if="record.scheme === 'http' && !isLocalHTTPLauncherRecord(record)" class="table-hint">授权指令仅支持 HTTPS</span>
                  </div>
                  <div class="command-group" data-script-command-group="short">
                    <div class="command-group-header">
                      <span v-if="record.shortAuthorization?.address" class="table-hint command-group-title">短命令</span>
                      <a-space wrap class="command-actions">
                        <a-button size="small" :onClick="pageEntry.bind(openShortAuthorization, record, 'short')" :disabled="isScriptRunConsumed(record) || isEscrowClosing(record) || record.scheme !== 'https'">{{ record.shortAuthorization?.status === 'replacement_required' ? '更换短地址' : record.shortAuthorization?.address ? '短命令授权设置' : '生成短命令' }}</a-button>
                      </a-space>
                    </div>
                    <template v-if="record.shortAuthorization?.address">
                      <div class="command-variant" data-script-command-variant="short-ps1">
                        <div class="command-variant-header">
                          <span class="command-variant-label">Win10 及以上（PS1）</span>
                          <a-button size="small" data-script-copy-short-ps1 :aria-label="'复制 ' + record.name + ' 的 Win10 及以上 PS1 短命令'" :disabled="isEscrowClosing(record) || !buildScriptShortCommand(record)" :onClick="pageEntry.bind(copyShortRecordCommand, record)">复制短命令（PS1）</a-button>
                        </div>
                        <code v-if="buildScriptShortCommand(record)">{{ buildScriptShortCommand(record) }}</code>
                      </div>
                      <div v-if="shortHTACommand(record)" class="command-variant" data-script-command-variant="short-hta">
                        <div class="command-variant-header">
                          <span class="command-variant-label">Win7 等旧版系统（HTA）<span v-if="isPlaintextHTACommand(shortHTACommand(record))" class="hta-http-badge" data-script-hta-http-badge>明文 HTTP</span></span>
                          <a-button size="small" data-script-copy-short-hta :aria-label="'复制 ' + record.name + ' 的 Win7 等旧版系统 HTA 短命令'" :disabled="isEscrowClosing(record) || !shortHTACommand(record)" :onClick="pageEntry.bind(copyShortHTARecordCommand, record)">复制短命令（HTA）</a-button>
                        </div>
                        <code>{{ shortHTACommand(record) }}</code>
                        <p v-if="isPlaintextHTACommand(shortHTACommand(record))" class="hta-http-hint" role="status">明文 HTTP 存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用。</p>
                      </div>
                    </template>
                  </div>
                  <span v-if="record.launcherAuthorization" class="table-hint">长命令 · {{ shortAuthorizationStatus(record.launcherAuthorization.status) }} · {{ authorizationUsesText(record.launcherAuthorization) }}<template v-if="record.launcherAuthorization.expiresAt"> · 有效至 {{ formatDateTime(record.launcherAuthorization.expiresAt) }}</template></span>
                  <span v-if="record.shortAuthorization" class="table-hint">短命令 · {{ shortAuthorizationStatus(record.shortAuthorization.status) }} · {{ authorizationUsesText(record.shortAuthorization) }}<template v-if="record.shortAuthorization.expiresAt"> · 有效至 {{ formatDateTime(record.shortAuthorization.expiresAt) }}</template></span>
                </template>
                <span v-else class="table-hint">命令与授权仅脚本所有者可查看</span>
              </div>
            </template>
            <div v-else-if="column.key === 'billing'">
              <span>{{ scriptBillingText(record) }}</span>
              <p v-if="record.billingMode === 'escrow' && scriptEscrowBalanceText(record)" class="table-hint">当前冻结余额 ¥{{ scriptEscrowBalanceText(record) }}</p>
            </div>
            <span v-else-if="column.key === 'preset'">{{ Object.keys(record.presetParams || {}).length }} 个</span>
            <span v-else-if="column.key === 'updatedAt'">{{ formatDateTime(record.updatedAt) }}</span>
            <a-space v-else-if="column.key === 'operation'" wrap>
              <a-button type="link" style="padding: 0" :disabled="isEscrowClosing(record)" :onClick="pageEntry.bind(openEdit, record)">编辑</a-button>
              <!-- 远程自毁（2026-12-06 用户需求）：「销毁使用该脚本url激活的客户端」。
                   用户原话的语义是销毁该脚本 URL 的全部在线客户端 —— 服务端按脚本
                   下发指令，客户端在下一次心跳收到后删除自身痕迹并退出。 -->
              <a-popconfirm title="销毁使用该脚本激活的客户端？" description="在线客户端将在下一次心跳时删除自身痕迹并退出，无法撤销。" ok-text="销毁客户端" cancel-text="取消" :disabled="destroying || saving || deleting || isEscrowClosing(record)" :onConfirm="pageEntry.bind(handleDestroyClients, record)">
                <a-button type="link" danger style="padding: 0" data-script-destroy-row :disabled="destroying || saving || deleting || isEscrowClosing(record)">销毁客户端</a-button>
              </a-popconfirm>
              <a-popconfirm title="删除此脚本？" :description="record.billingMode === 'escrow' ? '删除后停止受理新请求，已受理请求结算完成后返还剩余冻结金。' : '删除成功后无法继续启动；一次性资格不会重新发放。'" ok-text="删除" cancel-text="取消" :onConfirm="pageEntry.bind(handleDelete, record)">
                <a-button type="link" danger style="padding: 0" :disabled="deleting || saving || !!activeCloseConfirmation || isEscrowClosing(record)">删除</a-button>
              </a-popconfirm>
            </a-space>
            <template v-else>{{ record[column.dataIndex] ?? '-' }}</template>
          </template>
          <template #emptyText><a-empty v-if="listReady && !loading && !readError" description="暂无脚本指令" /></template>
        </a-table>
      </ConsoleTableShell>
    </ConsolePanel>

    <a-modal v-if="modalOpen" :key="editorKey" :open="modalOpen" :title="editing ? '编辑脚本指令' : '新建脚本指令'" width="760px" ok-text="保存" cancel-text="取消" :confirm-loading="saving" :ok-button-props="{ disabled: !editing && !scriptSigned }" :closable="!saving && !activationBusy" :mask-closable="!saving && !activationBusy" :keyboard="!saving && !activationBusy" :cancel-button-props="{ disabled: saving || activationBusy }" :onOk="editorEntry.bind(handleSubmit)" :onCancel="editorEntry.bind(closeModal)" :wrap-props="{ 'aria-modal': true }">
      <div ref="modalSurface" :onInputCapture="editorEntry.guardNative" :onChangeCapture="editorEntry.guardNative" :onClickCapture="editorEntry.guardNative" :onKeydownCapture="editorEntry.guardNative">
      <a-form layout="vertical" :model="form" :disabled="saving">
        <a-form-item label="脚本名称" :html-for="fieldId('name')" required>
          <a-input :id="fieldId('name')" :value="form.name" :onUpdate:value="editorEntry.bind(setFormField, 'name')" :maxlength="80" placeholder="例如：超星答题助手" />
        </a-form-item>
        <ConsolePanel title="脚本交互设置" class="billing-panel">
          <div v-if="initialInteractionState === 'loading'" role="status" class="hint">正在读取管理员预置的交互设置…</div>
          <div v-else-if="initialInteractionState === 'error'" role="status" class="hint">
            未能读取管理员预置，请手动填写交互设置。
            <a-button v-if="!form.interactionChanged" type="link" :onClick="editorEntry.bind(loadInitialInteraction)">重试读取</a-button>
          </div>
          <a-form-item label="答题模式" :html-for="fieldId('answerMode')" required>
            <a-radio-group :id="fieldId('answerMode')" data-script-answer-mode :value="form.answerMode"
              :disabled="initialInteractionState === 'loading'" :onUpdate:value="editorEntry.bind(setInteractionField, 'answerMode')">
              <a-radio value="auto">自动答题</a-radio>
              <a-radio value="manual">手动答题</a-radio>
            </a-radio-group>
          </a-form-item>
          <a-form-item v-if="form.answerMode === 'manual'" label="答题按键" :html-for="fieldId('answerKey')" required>
            <ScriptShortcutInput :id="fieldId('answerKey')" field="answerKey" :model-value="form.answerKey" :disabled="saving || initialInteractionState === 'loading'"
              required :onUpdate:modelValue="editorEntry.bind(setInteractionField, 'answerKey')" />
          </a-form-item>
          <a-form-item v-if="form.answerMode === 'manual'" data-script-manual-answer-count label="一次答几题" :html-for="fieldId('manualAnswerCount')" required>
            <a-input-number :id="fieldId('manualAnswerCount')" :value="form.manualAnswerCount" :min="1"
              :disabled="saving || initialInteractionState === 'loading'" :onUpdate:value="editorEntry.bind(setInteractionField, 'manualAnswerCount')" />
            <p class="hint">按一次答题键处理指定题数；1–4 题同时搜题，超过 4 题时每批最多并发 4 题。</p>
          </a-form-item>
          <a-form-item label="自毁按键" :html-for="fieldId('exitKey')">
            <ScriptShortcutInput :id="fieldId('exitKey')" field="exitKey" :model-value="form.exitKey" :disabled="saving || initialInteractionState === 'loading'"
              clearable :onUpdate:modelValue="editorEntry.bind(setInteractionField, 'exitKey')" />
            <p class="hint">可留空。此处只记录按键设置，不启用客户端自毁操作。</p>
          </a-form-item>
          <a-form-item label="面板显示模式" :html-for="fieldId('panelMode')" required>
            <a-radio-group :id="fieldId('panelMode')" data-script-panel-mode :value="form.panelMode"
              :disabled="initialInteractionState === 'loading'"
              :onUpdate:value="editorEntry.bind(setInteractionField, 'panelMode')">
              <a-radio value="always">一直显示</a-radio>
              <a-radio value="hold">按下按键才显示</a-radio>
              <a-radio value="never">一直不显示</a-radio>
            </a-radio-group>
          </a-form-item>
          <a-form-item v-if="form.panelMode === 'hold'" label="显示面板按键" :html-for="fieldId('panelKey')" required>
            <ScriptShortcutInput :id="fieldId('panelKey')" field="panelKey" :model-value="form.panelKey" :disabled="saving || initialInteractionState === 'loading'"
              :hint="panelShortcutHint" required :onUpdate:modelValue="editorEntry.bind(setInteractionField, 'panelKey')" />
          </a-form-item>
          <a-form-item label="深度思考" :html-for="fieldId('deepThinking')">
            <a-switch :id="fieldId('deepThinking')" data-script-deep-thinking :checked="form.deepThinking === true"
              :disabled="saving || initialInteractionState === 'loading'"
              :onUpdate:checked="editorEntry.bind(setInteractionField, 'deepThinking')" />
            <p class="hint">开启时：脚本搜题请求会带 deepThinking，模型进行多轮推理与联网搜索，等待更久、费用更高。关闭后走普通搜题。</p>
          </a-form-item>
          <a-form-item v-if="isAdministrator" label="调试模式" :html-for="fieldId('debugMode')">
            <a-switch :id="fieldId('debugMode')" data-script-debug-mode :checked="form.debugMode"
              :onUpdate:checked="editorEntry.bind(setDebugMode)" />
            <p class="hint">开启后，原 PowerShell 窗口或 HTA 调试控制台会显示调试输出；HTA 前置异常也会弹窗提示。启动结束或失败后，交互式终端会暂停，按 Enter 键继续。重定向或非交互运行时不等待输入。</p>
          </a-form-item>
        </ConsolePanel>
        <a-form-item label="启用状态" :html-for="fieldId('enabled')"><a-switch :id="fieldId('enabled')" :checked="form.enabled" :onUpdate:checked="editorEntry.bind(setFormField, 'enabled')" /></a-form-item>
        <ConsolePanel title="脚本计费与运行" description="创建后不能切换计费模式。公网启动地址须使用 HTTPS。" class="billing-panel">
          <a-form-item label="计费模式" :html-for="fieldId('billingMode')">
            <a-select :id="fieldId('billingMode')" :value="form.billingMode" :disabled="editing || activationBusy" :onUpdate:value="editorEntry.bind(setFormField, 'billingMode')">
              <a-select-option value="escrow">冻结金模式</a-select-option>
              <a-select-option value="activation_code">一次性激活码</a-select-option>
              <a-select-option v-if="form.billingMode === 'legacy'" value="legacy">旧版脚本</a-select-option>
            </a-select>
          </a-form-item>
          <template v-if="form.billingMode === 'escrow'">
            <p v-if="escrowPolicy" class="hint">创建冻结 ¥{{ displayMicros(escrowPolicy.targetMicros) }}；再次启动最低 ¥{{ displayMicros(escrowPolicy.minimumMicros) }}；管理员倍率 {{ displayMicros(escrowPolicy.multiplierMicros) }}X。</p>
            <p v-else class="hint">冻结金政策未读取成功，请刷新后再创建。</p>
            <a-form-item label="再次启动时自动补足冻结金" :html-for="fieldId('autoTopUp')">
              <a-switch :id="fieldId('autoTopUp')" :checked="form.autoTopUp" :onUpdate:checked="editorEntry.bind(setFormField, 'autoTopUp')" />
            </a-form-item>
          </template>
          <template v-if="form.billingMode === 'activation_code'">
            <p class="hint">一条脚本只允许成功运行一次，答题倍率为 0；不冻结钱包余额。</p>
            <template v-if="!editing">
              <p v-if="form.entitlementId" role="status">已兑换，待创建。<template v-if="activationFrozenUntil">请在 {{ formatDateTime(activationFrozenUntil) }} 前创建；超时后激活码恢复未使用。</template><template v-else>未创建的资格将在兑换 30 分钟后释放。</template></p>
              <template v-else>
                <a-space wrap class="domain-settings-actions">
                  <a-popconfirm title="确认从钱包购买一次性激活码？" description="按显示价格扣除钱包余额，购买后可在购买记录找回或分享给他人。" ok-text="确认" cancel-text="取消" :onConfirm="editorEntry.bind(buyActivationCode)">
                    <a-button :loading="purchasingCode" :disabled="!canBuyActivationCode">{{ activationPrice?.enabled ? '钱包购买 ¥' + activationPrice.price : '购买暂未开放' }}</a-button>
                  </a-popconfirm>
                  <a-button :onClick="editorEntry.bind(openPurchases)">从购买记录选择</a-button>
                </a-space>
                <a-form-item label="激活码" :html-for="fieldId('activationCode')" class="billing-panel">
                  <a-input :id="fieldId('activationCode')" :value="activationCode" autocomplete="off" :maxlength="68" :disabled="activationBusy || Boolean(purchasedCode)" :onUpdate:value="editorEntry.bind(setActivationCode)" placeholder="输入激活码" />
                  <p v-if="purchasedCode" class="hint">本次购买的激活码已填入，可直接兑换；不会写入脚本参数。</p>
                </a-form-item>
                <a-button :loading="redeemingCode" :disabled="activationBusy || !activationCode" :onClick="editorEntry.bind(redeemActivationCode)">兑换创建资格</a-button>
              </template>
            </template>
          </template>
          <template v-if="form.billingMode !== 'legacy'">
            <a-form-item label="运行令牌有效期（分钟）" :html-for="fieldId('runDurationMinutes')" class="billing-panel">
              <a-input-number :id="fieldId('runDurationMinutes')" :value="form.runDurationMinutes" :onUpdate:value="editorEntry.bind(setFormField, 'runDurationMinutes')" :min="1" :max="150" :precision="0" />
            </a-form-item>
            <a-form-item label="启动被拒时在客户端提示" :html-for="fieldId('notifyOnDenied')">
              <a-switch :id="fieldId('notifyOnDenied')" :checked="form.notifyOnDenied" :onUpdate:checked="editorEntry.bind(setFormField, 'notifyOnDenied')" />
            </a-form-item>
          </template>
        </ConsolePanel>
        <!-- 跳过手机号/微信绑定校验（2026-11-17 用户需求）。
             「仅管理员可见」：showSkipBindingButton 按**角色**判断（不是视图模式）。
             只在新建时出现 —— 编辑已有脚本不涉及绑定门槛。

             为什么用 switch + popconfirm 而不是一个普通按钮：
             绕过的是合规门槛，必须让用户看到后果说明再确认；
             用 checkbox 语义（当前状态可见）比一次性按钮更不容易误触。 -->
        <ConsolePanel v-if="showSkipBindingButton && !editing" title="管理员选项" description="仅管理员可见。用于在创建脚本时跳过手机号/微信绑定校验。">
          <a-form-item label="跳过绑定校验" :html-for="fieldId('skipBinding')">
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
            <p class="hint">开启后本次创建不校验该账号是否绑定手机号和微信。普通用户看不到此开关，服务端也会按角色拒绝非管理员传入的跳过请求。</p>
          </a-form-item>
        </ConsolePanel>
        <ConsolePanel v-if="!editing" title="考试模式用户协议" class="preview-panel">
          <template v-if="scriptAgreement">
            <strong>{{ scriptAgreement.summary }}（{{ scriptAgreement.version }}）</strong>
            <pre class="script-agreement-body" tabindex="0" aria-label="用户协议正文">{{ scriptAgreement.body }}</pre>
            <p v-if="automaticExamDiagnostics" :id="fieldId('diagnostic-notice')" class="script-diagnostic-note">
              <strong>交付脚本前，请告知实际使用者。</strong>
              使用此脚本启动考试模式（含静默启动）时，若签收、运行凭据和租约均有效，客户端会按管理员策略自动向题库服务回传必要的诊断日志，不采集题目、答案或页面内容。使用者无须另行签收或手动发送，不能单独关闭回传。
            </p>
            <label><input type="checkbox" data-script-sign :checked="scriptSigned" :disabled="saving"
              :aria-describedby="automaticExamDiagnostics ? fieldId('diagnostic-notice') : undefined"
              :onChange="editorEntry.bind(setScriptSignature)" /> 我已阅读并同意此版本用户协议，签收后创建本条脚本指令</label>
          </template>
          <p v-else-if="agreementLoading" role="status">正在读取当前用户协议…</p>
          <div v-else role="alert">未能取得已发布的协议，暂时无法新建脚本。
            <a-button :onClick="editorEntry.bind(loadScriptAgreement)">重试读取</a-button>
          </div>
        </ConsolePanel>
        <ConsolePanel title="长地址" :description="longAddressHint(editingRecord)" class="preview-panel">
          <div v-if="longAddress(editingRecord)" class="command-preview"><code>{{ longAddress(editingRecord) }}</code></div>
          <p v-else-if="!editing && savedServerAddress" class="hint">服务器 {{ savedServerAddress }} · 保存后可在列表复制长地址。</p>
        </ConsolePanel>
      </a-form>
      <a-alert v-if="saveError" type="error" show-icon :message="saveError" />
      </div>
    </a-modal>
    <a-modal v-if="shortAuthorizationRecord" :open="true" :title="shortAuthorizationMode === 'full' ? '长命令授权设置' : '短命令授权设置'" width="660px" :footer="null" :closable="!shortAuthorizationBusy" :mask-closable="!shortAuthorizationBusy" :keyboard="!shortAuthorizationBusy" :onCancel="pageEntry.bind(closeShortAuthorization)" :wrap-props="{ 'aria-modal': true }">
      <div ref="shortAuthorizationSurface" :onInputCapture="pageEntry.guardNative" :onChangeCapture="pageEntry.guardNative" :onClickCapture="pageEntry.guardNative" :onKeydownCapture="pageEntry.guardNative">
        <a-alert type="info" show-icon message="同一脚本同时只允许一个客户端在线" description="长短命令共用在线名额。已有客户端在线时拒绝新接入，请先退出原客户端。命令地址即授权，请妥善保管。" />
        <a-alert v-if="isScriptRunConsumed(shortAuthorizationRecord)" type="warning" show-icon class="consumed-authorization-alert" message="一次性资格已使用（长、短命令共用）" description="不能复制命令、生成短命令或重新授权。此状态不代表客户端已启动。" />
        <p v-if="shortAuthorizationMode === 'full'" class="hint">更新授权会重新生成长命令，旧命令随即失效。更新后请重新复制。</p>
        <a-form layout="vertical" class="short-authorization-form" :disabled="shortAuthorizationBusy || isScriptRunConsumed(shortAuthorizationRecord)">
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
            <p class="short-address-preview" data-script-short-preview>完整地址：<code>{{ authorizationAddress || '填写后显示完整地址' }}</code></p>
            <p v-if="authorizationReservedError" class="form-error" role="alert">{{ authorizationReservedError }}</p>
          </template>
          <a-alert v-if="replacingShort" type="warning" message="旧地址已暂停。更换后保留原有效期和剩余次数，请重新复制。" />
          <template v-else>
          <a-form-item label="有效期" :html-for="fieldId('authorizationDurationMode')">
            <a-radio-group :id="fieldId('authorizationDurationMode')" class="authorization-mode-options" :value="shortAuthorizationForm.durationMode" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'durationMode')" button-style="solid">
              <a-radio-button value="limited">限时</a-radio-button>
              <a-radio-button value="permanent" :disabled="!authorizationAllowsForever">永久有效</a-radio-button>
              <a-radio-button value="windows">多个时段</a-radio-button>
            </a-radio-group>
            <p v-if="!authorizationAllowsForever" class="hint">管理员未允许此类命令永久有效，请设置时长或多个时段。</p>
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
              <a-input-number :id="fieldId('shortDuration')" :value="shortAuthorizationForm.durationMinutes" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'durationMinutes')" :min="1" :max="shortAuthorizationMode === 'short' ? 1440 : 525600" :precision="0" />
              <a-button size="small" :onClick="pageEntry.bind(setShortAuthorizationField, 'durationMinutes', 15)">15 分钟</a-button>
              <a-button size="small" :onClick="pageEntry.bind(setShortAuthorizationField, 'durationMinutes', 60)">1 小时</a-button>
              <a-button size="small" :onClick="pageEntry.bind(setShortAuthorizationField, 'durationMinutes', 1440)">1 天</a-button>
            </a-space>
            <p class="hint">从生效时开始计时，{{ shortAuthorizationMode === 'short' ? '最长 24 小时。' : '最长 365 天。' }}</p>
          </a-form-item>
          <a-form-item label="可使用次数" :html-for="fieldId('authorizationMaxUses')">
            <a-input-number :id="fieldId('authorizationMaxUses')" :value="shortAuthorizationForm.maxUses" :onUpdate:value="pageEntry.bind(setShortAuthorizationField, 'maxUses')" :min="0" :max="1000000" :precision="0" />
            <p class="hint">0 表示不限次数。{{ shortAuthorizationForm.durationMode === 'windows' ? '所有时段共用此次数，不会随时段重置。' : '' }}服务端成功激活会话时计 1 次；签发、兑换票据和下载不计次。计次不代表客户端已启动。</p>
          </a-form-item>
          </template>
          <p v-if="authorizationError" class="form-error" role="alert">{{ authorizationError }}</p>
        </a-form>
        <div v-if="selectedAuthorization" class="short-authorization-result">
          <a-tag :color="selectedAuthorization.status === 'active' ? 'green' : 'default'">{{ shortAuthorizationStatus(selectedAuthorization.status) }}</a-tag>
          <p class="hint">{{ authorizationUsesText(selectedAuthorization) }}<template v-if="selectedAuthorization.windows?.length"> · 已设置 {{ selectedAuthorization.windows.length }} 个时段，共用次数</template><template v-else-if="selectedAuthorization.startsAt"> · 生效于 {{ formatDateTime(selectedAuthorization.startsAt) }}</template><template v-if="selectedAuthorization.expiresAt"> · 有效至 {{ formatDateTime(selectedAuthorization.expiresAt) }}</template><template v-else> · 永久有效</template></p>
          <div v-if="selectedPS1Command" class="command-variant auth-command-variant" data-script-auth-variant="ps1">
            <div class="command-variant-header">
              <span class="command-variant-label">Win10 及以上（PS1）</span>
              <a-button size="small" data-script-auth-copy-ps1 :disabled="isScriptRunConsumed(shortAuthorizationRecord)" :onClick="pageEntry.bind(copyShortCommand)">{{ shortAuthorizationMode === 'short' ? '复制短命令（PS1）' : '复制长命令（PS1）' }}</a-button>
            </div>
            <code class="short-command">{{ selectedPS1Command }}</code>
          </div>
          <div v-if="selectedHTACommand" class="command-variant auth-command-variant" data-script-auth-variant="hta">
            <div class="command-variant-header">
              <span class="command-variant-label">Win7 等旧版系统（HTA）<span v-if="isPlaintextHTACommand(selectedHTACommand)" class="hta-http-badge" data-script-hta-http-badge>明文 HTTP</span></span>
              <a-button size="small" data-script-auth-copy-hta :disabled="isScriptRunConsumed(shortAuthorizationRecord)" :onClick="pageEntry.bind(copyShortHTACommand)">{{ shortAuthorizationMode === 'short' ? '复制短命令（HTA）' : '复制长命令（HTA）' }}</a-button>
            </div>
            <code class="short-command">{{ selectedHTACommand }}</code>
            <a-alert
              v-if="isPlaintextHTACommand(selectedHTACommand)"
              type="warning"
              show-icon
              role="alert"
              class="hta-http-modal-alert"
              message="当前 HTA 命令使用明文 HTTP，存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用。"
            />
          </div>
        </div>
        <a-space wrap class="short-authorization-actions">
          <a-button :disabled="shortAuthorizationBusy" :onClick="pageEntry.bind(closeShortAuthorization)">关闭</a-button>
          <a-button v-if="['active', 'scheduled', 'paused'].includes(selectedAuthorization?.status)" danger :disabled="isScriptRunConsumed(shortAuthorizationRecord)" :loading="shortAuthorizationBusy" :onClick="pageEntry.bind(saveShortAuthorization, false)">撤销授权</a-button>
          <template v-if="replacingShort">
            <a-button :disabled="!selectedAuthorizationFormat || isScriptRunConsumed(shortAuthorizationRecord)" :loading="replacingLink" :onClick="pageEntry.bind(replaceLink, shortAuthorizationRecord, 'short')">随机重新生成</a-button>
            <a-button type="primary" :disabled="!authorizationAddress || !!authorizationReservedError || isScriptRunConsumed(shortAuthorizationRecord)" :loading="replacingLink" :onClick="pageEntry.bind(replaceLink, shortAuthorizationRecord, 'short', true)">更换为填写的地址</a-button>
          </template>
          <a-button v-else type="primary" :disabled="isScriptRunConsumed(shortAuthorizationRecord)" :loading="shortAuthorizationBusy" :onClick="pageEntry.bind(saveShortAuthorization, true)">{{ ['active', 'scheduled', 'paused'].includes(selectedAuthorization?.status) ? '更新授权' : shortAuthorizationMode === 'short' ? '生成短命令' : '启用授权' }}</a-button>
        </a-space>
      </div>
    </a-modal>
    <ScriptActivationPurchases v-if="purchasesOpen" :key="principal()" :can-use="canAct" @close="purchasesOpen = false" @use="usePurchasedCode" />
    <a-modal v-if="activeCloseConfirmation" :open="true" title="客户端正在运行，仍要关闭脚本？" ok-text="确认关闭" cancel-text="取消" :ok-button-props="{ danger: true }" :mask-closable="false" :onOk="pageEntry.bind(confirmActiveScriptClose)" :onCancel="pageEntry.bind(cancelActiveScriptClose)" :wrap-props="{ 'aria-modal': true }">
      <p>立即吊销令牌并通知客户端退出，等已受理请求结清后返还余额。</p>
    </a-modal>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useId, watch } from 'vue'
import { onBeforeRouteLeave, useRoute } from 'vue-router'
import { message } from 'ant-design-vue'
import { UploadOutlined } from '@ant-design/icons-vue'
import { getCurrentUserLogoutEpoch, getStoredCurrentUser, isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { useUnsavedDraft } from '@/utils/useUnsavedDraft'
import { isWebAgreementRelease } from '@/api/WebAgreementApi'
import { replaceScriptLink, getScriptCreationAgreement, createScript, deleteScript, destroyScriptClients, destroyAllScriptClients, getCurrentUser, getScripts, getScriptInteractionDefaults, updateScriptInteractionDefaults, getScriptDomainFormats, getScriptDomainSettings, getScriptVersions, deleteScriptUploadRecord, clearScriptUploadHistory, updateScript, updateScriptDomainSettings, uploadScriptVersion, getScriptEscrowPolicy, updateScriptEscrowPolicy, getScriptActivationCodePrice, updateScriptActivationCodePrice, purchaseScriptActivationCode, redeemScriptActivationCode, configureScriptShortAuthorization, configureScriptLauncherAuthorization } from '@/api/TikuComponentApi'
import { isRedeemableScriptCode, isScriptRunConsumed, isLocalHTTPLauncherRecord, buildScriptBillingText, buildScriptCommand, buildScriptShortCommand, buildScriptHTACommand, buildScriptShortHTACommand, isPlaintextHTACommand, buildScriptDownloadURL, buildScriptListParams, normalizeScriptRecord, normalizeScriptRows } from '@/utils/scriptManagementHelpers.mjs'
import { collectScriptRevokeNotices, scriptNoticeAlertType } from '@/utils/scriptRevokeNotice.mjs'
import { shouldShowSkipBindingButton, buildCreateScriptPayload, buildSkipBindingConfirmText } from '@/utils/scriptSkipBinding.mjs'
import { normalizeScriptServerAddress, readScriptLongAddress, parseScriptDomainFormat, buildScriptDomainFromFormat, splitScriptDomainForFormat, isBuiltinScriptHostReserved } from '@/utils/scriptDomainFormats.mjs'
import { validateScriptAuthorizationWindows } from '@/utils/scriptAuthorizationWindows.mjs'
import { describeScriptAdminAction, describeScriptUploadGate, validateScriptUploadFile } from '@/utils/scriptUploadGate.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'
import ScriptActivationPurchases from './ScriptActivationPurchases.vue'
import OrdinaryNativePreset from './OrdinaryNativePreset.vue'
import ScriptShortcutInput from './ScriptShortcutInput.vue'
import { buildScriptDebugParameters, buildScriptInteractionParameters, isManualAnswerCount, scriptInteractionFromParameters, validateScriptInteraction } from '@/utils/scriptInteraction.mjs'
import { scriptPurchaseIntent, clearScriptPurchaseIntent } from '@/utils/scriptPurchaseIntent.mjs'

defineOptions({ name: 'ScriptManagement' })

const route = useRoute()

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
const shortAuthorizationRecord = ref(null), shortAuthorizationBusy = ref(false), shortAuthorizationSurface = ref(null)
const replacingLink = ref(false)
const shortAuthorizationMode = ref('short')
const replacingShort = computed(() => shortAuthorizationMode.value === 'short' && shortAuthorizationRecord.value?.shortAuthorization?.status === 'replacement_required')
const selectedAuthorization = computed(() => shortAuthorizationRecord.value?.[shortAuthorizationMode.value === 'full' ? 'launcherAuthorization' : 'shortAuthorization'])
let authorizationWindowKey = 0
const emptyAuthorizationWindow = () => ({ key: ++authorizationWindowKey, startsAt: '', expiresAt: '' })
const emptyAuthorizationForm = () => ({ address: '', domainFormat: '', slot: '', durationMode: 'limited', durationMinutes: 5, startMode: 'immediate', startsAt: '', maxUses: 1, windows: [emptyAuthorizationWindow()] })
const shortAuthorizationForm = reactive(emptyAuthorizationForm())
const authorizationError = ref('')
const DEFAULT_RESERVED_SHORT_PREFIXES = Object.freeze(['api', 'adapter-service', 'sqp', 'health', 'healthz', 'readyz', 'metrics', 'assets', 'static', 'dist', 'css', 'js', 'img', 'fonts', 'adapter', 'favicon.ico', 'index.html', 'theme-init.js'])
const reservedShortPrefixes = ref([...DEFAULT_RESERVED_SHORT_PREFIXES])
const authorizationAddress = computed(() => {
  if (selectedAuthorizationFormat.value) return normalizeShortAuthorizationAddress(buildScriptDomainFromFormat(selectedAuthorizationFormat.value, shortAuthorizationForm.slot))
  return ''
})
const allowFullNeverExpire = ref(true), allowShortNeverExpire = ref(false), allowHtaHttp = ref(false)
const savedExpiryPolicy = ref('true:false:false')
const savedAllowHtaHttp = ref(false)
const authorizationAllowsForever = computed(() => shortAuthorizationMode.value === 'full' ? allowFullNeverExpire.value : allowShortNeverExpire.value)
const selectedPS1Command = computed(() => {
  const record = shortAuthorizationRecord.value
  if (!record || !isOwnScript(record)) return ''
  return shortAuthorizationMode.value === 'full' ? buildScriptCommand(record) : buildScriptShortCommand(record)
})
const selectedHTACommand = computed(() => {
  const record = shortAuthorizationRecord.value
  if (!record || !isOwnScript(record)) return ''
  return shortAuthorizationMode.value === 'full' ? longHTACommand(record) : shortHTACommand(record)
})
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
const revokeNotices = computed(() => collectScriptRevokeNotices(rows.value))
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
// 只影响**新建**：编辑已有脚本不涉及绑定门槛，所以按钮也只在新建时显示。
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
const summary = reactive({ total: 0, enabled: 0, reserved: 0, escrowBalance: null })
const serverAddress = ref(''), savedServerAddress = ref('')
const normalizedServerAddress = computed(() => normalizeScriptServerAddress(serverAddress.value))
const serverAddressError = computed(() => {
  if (!isAdmin.value) return ''
  if (normalizedServerAddress.value === null) return '请填写域名或 IP，可带端口，不能包含路径、凭据、通配符或查询参数。默认使用 HTTPS，HTTP 仅限本机或局域网 IP。'
  if (!normalizedServerAddress.value && savedServerAddress.value) return '已设置的长地址服务器地址不能为空。'
  return ''
})
const domainText = ref('')
const reservedSiteHosts = ref([])
const fallbackAllowed = ref(false)
const deniedDomainText = ref('')
const domainReady = ref(false)
const domainSaving = ref(false)
// 诉求 ④：`domainAllowWildcard` 已删除（泛域名可用性由列表内容表达）。
const domainError = ref('')
// 保存按钮的 dirty 判据：只有内容真的变了才允许保存，避免「点了一下但什么都没改」的无效往返。
const domainSavedText = ref('')
const deniedDomainSavedText = ref('')
const domainDirty = computed(() => normalizedServerAddress.value !== savedServerAddress.value
  || domainText.value.trim() !== domainSavedText.value.trim()
  || deniedDomainText.value.trim() !== deniedDomainSavedText.value.trim()
  || savedExpiryPolicy.value !== `${allowFullNeverExpire.value}:${allowShortNeverExpire.value}:${allowHtaHttp.value}`)
// Only short addresses use the administrator's templates.
const domainFormats = ref([])
const scriptAdminAction = describeScriptAdminAction()
const escrowPolicy = ref(null), activationPrice = ref(null), policyError = ref('')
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
  { title: '版本号', dataIndex: 'version' },
  { title: '上传时间', dataIndex: 'uploadedAt' },
  { title: '上传用户', dataIndex: 'uploader' },
  { title: '操作', key: 'operation' },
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
const canBuyActivationCode = computed(() => modalOpen.value && !editing.value && form.billingMode === 'activation_code'
  && !saving.value && !activationBusy.value && !purchasedCode.value && !form.entitlementId
  && (purchaseUncertain.value || activationPrice.value?.enabled === true))

const emptyForm = () => ({ id: undefined, name: '', enabled: true, parameterSnapshot: {}, interactionChanged: false, manualAnswerCountEdited: false, debugMode: false, ...scriptInteractionFromParameters(), billingMode: 'escrow', entitlementId: undefined, autoTopUp: false, runDurationMinutes: 150, notifyOnDenied: false })
const form = reactive(emptyForm())
const initialInteractionState = ref('')
const adminInteraction = ref(scriptInteractionFromParameters())
const adminInteractionSaved = shallowRef(null)
const adminInteractionBusy = ref(false)
const adminInteractionError = ref('')
const baseInteractionFields = ['answerMode', 'answerKey', 'exitKey', 'panelMode', 'panelKey']
const panelShortcutHint = '录制组合键时先按修饰键，再按主键。使用时按住整组键显示面板，松开任一键即收起。'
const interactionFields = [...baseInteractionFields, 'manualAnswerCount', 'deepThinking']
const adminInteractionDirty = computed(() => adminInteractionSaved.value &&
  interactionFields.some(name => adminInteraction.value[name] !== adminInteractionSaved.value[name]))
const managedInteraction = computed(() => !editing.value || form.interactionChanged ||
  (isAdministrator.value && form.debugMode !== (form.parameterSnapshot?.['script.ui.debugMode'] === true)))
const parameters = computed(() => {
  const snapshot = managedInteraction.value && form.answerMode
    ? buildScriptInteractionParameters(form.parameterSnapshot, form, {
        preserveLegacyManualAnswerCount: Boolean(editing.value) && !form.manualAnswerCountEdited,
      }) : form.parameterSnapshot
  return isAdministrator.value ? buildScriptDebugParameters(snapshot, form.debugMode) : snapshot
})
const draft = useUnsavedDraft(form, { focusTriggerAfterClose: false })
const editingRecord = computed(() => editing.value ? rows.value.find(item => item.id === form.id) : null)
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
const columns = computed(() => [
  { title: '脚本', key: 'name', dataIndex: 'name', width: 220 },
  ...(isAdmin.value ? [{ title: '用户', key: 'owner', dataIndex: 'ownerName', width: 150 }] : []),
  { title: '地址、命令与授权', key: 'command', dataIndex: 'command', width: commandColumnWidth.value },
  { title: '预置参数', key: 'preset', dataIndex: 'preset', width: 100 },
  { title: '答题计费', key: 'billing', dataIndex: 'billing', width: 180 },
  { title: '更新时间', key: 'updatedAt', dataIndex: 'updatedAt', width: 150 },
  // 宽度 200 是给三个按钮（编辑 / 销毁客户端 / 删除）留位：130 会让最长的
  // 「销毁客户端」折行，操作列在窄屏下更易错点。
  { title: '操作', key: 'operation', dataIndex: 'operation', width: 200 },
])
const tableScrollX = computed(() => sumTableColumnWidths(columns.value))

function resetForm(record) {
  const fields = emptyForm()
  if (record) {
    const normalized = normalizeScriptRecord(record)
    for (const name of Object.keys(fields)) if (Object.hasOwn(normalized, name)) fields[name] = normalized[name]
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

function setFormField(name, value) {
  if (!editorEntry.value.isCurrent() || saving.value || !Object.hasOwn(form, name) || name === 'entitlementId') return
  if (name === 'billingMode') {
    if (editing.value || activationBusy.value || !['escrow', 'activation_code'].includes(value)) return
  }
  form[name] = value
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
function setAllowHtaHttp(value) {
  if (!canAct() || !isAdmin.value || !domainReady.value || domainSaving.value) return
  domainRevision++
  allowHtaHttp.value = Boolean(value)
  domainError.value = ''
}
function handleAllowHtaHttpToggle(checked) {
  if (!checked) setAllowHtaHttp(false)
}

const scriptAgreement = shallowRef(null), scriptSigned = ref(false), agreementLoading = ref(false)
// Older notices also use v1.0 and retain their original diagnostic choices.
const automaticExamDiagnostics = computed(() => {
  const notice = scriptAgreement.value
  return notice?.version === 'v1.0' && notice.summary === '用户协议与必要运行日志告知' &&
    (notice.content_hash === '6a855f29b3c3fcbf05f517d721493baeff46d5251a840de76a1014ab382aa4d3' ||
      notice.content_hash === '3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0' ||
      notice.content_hash === '30c6544c1425ede959e7ce6f5611990a67e7f2c83665e0b6f328d8c567caa305')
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
  purchasesOpen.value = false
  if (!modalOpen.value) startEditor()
  if (editing.value) return
  form.billingMode = 'activation_code'; form.entitlementId = undefined
  activationCode.value = code; purchasedCode.value = true; activationFrozenUntil.value = null
}
function openEdit(record) { if (rows.value.includes(record)) startEditor(record) }
function retireEditor() {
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

function extractSummary(response, dataRows) {
  const source = response?.data?.summary || {}
  summary.total = Number(source.total ?? dataRows.length) || 0
  summary.enabled = Number(source.enabled ?? dataRows.filter((row) => row.enabled).length) || 0
  summary.reserved = Number(source.reserved ?? source.reservedAmount ?? dataRows.reduce((sum, row) => sum + row.reservedFee, 0)) || 0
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

const scriptListBusy = () => loading.value || deleting.value || destroying.value || saving.value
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

async function loadScripts({ quiet = false } = {}) {
  if (!canAct()) return
  const owns = captureOwner(), ticket = ++readTicket
  const scope = buildScriptListParams(isAdmin.value)
  const current = () => owns() && ticket === readTicket && (!quiet || !scriptListBusy())
  if (!quiet) {
    loading.value = true; readError.value = ''
    summary.escrowBalance = null
    if (!isAdmin.value) void loadFrozenAmount(String(currentUser.value.id), current)
  }
  try {
    const response = await getScripts(scope)
    if (!current()) return
    const data = response?.data
    // A malformed success response (for example from an upstream proxy)
    // must not be mistaken for an authoritative empty list.
    if (response?.status !== 200 || !Array.isArray(Array.isArray(data) ? data : data?.items ?? data?.records ?? data?.rows)) {
      if (!quiet) readError.value = response?.status === 403 ? '无权限查看脚本列表。请核对当前账号。' : '加载脚本列表失败，请重试。'
      return
    }
    const normalized = normalizeScriptRows(response)
    if (quiet) {
      if (!normalized.every(row => Number.isSafeInteger(Number(row.id)) && Number(row.id) > 0)) return
      const existing = new Map(rows.value.map(row => [row.id, row]))
      rows.value = normalized.map(row => {
        const before = existing.get(row.id)
        return before && JSON.stringify(before) === JSON.stringify(row) ? before : row
      })
      if (!isAdmin.value) void loadFrozenAmount(String(currentUser.value.id), current)
    } else rows.value = normalized
    readError.value = ''
    extractSummary(response, normalized)
    listReady.value = true
  } catch {
    if (!quiet && current()) readError.value = '加载脚本列表失败，请重试。'
  } finally {
    if (!quiet && current()) loading.value = false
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
  const key = secureIntentKey('script-create-')
  retry = { signature, key }
  return key
}
function scriptErrorCode(error) {
  return String(error?.response?.data?.code || error?.data?.code || '')
}
function setActivationCode(value) {
  if (!editorEntry.value.isCurrent() || editing.value || activationBusy.value || purchasedCode.value || form.billingMode !== 'activation_code') return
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
    message.success('购买成功，请兑换创建资格。')
  } catch (error) {
    if (owns()) showActivationPurchaseFailure(error)
  } finally {
    if (owns()) purchasingCode.value = false
  }
}
async function redeemActivationCode() {
  const owns = editorEntry.value.isCurrent, code = activationCode.value.trim()
  if (!owns() || editing.value || form.billingMode !== 'activation_code' || saving.value || activationBusy.value || form.entitlementId) return
  if (!isRedeemableScriptCode(code)) return message.warning('请输入有效激活码。')
  redeemingCode.value = true
  try {
    const response = await redeemScriptActivationCode({ code })
    if (!owns()) return
    const id = Number(response?.data?.id)
    if (response?.status !== 200 || !Number.isSafeInteger(id) || id <= 0 || response?.data?.scriptId) {
      message.error('未取得可用的创建资格，请确认激活码状态。'); return
    }
    form.entitlementId = id; activationCode.value = ''; purchasedCode.value = false
    activationFrozenUntil.value = response.data.frozenUntil || null
    message.success('已兑换一次脚本创建资格。')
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
  if (!editorEntry.value.isCurrent()) return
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
  ['SCRIPT_LAUNCHER_HTTPS_REQUIRED', '请使用 HTTPS 打开此页面后重试。'],
])

// Use only known codes and statuses. The response's free-form text may contain private data.
function describeScriptSaveFailure(error, isEditing) {
  const response = error?.response ?? error
  const { status, data } = response ?? {}
  if (Number.isInteger(status) && status >= 400 && status < 500) {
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
  if (managedInteraction.value) {
    const error = validateScriptInteraction(form)
    if (error) return message.warning(error)
  }
  // 跳过绑定校验（2026-11-17）：只在新建时生效。
  //
  // 二次确认由模板里的 a-popconfirm 承担（与页面其它危险操作同一交互范式），
  // 用户点「仍然跳过」后才会把 skipBindingCheck 置真再来调用本函数。
  // 这里不再弹窗 —— 嵌套 confirm 会让「取消」出现在两个层级，用户分不清。
  const requestSkipBinding = !editing.value && skipBindingCheck.value && showSkipBindingButton.value
  // buildCreateScriptPayload 负责「只有显式 true 才写字段」，
  // 并清掉可能残留的脏值（上一次勾过、这次取消）。
  const payload = buildCreateScriptPayload({
    name: form.name.trim(),
    enabled: form.enabled,
    ...(managedInteraction.value ? { parameters: parameters.value } : {}),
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
      if (!isEditing && !escrowPolicy.value) return message.warning('请刷新并确认当前冻结金政策。')
      payload.autoTopUp = form.autoTopUp === true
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
    const response = isEditing ? await updateScript(payload) : await createScript(payload, createRetryKey(payload))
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
    if (!isEditing) retry = null
    draft.savedConfigSnapshot.value = sentSnapshot
    const sameDraft = draft.currentConfigSnapshot.value === sentSnapshot
    if (sameDraft) retireEditor()
    message.success(isEditing ? '脚本已更新' : '脚本已创建')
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
      if (count > 0) message.success(`已向 ${count} 个在线客户端下达自毁指令，客户端将在下一次心跳时删除自身痕迹并退出。`)
      else message.info('当前没有需要销毁的在线客户端。')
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
    await loadScripts()
  } catch (error) {
    if (owns()) showScriptCloseFailure(record, error, owns)
  } finally { if (owns()) deleting.value = false }
}

function longAddress(record) {
  if (!record || (!isAdmin.value && !isOwnScript(record))) return ''
  return readScriptLongAddress(record, savedServerAddress.value)
}
function longAddressHint(record) {
  if (record?.longAddressPaused && savedServerAddress.value) return '旧长地址已暂停，请重新生成。'
  const address = record ? longAddress(record) : savedServerAddress.value
  if (address) return '登录后只读查询脚本状态，不含启动凭据。' + (address.startsWith('http://') ? 'HTTP 未加密，仅限可信网络。' : '')
  if (record?.longAddress || savedServerAddress.value) return '未能确认当前长地址，请刷新列表。'
  return isAdmin.value ? '请先在「脚本地址设置」填写长地址服务器地址。' : '请联系管理员设置长地址服务器地址。'
}
async function replaceLink(record, kind, manual = false) {
  if (!canAct() || replacingLink.value || !rows.value.includes(record) || !record.linkRevision) return
  if (kind !== 'long' && (!isOwnScript(record) || isScriptRunConsumed(record) || isEscrowClosing(record))) return
  if (kind === 'short' && (!selectedAuthorizationFormat.value || (manual === true && !authorizationAddress.value))) return
  const owns = captureOwner()
  if (kind === 'long' && record.longAddress && !window.confirm('更换后原长地址立即失效，确认重新生成？')) return
  replacingLink.value = true
  try {
    const data = { kind, revision: record.linkRevision }
    if (kind === 'short') {
      if (domainFormatOptions.value.length) data.domainFormat = shortAuthorizationForm.domainFormat
      if (manual === true) data.address = authorizationAddress.value
    }
    const res = await replaceScriptLink(record.id, data)
    if (!owns()) return
    if (res.status !== 200) { message.error(res.message || '更换失败，请刷新后重试'); return }
    if (kind === 'short') closeShortAuthorization(true)
    await loadScripts()
    if (owns()) message.success('已更换，请重新复制。原有效期和使用次数未改变。')
  } catch { if (owns()) message.error('无法确认更换结果，请刷新核对') }
  finally { if (owns()) replacingLink.value = false }
}

function copyLongAddress(record) {
  if (!canAct() || !rows.value.includes(record)) return
  return copyText(longAddress(record), '长地址')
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

function mayCopyCommand(record) {
  return isOwnScript(record) && !isEscrowClosing(record) && Boolean(buildScriptCommand(record))
    && (!record.launcherAuthorization || ['active', 'scheduled', 'paused'].includes(record.launcherAuthorization.status))
}
function mayCopyHTACommand(record) {
  return isOwnScript(record) && !isEscrowClosing(record) && Boolean(buildScriptHTACommand(record, { allowHttp: allowHtaHttp.value }))
    && (!record.launcherAuthorization || ['active', 'scheduled', 'paused'].includes(record.launcherAuthorization.status))
}
function longHTACommand(record) {
  return mayCopyHTACommand(record) ? buildScriptHTACommand(record, { allowHttp: allowHtaHttp.value }) : ''
}
function shortHTACommand(record) {
  if (!isOwnScript(record) || isEscrowClosing(record)) return ''
  return buildScriptShortHTACommand(record, { allowHttp: allowHtaHttp.value })
}
function isOwnScript(record) { return Boolean(currentUser.value?.id) && String(record?.ownerId ?? '') === String(currentUser.value.id) }
function copyCommand(record) {
  if (rows.value.includes(record) && mayCopyCommand(record)) return copyText(buildScriptCommand(record))
}
function copyLongHTACommand(record) {
  if (!canAct() || !rows.value.includes(record)) return
  const command = longHTACommand(record)
  if (command) return copyText(command, 'HTA 命令', isPlaintextHTACommand(command))
}
function copyShortRecordCommand(record) {
  if (!canAct() || !rows.value.includes(record) || !isOwnScript(record) || isEscrowClosing(record)) return
  const command = buildScriptShortCommand(record)
  if (command) return copyText(command)
}
function copyShortHTARecordCommand(record) {
  if (!canAct() || !rows.value.includes(record)) return
  const command = shortHTACommand(record)
  if (command) return copyText(command, 'HTA 命令', isPlaintextHTACommand(command))
}
function shortAuthorizationStatus(status) { return ({ replacement_required: '已暂停，需更换或重新生成', active: '已启用', scheduled: '待生效', paused: '等待下一时段', consumed: '不可再次启动', used: '已使用', exhausted: '次数已用完', expired: '已过期', disabled: '已撤销' })[status] || '未启用' }
function authorizationUsesText(grant) { return Number(grant?.maxUses) > 0 ? `入口已计 ${Number(grant.usedCount) || 0} / ${grant.maxUses} 次` : `入口已计 ${Number(grant?.usedCount) || 0} 次 · 不限次数` }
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
function openShortAuthorization(record, mode = 'short') {
  const schemeAllowed = record.scheme === 'https' || (mode === 'full' && isLocalHTTPLauncherRecord(record))
  if (!canAct() || shortAuthorizationBusy.value || !rows.value.includes(record) || !isOwnScript(record) || isScriptRunConsumed(record) || isEscrowClosing(record) || !schemeAllowed) return
  shortAuthorizationMode.value = mode === 'full' ? 'full' : 'short'
  const grant = record[shortAuthorizationMode.value === 'full' ? 'launcherAuthorization' : 'shortAuthorization']
  const permanent = !grant?.expiresAt && authorizationAllowsForever.value && (Boolean(grant) || shortAuthorizationMode.value === 'full')
  const durationMinutes = grant?.expiresAt ? Math.min(shortAuthorizationMode.value === 'full' ? 525600 : 1440, Math.max(1, Math.ceil((Date.parse(grant.expiresAt) - Math.max(Date.now(), Date.parse(grant.startsAt) || 0)) / 60000))) : (permanent ? 0 : 5)
  Object.assign(shortAuthorizationForm, { durationMode: grant?.windows?.length ? 'windows' : permanent ? 'permanent' : 'limited', durationMinutes, startMode: grant?.startsAt ? 'scheduled' : 'immediate', startsAt: localDateTimeInput(grant?.startsAt), maxUses: grant?.maxUses ?? (shortAuthorizationMode.value === 'full' ? 0 : 1), windows: grant?.windows?.length ? grant.windows.map(window => ({ ...emptyAuthorizationWindow(), startsAt: localDateTimeInput(window.startsAt), expiresAt: localDateTimeInput(window.expiresAt), startsAtSource: window.startsAt, expiresAtSource: window.expiresAt })) : [emptyAuthorizationWindow()] })
  restoreShortAddress(record.shortAuthorization?.address || '')
  authorizationError.value = ''
  shortAuthorizationRecord.value = record
}
function closeShortAuthorization(force = false) {
  if (shortAuthorizationBusy.value && force !== true) return
  hidePrivate(shortAuthorizationSurface.value)
  shortAuthorizationRecord.value = null; shortAuthorizationBusy.value = false
  Object.assign(shortAuthorizationForm, emptyAuthorizationForm())
  authorizationError.value = ''
}
function setShortAuthorizationField(field, value) {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || !Object.hasOwn(shortAuthorizationForm, field)) return
  if (field === 'durationMode') {
    if (!['limited', 'permanent', 'windows'].includes(value) || (value === 'permanent' && !authorizationAllowsForever.value)) return
    if (value === 'limited' && !(Number(shortAuthorizationForm.durationMinutes) > 0)) shortAuthorizationForm.durationMinutes = 5
  }
  if (field === 'startMode' && !['immediate', 'scheduled'].includes(value)) return
  if (field === 'windows') return
  if (field === 'domainFormat' && !authorizationDomainFormats.value.some(format => format.raw === value)) return
  if (field === 'address') { restoreShortAddress(String(value || '')); authorizationError.value = ''; return }
  shortAuthorizationForm[field] = value
  if (field === 'durationMinutes') shortAuthorizationForm.durationMode = Number(value) === 0 && authorizationAllowsForever.value ? 'permanent' : 'limited'
  if (field === 'startsAt') shortAuthorizationForm.startMode = value ? 'scheduled' : 'immediate'
  authorizationError.value = ''
}
function addAuthorizationWindow() {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || shortAuthorizationForm.windows.length >= 32) return
  shortAuthorizationForm.windows.push(emptyAuthorizationWindow()); authorizationError.value = ''
}
function removeAuthorizationWindow(index) {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || shortAuthorizationForm.windows.length <= 1 || !Number.isInteger(index) || index < 0 || index >= shortAuthorizationForm.windows.length) return
  shortAuthorizationForm.windows.splice(index, 1); authorizationError.value = ''
}
function setAuthorizationWindowField(index, field, value) {
  if (!canAct() || !shortAuthorizationRecord.value || isScriptRunConsumed(shortAuthorizationRecord.value) || shortAuthorizationBusy.value || !Number.isInteger(index) || !shortAuthorizationForm.windows[index] || !['startsAt', 'expiresAt'].includes(field)) return
  shortAuthorizationForm.windows[index][field] = String(value || '')
  shortAuthorizationForm.windows[index][field + 'Source'] = ''
  authorizationError.value = ''
}
async function saveShortAuthorization(enabled) {
  const record = shortAuthorizationRecord.value
  if (!canAct() || shortAuthorizationBusy.value || !rows.value.includes(record) || !isOwnScript(record) || isScriptRunConsumed(record)) return
  const permanent = shortAuthorizationForm.durationMode === 'permanent'
  const multiple = shortAuthorizationForm.durationMode === 'windows'
  const durationMinutes = permanent ? 0 : Number(shortAuthorizationForm.durationMinutes)
  const maxUses = Number(shortAuthorizationForm.maxUses), full = shortAuthorizationMode.value === 'full'
  const scheduled = shortAuthorizationForm.startMode === 'scheduled'
  const startsAt = scheduled && shortAuthorizationForm.startsAt ? new Date(shortAuthorizationForm.startsAt) : null
  if (enabled && !full && !authorizationAddress.value) { authorizationError.value = '请填写有效的 HTTPS 短地址：选择格式后填写子域名或路径。'; return }
  if (enabled && !full && authorizationReservedError.value) return
  const checkedWindows = multiple ? validateScriptAuthorizationWindows(shortAuthorizationForm.windows.map(window => ({ startsAt: window.startsAtSource || window.startsAt, expiresAt: window.expiresAtSource || window.expiresAt })), { maxDurationMinutes: full ? 525600 : 1440 }) : null
  if (enabled && checkedWindows?.error) { authorizationError.value = checkedWindows.error; return }
  if (enabled && ((!multiple && ((!permanent && (!Number.isSafeInteger(durationMinutes) || durationMinutes < 1 || durationMinutes > (full ? 525600 : 1440))) || (permanent && !authorizationAllowsForever.value) || (scheduled && !startsAt) || (startsAt && (Number.isNaN(startsAt.getTime()) || startsAt.getTime() > Date.now() + 365 * 86400000)))) || !Number.isSafeInteger(maxUses) || maxUses < 0 || maxUses > 1000000)) { authorizationError.value = '请填写有效的授权时间与使用次数，生效时间不晚于未来 365 天。'; message.warning(authorizationError.value); return }
  const payload = enabled ? { enabled: true, ...(!full ? { address: authorizationAddress.value } : {}), ...(multiple ? { windows: checkedWindows.windows } : { durationMinutes, startsAt: startsAt?.toISOString() || null }), maxUses } : { enabled: false }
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
      record.htaCommand = response.data.htaCommand || ''
      if (response.data.address) record.downloadUrl = response.data.address
    } else restoreShortAddress(response.data.address || authorizationAddress.value)
    message.success(enabled ? '命令授权已更新，请使用新的指令。' : '命令授权已撤销')
  } catch (error) {
    if (current()) { authorizationError.value = error?.response?.data?.message || '命令授权结果未确认，请刷新核对。'; message.error(authorizationError.value) }
  } finally { if (current()) shortAuthorizationBusy.value = false }
}
function copyShortCommand() {
  const record = shortAuthorizationRecord.value
  if (!canAct() || !isOwnScript(record)) return
  const command = shortAuthorizationMode.value === 'full' ? buildScriptCommand(record) : buildScriptShortCommand(record)
  if (!command) return message.warning('当前命令已失效，请刷新或重新授权。')
  return copyText(command)
}
function copyShortHTACommand() {
  const record = shortAuthorizationRecord.value
  if (!canAct() || !isOwnScript(record)) return
  const command = shortAuthorizationMode.value === 'full' ? longHTACommand(record) : shortHTACommand(record)
  if (!command) return message.warning('当前 HTA 命令已失效，请刷新或重新授权。')
  return copyText(command, 'HTA 命令', isPlaintextHTACommand(command))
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
  allowHtaHttp.value = savedAllowHtaHttp.value = policy.allowHtaHttp === true
  savedExpiryPolicy.value = `${allowFullNeverExpire.value}:${allowShortNeverExpire.value}:${allowHtaHttp.value}`
  domainReady.value = true
}

async function loadDomainSettings() {
  if (!canAct() || !isAdmin.value || domainSaving.value || (domainReady.value && domainDirty.value)) return
  const owns = captureOwner(), ticket = ++domainRevision
  try {
    const response = await getScriptDomainSettings()
    if (!owns() || ticket !== domainRevision) return
    const policy = response?.data
    const origin = normalizeScriptServerAddress(policy?.serverAddress ?? '')
    if (response?.status !== 200 || origin === null || !Array.isArray(policy?.domains)
      || !Array.isArray(policy.deniedDomains ?? [])) {
      message.warning('域名设置未读取成功，请刷新页面。')
      return
    }
    applySavedDomainSettings(policy, origin)
  } catch {
    if (owns() && ticket === domainRevision) message.warning('域名设置未读取成功，请刷新页面。')
  }
}

// The admin editor owns its draft and saved origin. The read-only formats
// response may arrive later and must never overwrite those values.
async function loadDomainFormats() {
  if (!canAct()) return
  const owns = captureOwner(), ticket = ++formatReadTicket
  const current = () => owns() && ticket === formatReadTicket
  try {
    const response = await getScriptDomainFormats()
    if (!current()) return
    if (response?.status !== 200) { domainFormats.value = []; fallbackAllowed.value = false; reservedShortPrefixes.value = [...DEFAULT_RESERVED_SHORT_PREFIXES]; return }
    if (!isAdmin.value) {
      savedServerAddress.value = normalizeScriptServerAddress(response.data?.serverAddress ?? '') || ''
      allowFullNeverExpire.value = response.data?.allowFullNeverExpire !== false
      allowShortNeverExpire.value = response.data?.allowShortNeverExpire === true
      allowHtaHttp.value = savedAllowHtaHttp.value = response.data?.allowHtaHttp === true
    }
    reservedShortPrefixes.value = [...new Set([...DEFAULT_RESERVED_SHORT_PREFIXES, ...(Array.isArray(response.data?.reservedPrefixes) ? response.data.reservedPrefixes : [])].map(prefix => String(prefix || '').trim().toLowerCase()).filter(Boolean))]
    fallbackAllowed.value = response.data?.allowCurrentHostFallback === true
    const list = Array.isArray(response.data?.formats) ? response.data.formats : []
    domainFormats.value = list
      .map((item) => parseScriptDomainFormat(item?.raw ?? item?.pattern ?? ''))
      .filter(Boolean)
  } catch {
    if (current()) { domainFormats.value = []; fallbackAllowed.value = false; reservedShortPrefixes.value = [...DEFAULT_RESERVED_SHORT_PREFIXES] }
  }
}

function splitDomainSettingsLines(text) {
  // 后端按数组下标报告错误行号；有内容时保留空行，全空白时仍用空数组清空配置。
  return text.trim() ? text.split(/\r?\n/).map(value => value.trim()) : []
}

async function saveDomainSettings() {
  if (!canAct() || !isAdmin.value || !domainReady.value || domainSaving.value || !domainDirty.value || serverAddressError.value) return
  const owns = captureOwner(), ticket = ++domainRevision
  domainSaving.value = true
  domainError.value = ''
  try {
    const domains = splitDomainSettingsLines(domainText.value)
    const deniedDomains = splitDomainSettingsLines(deniedDomainText.value)
    const requestedOrigin = normalizedServerAddress.value
    const response = await updateScriptDomainSettings({ serverAddress: requestedOrigin, domains, deniedDomains, allowFullNeverExpire: allowFullNeverExpire.value, allowShortNeverExpire: allowShortNeverExpire.value, allowHtaHttp: allowHtaHttp.value })
    if (!owns() || ticket !== domainRevision) return
    const policy = response?.data
    // An old server may omit an unset address, but cannot acknowledge a new one.
    const origin = normalizeScriptServerAddress(policy?.serverAddress ?? '')
    if (response?.status !== 200 || origin !== requestedOrigin
      || !Array.isArray(policy?.domains) || !Array.isArray(policy?.deniedDomains)) {
      const detail = response?.status === 200 ? '域名设置保存结果未确认：未收到完整策略，请刷新核对。' : response?.data?.message || '保存域名设置未完成，请刷新核对。'
      domainError.value = detail
      message.error(detail)
      return
    }
    const changedOrigin = origin !== savedServerAddress.value
    const changedHtaHttp = (policy.allowHtaHttp === true) !== savedAllowHtaHttp.value
    applySavedDomainSettings(policy, origin)
    void loadDomainFormats()
    if (changedOrigin || changedHtaHttp) void loadScripts()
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
  const [policy, price] = await Promise.allSettled([getScriptEscrowPolicy(), getScriptActivationCodePrice()])
  if (!owns() || ticket !== billingReadTicket) return
  if (policyAt === policyRevision) showEscrowPolicy(policy.value?.status === 200 ? normalizeEscrowPolicy(policy.value.data) : null)
  if (priceAt === priceRevision) showActivationPrice(price.value?.status === 200 ? normalizeActivationPrice(price.value.data) : null)
  policyError.value = !escrowPolicy.value || !activationPrice.value ? '部分计费设置未读取成功，请刷新后重试。' : ''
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
  readTicket += 1; domainRevision += 1; billingReadTicket += 1; policyRevision += 1; priceRevision += 1; retry = null; draining.value = true
  hidePrivate(pageSurface.value); retireEditor(); cancelActiveScriptClose(); purchasesOpen.value = false
  closeShortAuthorization(true); rows.value = []; versions.value = []; removedUploadIds.clear()
  Object.assign(summary, { total: 0, enabled: 0, reserved: 0, escrowBalance: null })
  readError.value = ''; listReady.value = false; loading.value = false; deleting.value = false; destroying.value = false
  serverAddress.value = savedServerAddress.value = ''
  domainSavedText.value = deniedDomainSavedText.value = ''
  allowFullNeverExpire.value = true; allowShortNeverExpire.value = false; allowHtaHttp.value = savedAllowHtaHttp.value = false; savedExpiryPolicy.value = 'true:false:false'
  domainText.value = ''; deniedDomainText.value = ''; domainReady.value = false; domainSaving.value = false; domainError.value = ''
  domainFormats.value = []; fallbackAllowed.value = false; reservedSiteHosts.value = []; replacingLink.value = false
  adminInteraction.value = scriptInteractionFromParameters(); adminInteractionSaved.value = null
  adminInteractionBusy.value = false; adminInteractionError.value = ''
  reservedShortPrefixes.value = [...DEFAULT_RESERVED_SHORT_PREFIXES]
  versionReadState.value = 'loading'; uploadVersion.value = ''; uploadError.value = ''; uploading.value = false; uploadHistoryBusy.value = false
  escrowPolicy.value = null; activationPrice.value = null; policyError.value = ''; priceForm.value = ''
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
watch(() => route.fullPath, retireScope, { flush: 'sync' })
watch(hasClosingScripts, scheduleClosingPoll)
onBeforeRouteLeave(to => ['/login', '/admin-login'].includes(to.path) || !modalOpen.value || (!saving.value && !activationBusy.value && draft.requestRouteLeave(to)))
let siteRead = 0
async function refreshReservedHosts(event) {
  if (!canAct() || (event.type === 'storage' && event.key !== 'tiku-site-hosts-revision')) return
  const owns = captureOwner(), ticket = ++siteRead
  void loadDomainFormats()
  if (event.type === 'storage') void loadScripts({ quiet: true })
  if (!isAdmin.value) return
  try {
    const res = await getScriptDomainSettings()
    if (owns() && ticket === siteRead && res.status === 200) reservedSiteHosts.value = res.data?.reservedSiteHosts || []
  } catch { /* The saved policy remains enforced by the server. */ }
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

.script-agreement-body { max-height: 12rem; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; font: inherit; padding: 12px; border: 1px solid var(--console-border); }
.script-diagnostic-note { margin: 12px 0; line-height: 1.7; overflow-wrap: anywhere; }
.script-page-heading { margin-block-end: 8px; }
.page-alert { margin-bottom: 20px; }
.hint, .table-hint { margin: 8px 0 0; color: var(--console-muted); font-size: 12px; line-height: 1.7; overflow-wrap: anywhere; }
.upload-history { margin-block-start: 8px; }
.exe-upload-records { margin-block-start: 8px; }
.exe-upload-records :deep(.ant-table-cell) { overflow-wrap: anywhere; }
.upload-result { max-width: 100%; overflow-wrap: anywhere; }
.domain-settings-actions { margin-top: 12px; }
.domain-field + .domain-field { margin-top: 20px; }
.domain-field > label { display: block; margin-bottom: 8px; font-weight: 500; }
.long-address, .command-cell { text-align: start; }
.long-address { padding-bottom: 10px; margin-bottom: 6px; border-bottom: 1px solid var(--console-border); }
.long-address-title { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-bottom: 6px; }
.long-address code { display: block; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; user-select: all; }
.short-authorization-form, .short-authorization-actions { margin-top: 20px; }
.short-authorization-result { padding: 16px; border: 1px solid var(--console-border); border-radius: 12px; }
.consumed-authorization-alert { margin-top: 12px; }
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
.short-command { display: block; margin: 12px 0; overflow-wrap: anywhere; white-space: normal; }
.script-name-cell, .command-cell { display: flex; align-items: center; gap: 8px; min-width: 0; }
.script-name-cell { flex-wrap: wrap; }
.command-cell { align-items: flex-start; flex-direction: column; }
.command-group { display: flex; flex-direction: column; gap: 6px; width: 100%; min-width: 0; }
.command-group + .command-group { padding-top: 8px; border-top: 1px solid var(--border); }
.command-group-header { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 8px; }
.command-group-title { margin: 0; font-weight: 600; color: var(--text); }
.command-variant { display: flex; flex-direction: column; gap: 6px; width: 100%; min-width: 0; padding: 8px 10px; border: 1px solid var(--border); border-radius: var(--radius-control); background: var(--surface-subtle); }
.auth-command-variant { margin-top: 10px; }
.command-variant-header { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 8px; }
.command-variant-label { display: inline-flex; align-items: center; flex-wrap: wrap; gap: 6px; font-size: 12px; font-weight: 600; color: var(--text-muted); }
.hta-http-badge { display: inline-flex; align-items: center; padding: 1px 6px; border: 1px solid var(--warning-border); border-radius: var(--radius-chip); background: var(--warning-bg); color: var(--warning-fg); font-size: 11px; font-weight: 600; line-height: 1.5; }
.hta-http-hint { margin: 0; padding: 6px 8px; border: 1px solid var(--warning-border); border-radius: var(--radius-chip); background: var(--warning-bg); color: var(--warning-fg); font-size: 12px; line-height: 1.5; overflow-wrap: anywhere; }
.hta-http-modal-alert { margin-top: 4px; }
.command-cell code, .command-preview code { display: block; width: 100%; font-family: var(--console-mono); white-space: pre-wrap; overflow-wrap: anywhere; user-select: all; color: var(--text); }
.form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 16px; }
.switch-description { margin-left: 10px; color: var(--console-muted); }
.billing-panel, .preview-panel { margin-top: 16px; }
.command-preview { display: flex; align-items: flex-start; gap: 12px; padding: 12px; border: 1px solid var(--console-border); border-radius: 8px; background: var(--console-surface-muted, #f8faf9); }
@media (max-width: 700px) { .form-grid, .authorization-window-fields { grid-template-columns: 1fr; } .command-preview { flex-direction: column; } }
</style>
