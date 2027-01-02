<template>
  <div class="console-page system-settings-page" :onInputCapture="settingsEntry.guardNative" :onChangeCapture="settingsEntry.guardNative" :onClickCapture="settingsEntry.guardNative">
    <ConsolePageHeading title="系统设置" description="集中管理认证、通知、支付和站点运行参数。">
      <template #actions><a-space wrap class="section-actions">
        <a-button :onClick="settingsEntry.bind(handleLoad)" :disabled="!canManageSettings() || settingsDraining || saving" :loading="tabLoading">刷新</a-button>
        <a-button type="primary" :onClick="settingsEntry.bind(handleSave)" :disabled="!canManageSettings() || settingsDraining || !settingsLoaded || tabLoading || saving" :loading="saving">保存</a-button>
      </a-space></template>
    </ConsolePageHeading>

      <a-alert
        type="info"
        show-icon
        class="page-alert"
        message="这里维护公开认证、微信登录、验证码、短信宝、支付回调和支付方式。修改后会立即影响后续注册、登录与充值链路。"
      />

      <a-alert v-if="!canManageSettings()" type="warning" show-icon message="当前身份尚未确认或无系统设置管理权限，请重新登录管理员账号。" />
      <section v-if="settingsReadFailure" class="page-alert" data-system-settings-read-feedback>
        <RequestFailureAlert :key="settingsReadFailureContextKey" :failure="settingsReadFailure" :message="settingsError" :busy="tabLoading" :retryable="true" :context-key="settingsReadFailureContextKey" :is-current="isCurrentSettingsReadFailure" @retry="loadSettings" />
      </section>
      <a-alert v-else-if="settingsError" type="error" show-icon :message="settingsError" />
      <section v-if="settingsSaveFailure" class="page-alert" data-system-settings-save-feedback>
        <RequestFailureAlert :key="settingsSaveFailureContextKey" :failure="settingsSaveFailure" message="保存失败，请重试；未保存的更改仍保留。" :busy="saving" :context-key="settingsSaveFailureContextKey" :is-current="isCurrentSettingsSaveFailure" />
      </section>
      <a-alert v-if="hasUnsavedChanges" type="warning" show-icon message="有未保存的更改，离开或刷新前请先保存。" />

      <ConsolePageTabs
        :model-value="activeTab"
        :tabs="settingsTabs"
        aria-label="系统设置分类标签页"
        @update:model-value="setActiveTab"
      />

      <a-form v-if="settingsFormMounted" :key="settingsFormKey" ref="settingsForm" :disabled="!canManageSettings() || settingsDraining || !settingsLoaded || saving" :label-col="labelCol" :wrapper-col="wrapperCol" class="settings-form">
        <ConsolePanel v-show="activeTab === 'site'" title="站点与安全" description="配置站点名称、保留 Host、可信代理、无答案收录与 JWT 签名密钥。" class="settings-section">
        <a-form-item label="网站名称" :html-for="fieldId('siteName')">
          <a-input :id="fieldId('siteName')" :value="formState.siteName" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'siteName') }" placeholder="例如 题库" />
          <div class="hint">用于浏览器标题、页头品牌和登录页名称，留空时恢复为“题库”。</div>
        </a-form-item>

        <a-form-item label="保留站点 Host" :html-for="fieldId('siteHosts')">
          <a-textarea :id="fieldId('siteHosts')" :rows="3" :value="formState.siteHosts" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'siteHosts') }" placeholder="每行一个主机名或 IP，例如 tiku.example.test" />
          <div class="hint">留空时信任所有未被独立脚本占用的站点。填写后将同步到禁止域名顶部，所有端口和路径都不能分配短地址。长地址服务器地址在「脚本管理 → 脚本地址设置」中单独配置。</div>
        </a-form-item>
        <a-form-item label="可信代理 IP" :html-for="fieldId('trustedProxies')">
          <a-textarea :id="fieldId('trustedProxies')" :rows="3" :value="formState.trustedProxies" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'trustedProxies') }" placeholder="每行一个 IP、CIDR 或地址段，例如 10.1.0.0/16" />
          <a-tag data-trusted-proxy-status role="status" :color="proxyStatus === 'active' ? 'green' : proxyStatus === 'failed' ? 'red' : 'gold'">{{ proxyStatusLabel }}</a-tag>
          <div class="hint">状态仅反映已保存的名单。留空时信任任意来源的 X-Forwarded-For，来源 IP 可能被伪造。填写后自动补充本机和私网段。HTTPS 转发头只信任显式填写的代理。</div>
        </a-form-item>
        <a-form-item label="记录无答案的问题" :html-for="fieldId('recordEmptyAnswer')">
          <a-switch :id="fieldId('recordEmptyAnswer')" :checked="formState.recordEmptyAnswer" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'recordEmptyAnswer') }" />
          <div class="hint">将未找到可用答案的题目收录到题库，后续可补充答案。渠道故障或未执行的请求不收录。</div>
        </a-form-item>
        <a-form-item label="搜索索引">
          <a-tag :color="searchIndex.state === 'ready' ? 'green' : 'default'">{{ indexLabel }}</a-tag>
          <span v-if="searchIndex.state && searchIndex.state !== 'disabled'"> 已索引 {{ searchIndex.indexed }} 条，待同步 {{ searchIndex.pending >= 0 ? searchIndex.pending : '未知' }} 条</span>
          <div v-if="searchIndex.error" class="hint">{{ searchIndex.error }}</div>
        </a-form-item>
        <a-form-item label="JWT 签名密钥" :html-for="fieldId('rotateJWT')">
          <a-button :id="fieldId('rotateJWT')" danger :loading="rotating" :disabled="hasUnsavedChanges || saving || !settingsLoaded" :onClick="settingsEntry.bind(rotateKey)">更换 JWT 密钥</a-button>
          <div class="hint">系统自动生成并保存。更换后所有网页登录立即失效，访问令牌、脚本与设备绑定不受影响。</div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'storage'" title="日志容量上限" description="配置日志目录总占用上限（随顶部「保存」按钮生效）；下方保留天数和图片缓存策略为独立保存。" class="settings-section">
        <a-form-item label="最大日志大小" :html-for="fieldId('maxLogSizeValue')">
          <div class="log-size-controls">
          <span class="log-size-control">
          <label :id="fieldId('maxLogSizeValueLabel')" :for="fieldId('maxLogSizeValue')" >数值</label>
          <a-input-number :id="fieldId('maxLogSizeValue')"
            :value="formState.maxLogSizeValue" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'maxLogSizeValue') }"
            :min="minimumLogSizeValue"
            :precision="0"
            :step="1"
            :parser="parseIntegerInput"
            style="width: 180px"
          />
          </span>
          <span class="log-size-control">
          <label :id="fieldId('maxLogSizeUnitLabel')" :for="fieldId('maxLogSizeUnit')" >最大日志大小 单位</label>
          <a-select :id="fieldId('maxLogSizeUnit')" :value="formState.maxLogSizeUnit" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'maxLogSizeUnit') }" style="width: 110px">
            <a-select-option v-for="unit in LOG_SIZE_UNITS" :key="unit.value" :value="unit.value">
              {{ unit.label }}
            </a-select-option>
          </a-select>
          </span>
          </div>
          <div class="hint">日志目录全部日志文件的总占用上限，默认 5GB，最小 200MB。支持 KB、MB、GB、TB，保存时会转换为字节。超过上限时会优先删除最旧的归档日志。</div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'auth'" title="注册与赠金" description="管理公开注册开关与新用户赠送金额。" class="settings-section">
        <a-form-item label="允许公开注册" :html-for="fieldId('registerEnabled')">
          <a-switch :id="fieldId('registerEnabled')" :checked="formState.registerEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'registerEnabled') }" />
          <div class="hint">关闭后，注册页会直接阻止进入；管理员在后台创建用户不受影响。</div>
        </a-form-item>

        <a-form-item label="新用户赠送金额" :html-for="fieldId('newUserBonusAmount')">
          <a-input-number :id="fieldId('newUserBonusAmount')"
            :value="formState.newUserBonusAmount" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'newUserBonusAmount') }"
            :min="0"
            :precision="6"
            style="width: 220px"
          />
          <div class="hint">新用户注册或后台创建成功后自动计入余额；后台创建时可单独调整或关闭。金额最多支持 6 位小数。</div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'risk'" title="设备策略" description="设备准入始终启用；数量上限由用户等级和个人上限共同决定。" class="settings-section">
        <a-form-item label="闲置设备自动移除" :html-for="fieldId('deviceIdleRevokeAfterDays')">
          <a-input-number :id="fieldId('deviceIdleRevokeAfterDays')" :value="formState.deviceIdleRevokeAfterDays" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'deviceIdleRevokeAfterDays') }" :min="0" :max="3650" :precision="0" style="width: 220px" />
          <div class="hint">设备连续未活跃达到此天数后自动移除绑定，0 表示关闭。用户自定义天数不能超过此值；管理员调低后自动按新上限生效。</div>
        </a-form-item>
        <a-form-item label="允许用户关闭自动移除" :html-for="fieldId('deviceIdleRevokeAllowUserDisable')">
          <a-switch :id="fieldId('deviceIdleRevokeAllowUserDisable')" :checked="formState.deviceIdleRevokeAllowUserDisable" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'deviceIdleRevokeAllowUserDisable') }" />
          <div class="hint">开启后，普通用户可以在「我的设备」将自动移除设为 0 天；关闭时用户最小可设 1 天。</div>
        </a-form-item>
        <a-form-item label="设备管理入口">
          <div class="hint">在「设备管理」中解绑、封禁或清理设备记录，在「等级管理」中配置设备数量上限。解绑释放名额，封禁保留拦截，仅已解绑的历史记录允许删除。</div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'auth'" title="登录方式" description="控制可用的账号登录方式。" class="settings-section">

        <a-form-item label="开启短信登录" :html-for="fieldId('smsLoginEnabled')">
          <a-switch :id="fieldId('smsLoginEnabled')" :checked="formState.smsLoginEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'smsLoginEnabled') }" />
        </a-form-item>

        <a-form-item label="开启微信登录" :html-for="fieldId('wechatLoginEnabled')">
          <a-switch :id="fieldId('wechatLoginEnabled')" :checked="formState.wechatLoginEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'wechatLoginEnabled') }" />
          <div class="hint">总开关会随微信扫描或微信验证码方式自动生效；两个方式都关闭时会自动关闭。</div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'risk'" title="黑名单" description="请求进站即拦截，先于登录鉴权。默认关闭。" class="settings-section">
        <a-form-item label="启用黑名单" :html-for="fieldId('blacklistEnabled')">
          <a-switch :id="fieldId('blacklistEnabled')" :checked="formState.blacklistEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'blacklistEnabled') }" />
          <div class="hint">关闭（默认）：完全不做黑名单查询，不拦任何请求，也不写命中日志。开启后才按 IP / 手机号 / 微信 / 地区四类规则拦截。</div>
        </a-form-item>
        <div class="hint">黑名单页也能切换同一个开关，两处读写的是同一个配置（system_settings.blacklist_enabled），改任意一处另一处刷新后即同步。</div>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'risk'" title="敏感词检测" description="只给日志打标记，不改变答题结果。默认关闭。" class="settings-section">
        <a-form-item label="启用敏感词检测" :html-for="fieldId('sensitiveWordCheckEnabled')">
          <a-switch :id="fieldId('sensitiveWordCheckEnabled')" :checked="formState.sensitiveWordCheckEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'sensitiveWordCheckEnabled') }" />
          <div class="hint">关闭（默认）：完全不调用检测接口，不写任何敏感词字段。开启后，答题照常返回，题目与答案在后台异步检测并打标记；检测失败、超时或上游报错都不会影响答题。</div>
        </a-form-item>
        <a-alert
          v-if="formState.sensitiveWordCheckEnabled && !effectiveSensitiveWordKeyConfigured"
          type="warning"
          show-icon
          message="已启用但未配置 UApiPro 密钥"
          description="检测能力复用本页签下方的「UApiPro API 密钥」。未配置有效密钥（需以 uapi- 开头）时不会外呼，日志也不会出现敏感词标记。"
        />
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'auth'" title="微信登录与验证码" description="配置微信验证方式和验证码服务。" class="settings-section">
        <a-form-item label="微信扫描" :html-for="fieldId('wechatScanLoginEnabled')">
          <a-switch :id="fieldId('wechatScanLoginEnabled')" :checked="formState.wechatScanLoginEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'wechatScanLoginEnabled') }" />
        </a-form-item>

        <a-form-item label="微信验证码" :html-for="fieldId('wechatCodeLoginEnabled')">
          <a-switch :id="fieldId('wechatCodeLoginEnabled')" :checked="formState.wechatCodeLoginEnabled" v-on="{ 'update:checked': settingsEntry.bind(updateSetting, 'wechatCodeLoginEnabled') }" />
        </a-form-item>

        <a-form-item label="默认微信方式" :html-for="fieldId('wechatDefaultLoginMode')">
          <a-select :id="fieldId('wechatDefaultLoginMode')" :value="formState.wechatDefaultLoginMode" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'wechatDefaultLoginMode') }">
            <a-select-option value="scan" :disabled="!formState.wechatScanLoginEnabled">微信扫描</a-select-option>
            <a-select-option value="code" :disabled="!formState.wechatCodeLoginEnabled">微信验证码</a-select-option>
          </a-select>
        </a-form-item>

        <a-form-item label="微信 API 地址" :html-for="fieldId('wechatApiBaseUrl')">
          <a-input :id="fieldId('wechatApiBaseUrl')" :value="formState.wechatApiBaseUrl" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'wechatApiBaseUrl') }" placeholder="例如 https://wechat.example.com" />
        </a-form-item>

        <a-form-item label="Bearer Token" :html-for="fieldId('wechatApiBearerToken')">
          <a-input-password :id="fieldId('wechatApiBearerToken')" :value="formState.wechatApiBearerToken" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'wechatApiBearerToken') }" placeholder="请输入微信登录服务 Bearer Token" />
          <div class="hint">清空输入框后点击「保存」即可清除已配置的密钥。</div>
        </a-form-item>

        <a-form-item label="验证码二维码" :html-for="fieldId('wechatCodeStaticQrcodeUrl')">
          <a-input :id="fieldId('wechatCodeStaticQrcodeUrl')" :aria-describedby="fieldId('wechatCodeStaticQrcodeUrlHint')" :value="formState.wechatCodeStaticQrcodeUrl" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'wechatCodeStaticQrcodeUrl') }" placeholder="请输入微信验证码模式下展示的静态二维码图片地址" />
          <div :id="fieldId('wechatCodeStaticQrcodeUrlHint')" class="hint">默认预置映射为 <code>/api/Wechat_qc_code</code>；请将可选图片放到 <code>./nginx/html/Wechat_qc_code.jpg</code>，Compose 会只读挂载整个 <code>./nginx/html/</code> 目录。图片缺失或格式无效时返回 404，不会阻止启动；也可以在此输入自定义 URL 或路径。</div>
        </a-form-item>

        <a-form-item label="验证码提供方" :html-for="fieldId('captchaProvider')">
          <a-select :id="fieldId('captchaProvider')" :value="formState.captchaProvider" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'captchaProvider') }">
            <a-select-option value="remote">远程 TAC 验证码</a-select-option>
            <a-select-option value="local">站内图片验证码</a-select-option>
          </a-select>
          <div class="hint">远程验证码不可用时，登录和注册页面会自动回退到站内图片验证码。</div>
        </a-form-item>

        <a-form-item label="远程服务地址" :html-for="fieldId('captchaApiBaseUrl')" v-if="useRemoteCaptcha">
          <a-input :id="fieldId('captchaApiBaseUrl')" :value="formState.captchaApiBaseUrl" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'captchaApiBaseUrl') }" placeholder="https://captcha.api.zelly.cn" />
        </a-form-item>

        <a-form-item label="远程服务 Key" :html-for="fieldId('captchaApiKey')" v-if="useRemoteCaptcha">
          <a-input-password :id="fieldId('captchaApiKey')" :value="formState.captchaApiKey" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'captchaApiKey') }" placeholder="请输入 X-Captcha-Key" />
          <div class="hint">清空输入框后点击「保存」即可清除已配置的密钥。</div>
        </a-form-item>

        <a-form-item label="验证码类型" :html-for="fieldId('captchaType')" v-if="useRemoteCaptcha">
          <a-select :id="fieldId('captchaType')" :value="formState.captchaType" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'captchaType') }">
            <a-select-option value="RANDOM">随机</a-select-option>
            <a-select-option value="SLIDER">滑块</a-select-option>
            <a-select-option value="ROTATE">旋转</a-select-option>
            <a-select-option value="CONCAT">滑动还原</a-select-option>
            <a-select-option value="WORD_IMAGE_CLICK">点选</a-select-option>
          </a-select>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'risk'" title="归属地查询与 UApiPro 密钥" description="同时服务于手机号/IP 商业增强归属地查询、敏感词检测与 OCR 能力。" class="settings-section">
        <a-form-item label="UApiPro API 密钥" :html-for="fieldId('uapiApiKey')">
          <a-input-password :id="fieldId('uapiApiKey')" :value="formState.uapiApiKey" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'uapiApiKey') }" placeholder="请输入 UApiPro API 密钥（以 uapi- 开头）" />
          <div class="hint">
            用于「用户管理」「日志列表」展示手机号 / IP 归属地，以及敏感词检测与 OCR。留空时仍可使用普通 IP 和手机号查询，商业增强 IP 查询需要配置密钥。
          </div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'payment'" title="充值与支付回调" description="配置充值最低金额、支付渠道、商户密钥和结算回调地址。" class="settings-section">
        <a-form-item label="充值最低金额" :html-for="fieldId('minRechargeAmount')">
          <a-input-number :id="fieldId('minRechargeAmount')"
            :value="formState.minRechargeAmount" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'minRechargeAmount') }"
            :min="0.01"
            :precision="2"
            :step="0.01"
            style="width: 220px"
          />
          <div class="hint">限制用户每次充值的最低金额，默认 1 元，最多支持两位小数。</div>
        </a-form-item>

        <a-form-item label="接口版本" :html-for="fieldId('epayVersion')">
          <a-input :id="fieldId('epayVersion')" value="v2" disabled />
          <div class="hint">当前仅兼容易支付 v2；支付方式请在本页签下方独立维护。</div>
        </a-form-item>

        <a-form-item label="网关地址" :html-for="fieldId('epayGatewayUrl')">
          <a-input :id="fieldId('epayGatewayUrl')" :value="formState.epayGatewayUrl" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'epayGatewayUrl') }" placeholder="例如 https://pay.example.com/submit.php" />
        </a-form-item>

        <a-form-item label="商户编号" :html-for="fieldId('epayPartnerId')">
          <a-input :id="fieldId('epayPartnerId')" :value="formState.epayPartnerId" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'epayPartnerId') }" placeholder="请输入易支付商户编号" />
        </a-form-item>

        <a-form-item label="平台公钥" :html-for="fieldId('epayPlatformPublicKey')">
          <a-input-password :id="fieldId('epayPlatformPublicKey')" :value="formState.epayPlatformPublicKey" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'epayPlatformPublicKey') }" placeholder="请输入易支付平台公钥" />
        </a-form-item>

        <a-form-item label="商户私钥" :html-for="fieldId('epayMerchantPrivateKey')">
          <a-input-password :id="fieldId('epayMerchantPrivateKey')" :value="formState.epayMerchantPrivateKey" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'epayMerchantPrivateKey') }" placeholder="请输入易支付商户私钥" />
          <div class="hint">清空输入框后点击「保存」即可清除已配置的密钥。</div>
        </a-form-item>

        <a-form-item label="网站 Base 地址" :html-for="fieldId('siteBaseUrl')">
          <a-space direction="vertical" style="width: 100%" :size="8">
            <a-space class="base-url-controls" style="width: 100%" wrap>
              <a-input :id="fieldId('siteBaseUrl')" :value="formState.siteBaseUrl" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'siteBaseUrl') }" placeholder="例如 https://app.example.com" class="base-url-input" />
              <a-button :onClick="settingsEntry.bind(fillBaseUrlFromBrowser)">从浏览器地址栏获取</a-button>
            </a-space>
            <div class="hint">只需要维护当前站点的 base 地址，系统会按易支付 SDK 所需参数自动补全异步通知与同步跳转地址。</div>
          </a-space>
        </a-form-item>

        <a-form-item label="异步通知地址" :html-for="fieldId('derivedNotifyUrl')">
          <a-input :id="fieldId('derivedNotifyUrl')" :value="derivedNotifyUrl" readonly placeholder="将根据网站 Base 地址自动补全" />
          <div class="hint">固定补全为 /api/payment/notify，并作为 notify_url 参与易支付下单。</div>
        </a-form-item>

        <a-form-item label="同步跳转地址" :html-for="fieldId('derivedReturnUrl')">
          <a-input :id="fieldId('derivedReturnUrl')" :value="derivedReturnUrl" readonly placeholder="将根据网站 Base 地址自动补全" />
          <div class="hint">固定补全为 /recharge/result，并作为 return_url 参与易支付下单。</div>
        </a-form-item>
        </ConsolePanel>

        <ConsolePanel v-show="activeTab === 'auth'" title="短信验证码配置" description="管理短信宝账号、发送模式和验证码模板。" class="settings-section">
        <a-form-item label="短信提供方" :html-for="fieldId('smsProvider')">
          <a-input :id="fieldId('smsProvider')" :value="formState.smsProvider" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsProvider') }" disabled />
          <!-- <div class="hint">首期固定使用短信宝，后续如有需要再扩展多供应商。</div> -->
        </a-form-item>

        <a-form-item label="短信宝用户名" :html-for="fieldId('smsbaoUsername')">
          <a-input :id="fieldId('smsbaoUsername')" :value="formState.smsbaoUsername" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsbaoUsername') }" placeholder="请输入短信宝用户名" />
        </a-form-item>

        <a-form-item label="短信宝密钥" :html-for="fieldId('smsbaoSecret')">
          <a-input-password :id="fieldId('smsbaoSecret')" :value="formState.smsbaoSecret" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsbaoSecret') }" placeholder="请输入密码或 ApiKey" />
          <div class="hint">清空输入框后点击「保存」即可清除已配置的密钥。</div>
        </a-form-item>

        <a-form-item label="凭证类型" :html-for="fieldId('smsbaoCredentialType')">
          <a-select :id="fieldId('smsbaoCredentialType')" :value="formState.smsbaoCredentialType" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsbaoCredentialType') }">
            <a-select-option value="apikey">ApiKey，原样发送</a-select-option>
            <a-select-option value="password">登录密码，发送前 MD5</a-select-option>
          </a-select>
        </a-form-item>

        <a-form-item label="发送区域" :html-for="fieldId('smsbaoRegionMode')">
          <a-select :id="fieldId('smsbaoRegionMode')" :value="formState.smsbaoRegionMode" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsbaoRegionMode') }">
            <a-select-option value="auto">自动识别</a-select-option>
            <a-select-option value="domestic">仅国内</a-select-option>
            <a-select-option value="international">仅国际</a-select-option>
          </a-select>
        </a-form-item>

        <a-form-item label="短信签名" :html-for="fieldId('smsCodeSignName')">
          <a-input :id="fieldId('smsCodeSignName')" :value="formState.smsCodeSignName" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsCodeSignName') }" placeholder="例如 题库助手" />
        </a-form-item>

        <a-form-item label="验证码模板" :html-for="fieldId('smsCodeTemplate')">
          <a-textarea :id="fieldId('smsCodeTemplate')" :value="formState.smsCodeTemplate" v-on="{ 'update:value': settingsEntry.bind(updateSetting, 'smsCodeTemplate') }" :rows="3" placeholder="例如 【{sign}】您的验证码是{code}，5分钟内有效。" />
          <div class="hint">请保留 {sign} 和 {code} 占位符，系统会在发送前替换。</div>
        </a-form-item>
        </ConsolePanel>

      </a-form>

    <div v-show="activeTab === 'site'" class="independent-panel-stack">
      <div class="independent-save-badge">以下区块为独立保存，修改后点击卡片内按钮即时生效</div>
      <CertificatePasswordPanel :key="'certificate-passwords-' + settingsFormKey" :disabled="!canManageSettings() || settingsDraining" />
    </div>

    <div v-show="activeTab === 'storage'" class="independent-panel-stack">
      <div class="independent-save-badge">以下区块为独立保存，修改后点击卡片内按钮即时生效</div>
      <LogRetentionSettingsPanel :key="'logs-' + settingsFormKey" :disabled="!canManageSettings() || settingsDraining" />
      <CacheRetentionSettings :key="'cache-' + settingsFormKey" :disabled="!canManageSettings() || settingsDraining" />
    </div>

    <div v-show="activeTab === 'notify'" class="independent-panel-stack">
      <div class="independent-save-badge">以下区块为独立保存，修改后点击卡片内按钮即时生效</div>
      <TicketNotificationSettingsPanel :key="settingsFormKey" :disabled="!canManageSettings() || settingsDraining" />
      <a-alert
        type="info"
        show-icon
        message="三套企业微信通知相互独立"
        description="工单提醒在此配置；风控告警通知请前往「风控管理 → 全站设置」，评价返现待人工通知请前往「评价返现管理 → 待人工通知」，修改任意一套不会影响另外两套。"
      />
    </div>

    <div v-show="activeTab === 'payment'" class="independent-panel-stack">
      <div class="independent-save-badge">以下区块为独立保存，修改后点击卡片内按钮或弹窗确定即时生效</div>
      <section v-if="paymentListFailure" class="page-alert" data-payment-method-list-feedback>
        <RequestFailureAlert :key="paymentListFailureContextKey" :failure="paymentListFailure" :message="paymentMethodsError" :busy="paymentMethodLoading" :retryable="true" :context-key="paymentListFailureContextKey" :is-current="isCurrentPaymentListFailure" @retry="loadPaymentMethods" />
      </section>
      <a-alert v-else-if="paymentMethodsError" type="error" show-icon :message="paymentMethodsError" />
      <section v-if="paymentDeleteFailure" class="page-alert" data-payment-method-delete-feedback>
        <RequestFailureAlert :key="paymentDeleteFailureContextKey" :failure="paymentDeleteFailure" message="删除支付方式失败，请重试。" :busy="paymentMethodDeleting !== null" :context-key="paymentDeleteFailureContextKey" :is-current="isCurrentPaymentDeleteFailure" />
      </section>
      <PaymentMethodPanel
        :key="settingsFormKey"
        :entry="paymentPanelEntry"
        :disabled="!canManageSettings() || settingsDraining || !paymentMethodsLoaded || paymentMethodLoading || paymentMethodDeleting !== null"
        :refresh-disabled="!canManageSettings() || settingsDraining || paymentMethodLoading || paymentMethodDeleting !== null"
        :rows="paymentMethods"
        :columns="paymentMethodColumns"
        :loading="paymentMethodLoading"
        :loaded="paymentMethodsLoaded"
        :error="paymentMethodsError"
        :onRefresh="paymentPanelEntry.bind(handleLoadPaymentMethods)"
        :onCreate="paymentPanelEntry.bind(openCreatePaymentMethodModal)"
        :onEdit="paymentPanelEntry.bind(openEditPaymentMethodModal)"
        :onDelete="paymentPanelEntry.bind(handleDeletePaymentMethod)"
      />
      <!-- 退款承诺书（2026-11-19）：用户申请人工退款时必须签署的协议全文。 -->
      <RefundAgreementPanel :key="settingsFormKey" :disabled="!canManageSettings() || settingsDraining" />
    </div>

    <a-modal
      v-if="paymentMethodMounted" :key="paymentMethodKey"
      :open="paymentMethodVisible"
      :wrap-props="{ 'aria-modal': true }"
      :focusTriggerAfterClose="false"
      :onCancel="paymentDialogEntry.bind(closePaymentMethodModal)"
      :title="paymentMethodModalTitle"
      :onOk="paymentDialogEntry.bind(handleSubmitPaymentMethod)"
      :afterClose="paymentMethodAfterClose"
      ok-text="确定"
      cancel-text="取消"
      :confirm-loading="paymentMethodSubmitting"
      width="760px"
    >
      <section v-if="paymentSaveFailure" class="page-alert" data-payment-method-save-feedback>
        <RequestFailureAlert :key="paymentSaveFailureContextKey" :failure="paymentSaveFailure" :message="paymentSaveFailureText" :busy="paymentMethodSubmitting" :context-key="paymentSaveFailureContextKey" :is-current="isCurrentPaymentSaveFailure" />
      </section>
      <a-form ref="paymentMethodForm" :onInputCapture="paymentDialogEntry.guardNative" :onChangeCapture="paymentDialogEntry.guardNative" :onClickCapture="paymentDialogEntry.guardNative" :disabled="paymentMethodSubmitting" :model="paymentMethodFormState" :label-col="paymentMethodLabelCol" :wrapper-col="paymentMethodWrapperCol" layout="horizontal">
        <a-form-item label="支付方式名称" required data-payment-method-field="name" :validate-status="paymentMethodFieldErrors.name ? 'error' : undefined" :help="paymentMethodFieldErrors.name || undefined">
          <a-input :value="paymentMethodFormState.name" v-on="{ 'update:value': paymentDialogEntry.bind(updatePaymentField, 'name') }" placeholder="例如 支付宝" />
        </a-form-item>
        <a-form-item label="SVG 图标">
          <PaymentMethodIconPicker :selected-id="paymentMethodIconCatalogId" :value="paymentMethodFormState.iconSVG"
            :disabled="paymentMethodSubmitting" :onSelect="paymentDialogEntry.bind(handlePaymentIconSelect)" />
          <a-textarea :value="paymentMethodFormState.iconSVG" v-on="{ 'update:value': paymentDialogEntry.bind(updatePaymentField, 'iconSVG') }" :onChange="paymentDialogEntry.bind(handlePaymentIconTextChange)" :rows="4" placeholder="可选，直接粘贴 SVG 源码" />
          <div class="icon-preview" aria-label="支付图标安全预览"><SafePaymentIcon :value="paymentMethodFormState.iconSVG" placeholder="¥" /></div>
          <div v-if="!isSafePaymentIcon(paymentMethodFormState.iconSVG)" class="hint" role="status">图标不受支持，请重新选择内置图标或使用静态 SVG；原值未改写。</div>
          <div class="hint">支持直接粘贴内联 SVG，用于充值选择弹窗与管理页预览。</div>
        </a-form-item>
        <a-form-item label="易支付通道值" required data-payment-method-field="ePayType" :validate-status="paymentMethodFieldErrors.ePayType ? 'error' : undefined" :help="paymentMethodFieldErrors.ePayType || undefined">
          <a-input :value="paymentMethodFormState.ePayType" v-on="{ 'update:value': paymentDialogEntry.bind(updatePaymentField, 'ePayType') }" placeholder="例如 alipay / wxpay" />
        </a-form-item>
        <a-form-item label="启用状态">
          <a-switch :checked="paymentMethodFormState.enabled" v-on="{ 'update:checked': paymentDialogEntry.bind(updatePaymentField, 'enabled') }" />
        </a-form-item>
        <a-form-item label="排序">
          <a-input-number :value="paymentMethodFormState.sort" v-on="{ 'update:value': paymentDialogEntry.bind(updatePaymentField, 'sort') }" :min="0" :step="1" style="width: 100%" />
        </a-form-item>
        <a-form-item label="备注">
          <a-textarea :value="paymentMethodFormState.remark" v-on="{ 'update:value': paymentDialogEntry.bind(updatePaymentField, 'remark') }" :rows="3" placeholder="可选，例如推荐场景或渠道说明" />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal
      v-if="paymentDeleteMounted" :key="paymentDeleteKey"
      :open="paymentDeleteVisible"
      :wrap-props="{ 'aria-modal': true }"
      :focusTriggerAfterClose="false"
      :mask-closable="false"
      title="删除支付方式"
      ok-text="确定"
      cancel-text="取消"
      :ok-button-props="{ danger: true }"
      :confirm-loading="paymentMethodDeleting !== null"
      :onCancel="paymentDeleteEntry.bind(closePaymentDeleteModal)"
      :onOk="paymentDeleteEntry.bind(confirmDeletePaymentMethod)"
      :afterClose="paymentDeleteAfterClose"
    >
      <p class="hint">将删除支付方式「{{ paymentDeleteTarget?.name || '-' }}」{{ paymentDeleteTarget?.epayType ? `（通道：${paymentDeleteTarget.epayType}）` : '' }}。删除原因必填（至少 2 个字），会记入规则审计日志。</p>
      <a-form ref="paymentDeleteForm" layout="vertical" :onInputCapture="paymentDeleteEntry.guardNative" :onChangeCapture="paymentDeleteEntry.guardNative" :onClickCapture="paymentDeleteEntry.guardNative">
        <a-form-item label="删除原因" required :html-for="fieldId('paymentDeleteReason')" :validate-status="paymentDeleteError ? 'error' : undefined" :help="paymentDeleteError || undefined">
          <a-input
            :id="fieldId('paymentDeleteReason')"
            :value="paymentDeleteReason"
            :disabled="paymentMethodDeleting !== null"
            placeholder="请填写删除原因（至少 2 个字），例如：渠道已停用"
            v-on="{ 'update:value': paymentDeleteEntry.bind(setPaymentDeleteReason) }"
          />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script>
import { computed, defineComponent, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useId, watch } from 'vue';
import { message, Modal } from 'ant-design-vue';
import RequestFailureAlert from '@/components/RequestFailureAlert.vue';
import ConsolePageTabs from '@/components/ConsolePageTabs.vue';
import { useQuerySyncedTab } from '@/composables/useQuerySyncedTab.mjs';
import { inheritTransportRequestId } from '@/utils/requestHelpers.mjs';
import { inheritRequestFailureView } from '@/utils/requestFailureView.mjs';
import { useCurrentUserDisplay, isAdminUser, clearStoredCurrentUser, getStoredCurrentUser, getCurrentUserLogoutEpoch, getCurrentSessionRevision } from '@/utils/currentUser'
import { useUnsavedDraft } from '@/utils/useUnsavedDraft'
import PaymentMethodPanel from './PaymentMethodPanel.vue';
import RefundAgreementPanel from './RefundAgreementPanel.vue';
import TicketNotificationSettingsPanel from '@/components/TicketNotificationSettingsPanel.vue';
import CacheRetentionSettings from '@/components/CacheRetentionSettings.vue';
import LogRetentionSettingsPanel from '@/components/LogRetentionSettingsPanel.vue';
import CertificatePasswordPanel from './CertificatePasswordPanel.vue';
import {
  createPaymentMethod,
  deletePaymentMethod,
  getPaymentMethods,
  getSystemSettings, getTrustedProxiesStatus, checkSiteHostConflicts, rotateJWTSecret,
  updatePaymentMethod,
  updateSystemSettings,
} from '@/api/TikuComponentApi';
import {
  normalizePaymentMethodForm,
  sortPaymentMethodsForDisplay,
} from '@/utils/paymentMethodHelpers.mjs';

import { applySiteName } from '@/utils/siteName.js'
import SafePaymentIcon from '@/components/SafePaymentIcon.js'
import PaymentMethodIconPicker from './components/PaymentMethodIconPicker.vue'
import { isSafePaymentIcon, PAYMENT_ICON_ERROR } from '@/utils/safePaymentIcon.mjs'
import { serializePaymentIcon } from '@/utils/paymentIconCatalog'

const notifyPath = '/api/payment/notify'
const returnPath = '/recharge/result'
const DEFAULT_MAX_LOG_SIZE_BYTES = 5 * 1024 * 1024 * 1024
const DEFAULT_MIN_RECHARGE_AMOUNT = 1
const MIN_LOG_SIZE_BYTES = 200 * 1024 * 1024
const SECRET_CLEAR_MARKER = '__CLEAR__'
const LEGACY_CLEARABLE_SECRET_FIELDS = ['epayMerchantPrivateKey', 'smsbaoSecret', 'wechatApiBearerToken', 'captchaApiKey']
const LOG_SIZE_UNITS = [
  { value: 'B', label: '字节', bytes: 1 },
  { value: 'KB', label: 'KB', bytes: 1024 },
  { value: 'MB', label: 'MB', bytes: 1024 * 1024 },
  { value: 'GB', label: 'GB', bytes: 1024 * 1024 * 1024 },
  { value: 'TB', label: 'TB', bytes: 1024 * 1024 * 1024 * 1024 },
]
const LOG_SIZE_UNIT_MAP = Object.fromEntries(LOG_SIZE_UNITS.map(unit => [unit.value, unit]))

function normalizeString(value) {
  return String(value || '').trim()
}

function hasUsableUapiKey(value) {
  const trimmed = normalizeString(value)
  if (!trimmed.startsWith('uapi-') || trimmed.length <= 'uapi-'.length) return false
  for (let index = 0; index < trimmed.length; index += 1) {
    const code = trimmed.charCodeAt(index)
    if (code < 0x20 || code === 0x7f) return false
  }
  return true
}

function normalizeBonusAmount(value) {
  const amount = Number(value || 0)
  // 与后端保持一致：金额最多 6 位小数。
  return Number.isFinite(amount) && amount >= 0 ? Math.round(amount * 1e6) / 1e6 : 0
}

function normalizeMinRechargeAmount(value) {
  const raw = String(value ?? '').trim()
  if (!raw) {
    return DEFAULT_MIN_RECHARGE_AMOUNT
  }
  const amount = Number(raw)
  return Number.isFinite(amount) && amount > 0 && amount <= Number.MAX_SAFE_INTEGER
    ? Math.round(amount * 100) / 100
    : DEFAULT_MIN_RECHARGE_AMOUNT
}

function parseIntegerInput(value) {
  if (value === null || value === undefined || value === '') {
    return ''
  }
  return String(value).replace(/[^0-9]/g, '')
}

function normalizeMaxLogSizeBytes(value) {
  const parsed = Number(value)
  return Number.isSafeInteger(parsed) && parsed >= MIN_LOG_SIZE_BYTES
    ? parsed
    : DEFAULT_MAX_LOG_SIZE_BYTES
}

function splitMaxLogSizeBytes(value) {
  const bytes = normalizeMaxLogSizeBytes(value)
  for (let index = LOG_SIZE_UNITS.length - 1; index >= 0; index -= 1) {
    const unit = LOG_SIZE_UNITS[index]
    if (bytes >= unit.bytes && bytes % unit.bytes === 0) {
      return { value: bytes / unit.bytes, unit: unit.value }
    }
  }
  return { value: bytes, unit: 'B' }
}

function composeMaxLogSizeBytes(value, unitValue) {
  const amount = Number(value)
  const unit = LOG_SIZE_UNIT_MAP[unitValue] || LOG_SIZE_UNIT_MAP.GB
  if (!Number.isSafeInteger(amount) || amount < 0 || !Number.isSafeInteger(amount * unit.bytes)) {
    return 0
  }
  return amount * unit.bytes
}

function trimTrailingSlash(value) {
  return normalizeString(value).replace(/\/+$/, '')
}

function buildAbsoluteURL(baseUrl, path) {
  const normalizedBase = trimTrailingSlash(baseUrl)
  if (!normalizedBase) {
    return ''
  }
  return `${normalizedBase}${path}`
}

function inferSiteBaseURL(detail = {}) {
  const candidates = [detail.epayNotifyUrl, detail.epayReturnUrl]
  for (const candidate of candidates) {
    const normalized = normalizeString(candidate)
    if (!normalized) {
      continue
    }
    if (normalized.endsWith(notifyPath)) {
      return normalized.slice(0, -notifyPath.length)
    }
    if (normalized.endsWith(returnPath)) {
      return normalized.slice(0, -returnPath.length)
    }
    try {
      const parsed = new URL(normalized)
      return parsed.origin
    } catch {
      continue
    }
  }
  return ''
}

// A diagnostic must not retain the PUT config, secret form, or submitted snapshot.
const projectSettingsSaveFailure = source => {
  const carrier = Object.freeze({})
  inheritTransportRequestId(carrier, source)
  return inheritRequestFailureView(carrier, source)
}

export default defineComponent({
  name: 'SystemSettings',
  components: { ConsolePageTabs, PaymentMethodPanel, RefundAgreementPanel, TicketNotificationSettingsPanel, CacheRetentionSettings, LogRetentionSettingsPanel, CertificatePasswordPanel, SafePaymentIcon, PaymentMethodIconPicker, RequestFailureAlert },
  setup() {
    const settingsFormId = `system-settings-${useId()}`
    const fieldId = field => `${settingsFormId}-${field}`

    const defaults = () => ({
      siteName: '题库', siteHosts: '', trustedProxies: '', recordEmptyAnswer: false,
      maxLogSizeValue: DEFAULT_MAX_LOG_SIZE_BYTES / LOG_SIZE_UNIT_MAP.GB.bytes,
      maxLogSizeUnit: 'GB',
      registerEnabled: false,
      newUserBonusAmount: 0,
      minRechargeAmount: DEFAULT_MIN_RECHARGE_AMOUNT,
      deviceIdleRevokeAfterDays: 10,
      deviceIdleRevokeAllowUserDisable: false,
      // 黑名单总开关默认关闭，与后端缺省一致（46-黑名单设计.md 红线：
      // blacklist_enabled 读不到一律按 false，不能让配置读错变成开始拦人）。
      blacklistEnabled: false,
      // 敏感词检测默认关闭，与后端缺省一致。
      sensitiveWordCheckEnabled: false,
      // 只读派生值：开关开着且有可用密钥时为 true。
      sensitiveWordCheckConfigured: false,
      // 独立只读派生值：仅反映 UApiPro 密钥是否有效，与开关解耦。
      sensitiveWordKeyConfigured: false,
      epayVersion: 'v2',
      epayGatewayUrl: '',
      epayPartnerId: '',
      epayPlatformPublicKey: '',
      epayMerchantPrivateKey: '',
      siteBaseUrl: '',
      epayNotifyUrl: '',
      epayReturnUrl: '',
      smsProvider: 'smsbao',
      smsbaoUsername: '',
      smsbaoSecret: '',
      smsCodeSignName: '',
      smsCodeTemplate: '',
      smsLoginEnabled: false,
      wechatLoginEnabled: false,
      wechatScanLoginEnabled: false,
      wechatCodeLoginEnabled: false,
      wechatDefaultLoginMode: 'scan',
      wechatCodeStaticQrcodeUrl: '',
      wechatApiBaseUrl: '',
      wechatApiBearerToken: '',
      captchaProvider: 'remote',
      captchaApiBaseUrl: 'https://captcha.api.zelly.cn',
      captchaApiKey: '',
      captchaType: 'RANDOM',
      smsbaoCredentialType: 'apikey',
      smsbaoRegionMode: 'auto',
      uapiApiKey: '',
    })
    const emptyPaymentMethod = () => ({ id: undefined, name: '', iconSVG: '', ePayType: '', enabled: true, sort: 0, remark: '' })
    const tabLoading = ref(false)
    const saving = ref(false)
    const settingsLoaded = ref(false)
    const settingsError = ref('')
    const paymentMethodLoading = ref(false)
    const paymentMethodsLoaded = ref(false)
    const paymentMethodsError = ref('')
    const paymentMethodVisible = ref(false)
    const paymentMethodMounted = ref(false)
    const paymentMethodKey = ref(0)
    const paymentMethodSubmitting = ref(false)
    const paymentMethodEditing = ref(false)
    const paymentMethods = ref([])
    const paymentMethodDeleting = ref(null)
    const paymentDeleteVisible = ref(false)
    const paymentDeleteMounted = ref(false)
    const paymentDeleteKey = ref(0)
    const paymentDeleteTarget = ref(null)
    const paymentDeleteReason = ref('')
    const paymentDeleteError = ref('')
    const paymentDeleteForm = ref(null)
    const loadedSecrets = Object.fromEntries(LEGACY_CLEARABLE_SECRET_FIELDS.map(key => [key, false]))
    const loadedUapiApiKey = ref('')
    const formState = reactive(defaults())
    const paymentMethodIconCatalogId = ref(null)
    const paymentMethodFormState = ref(emptyPaymentMethod())
    const settingsForm = ref(null)
    const paymentMethodForm = ref(null)
    const settingsFormMounted = ref(true)
    const settingsFormKey = ref(0)
    const settingsDraining = ref(false)
    const { currentUser } = useCurrentUserDisplay()
    let authorizedLogoutEpoch = getCurrentUserLogoutEpoch()
    // Private settings need a confirmed, stable server user id. This display
    // freshness gate never replaces the existing server authorization policy.
    const principal = () => {
      const id = currentUser.value?.id
      if (typeof id !== 'number' && (typeof id !== 'string' || !/^[0-9]+$/.test(id.trim()))) return ''
      const value = Number(id)
      return Number.isSafeInteger(value) && value > 0 && value <= 2147483647 ? `id:${value}` : ''
    }
    const role = () => String(currentUser.value?.role || '').trim().toLowerCase()
    let alive = true
    let mounted = false
    let epoch = 0
    let settingsRead = 0
    let paymentRead = 0
    let settingsWrite = 0
    let paymentWrite = 0
    let paymentDataVersion = 0
    let settingsRenderVersion = 0
    let dialogOwner = null
    let dialogDrain = Promise.resolve()
    let deleteDialogOwner = null
    let deleteDialogDrain = Promise.resolve()
    let refreshPrompt = null
    let dialogPrompt = null
    const canManageSettings = () => alive && getCurrentUserLogoutEpoch() === authorizedLogoutEpoch && Boolean(principal()) && isAdminUser(currentUser.value)
    const captureOwner = () => {
      const ticket = epoch, identity = principal(), privilege = role()
      return () => alive && ticket === epoch && identity === principal() && privilege === role() && canManageSettings()
    }
    const settingsSaveFailure = shallowRef(null)
    const settingsSaveFailureContextKey = ref(0)
    let settingsSaveFailureOwner = () => false
    const clearSettingsSaveFailure = () => {
      settingsSaveFailure.value = null
      settingsSaveFailureOwner = () => false
      settingsSaveFailureContextKey.value += 1
    }
    // This factory captures authority and scalar revisions, never a save activation.
    const captureSettingsSaveFailureOwner = (owns, ticket) => {
      const context = settingsSaveFailureContextKey.value
      return () => owns() && ticket === settingsWrite && context === settingsSaveFailureContextKey.value
    }
    const showSettingsSaveFailure = (carrier, owns) => {
      if (!carrier || !owns()) return
      settingsSaveFailureOwner = owns
      settingsSaveFailure.value = carrier
    }
    const isCurrentSettingsSaveFailure = (failure, context) => settingsSaveFailureOwner() && Boolean(failure)
      && failure === settingsSaveFailure.value && context === settingsSaveFailureContextKey.value
    const settingsReadFailure = shallowRef(null)
    const settingsReadFailureContextKey = ref(0)
    let settingsReadFailureOwner = () => false
    const clearSettingsReadFailure = () => {
      settingsReadFailure.value = null
      settingsReadFailureOwner = () => false
      settingsReadFailureContextKey.value += 1
    }
    const captureSettingsReadFailureOwner = owns => {
      const context = settingsReadFailureContextKey.value
      // A completed read's trace is not an inflight ticket also superseded by Save.
      return () => owns() && context === settingsReadFailureContextKey.value
    }
    const showSettingsReadFailure = (carrier, owns) => {
      if (!carrier || !owns()) return
      settingsReadFailureOwner = owns
      settingsReadFailure.value = carrier
    }
    const isCurrentSettingsReadFailure = (failure, context) => settingsReadFailureOwner() && Boolean(failure)
      && failure === settingsReadFailure.value && context === settingsReadFailureContextKey.value
    const paymentSaveFailure = shallowRef(null)
    const paymentSaveFailureContextKey = ref(0)
    const paymentSaveFailureText = ref('')
    let paymentSaveFailureOwner = () => false
    const clearPaymentSaveFailure = () => {
      paymentSaveFailure.value = null
      paymentSaveFailureText.value = ''
      paymentSaveFailureOwner = () => false
      paymentSaveFailureContextKey.value += 1
    }
    const capturePaymentSaveFailureOwner = ticket => {
      // Never retain dialogOwner/isCurrent: that operation holds snapshot and opener.
      const owns = captureOwner(), key = paymentMethodKey.value
      const context = paymentSaveFailureContextKey.value
      return () => owns() && paymentMethodVisible.value && key === paymentMethodKey.value
        && ticket === paymentWrite && context === paymentSaveFailureContextKey.value
    }
    const showPaymentSaveFailure = (carrier, owns, editing) => {
      if (!carrier || !owns()) return
      paymentSaveFailureOwner = owns
      paymentSaveFailureText.value = editing
        ? '更新支付方式失败，未保存的更改仍保留。'
        : '创建支付方式失败，未保存的更改仍保留。'
      paymentSaveFailure.value = carrier
    }
    const isCurrentPaymentSaveFailure = (failure, context) => paymentSaveFailureOwner() && Boolean(failure)
      && failure === paymentSaveFailure.value && context === paymentSaveFailureContextKey.value
    const paymentListFailure = shallowRef(null)
    const paymentListFailureContextKey = ref(0)
    let paymentListFailureOwner = () => false
    const clearPaymentListFailure = () => {
      paymentListFailure.value = null
      paymentListFailureOwner = () => false
      paymentListFailureContextKey.value += 1
    }
    const capturePaymentListFailureOwner = (owns, ticket) => {
      const context = paymentListFailureContextKey.value
      // Completed-read feedback does not retain a loading/panel/row/operation lease.
      return () => owns() && ticket === paymentRead && context === paymentListFailureContextKey.value
    }
    const showPaymentListFailure = (carrier, owns) => {
      if (!carrier || !owns()) return
      paymentListFailureOwner = owns
      paymentListFailure.value = carrier
    }
    const isCurrentPaymentListFailure = (failure, context) => paymentListFailureOwner() && Boolean(failure)
      && failure === paymentListFailure.value && context === paymentListFailureContextKey.value
    const paymentDeleteFailure = shallowRef(null)
    const paymentDeleteFailureContextKey = ref(0)
    let paymentDeleteFailureOwner = () => false
    const clearPaymentDeleteFailure = () => {
      paymentDeleteFailure.value = null
      paymentDeleteFailureOwner = () => false
      paymentDeleteFailureContextKey.value += 1
    }
    const capturePaymentDeleteFailureOwner = (owns, version) => {
      const context = paymentDeleteFailureContextKey.value
      // A completed failure's copy outlives busy and never retains a Popup/row/operation.
      return () => owns() && version === paymentDataVersion
        && context === paymentDeleteFailureContextKey.value
    }
    const showPaymentDeleteFailure = (carrier, owns) => {
      if (!carrier || !owns()) return
      paymentDeleteFailureOwner = owns
      paymentDeleteFailure.value = carrier
    }
    const isCurrentPaymentDeleteFailure = (failure, context) => paymentDeleteFailureOwner() && Boolean(failure)
      && failure === paymentDeleteFailure.value && context === paymentDeleteFailureContextKey.value
    const paymentMethodFieldErrors = reactive({ name: '', ePayType: '' })
    let paymentFieldFocusVersion = 0
    let paymentCloseFocusVersion = 0
    const clearPaymentMethodFieldErrors = () => {
      paymentMethodFieldErrors.name = ''; paymentMethodFieldErrors.ePayType = ''
      paymentFieldFocusVersion += 1
    }
    const showPaymentFieldError = (field, text) => {
      paymentMethodFieldErrors.name = field === 'name' ? text : ''
      paymentMethodFieldErrors.ePayType = field === 'ePayType' ? text : ''
      const owns = captureOwner(), key = paymentMethodKey.value, ticket = ++paymentFieldFocusVersion
      // Focus owns only safe principal/scalar context, never a dialog snapshot/opener.
      nextTick().then(() => nextTick()).then(() => {
        if (!owns() || !paymentMethodVisible.value || key !== paymentMethodKey.value
          || ticket !== paymentFieldFocusVersion || settingsDraining.value || paymentMethodSubmitting.value) return
        const element = paymentMethodForm.value?.$el || paymentMethodForm.value
        if (!(element instanceof HTMLElement) || !element.isConnected) return
        const input = element.querySelector(`[data-payment-method-field="${field}"] input`)
        if (input instanceof HTMLElement && !input.disabled) input.focus()
      })
    }
    const makeEntry = (extra = () => true) => {
      const owns = captureOwner()
      const isCurrent = () => owns() && !settingsDraining.value && extra()
      return {
        isCurrent,
        guardNative(event) {
          if (isCurrent()) return
          event.preventDefault(); event.stopImmediatePropagation()
        },
        bind: (fn, ...args) => (...events) => isCurrent() ? fn(...args, ...events) : undefined,
      }
    }
    const settingsEntry = shallowRef(makeEntry(() => settingsRenderVersion === 0))
    const paymentPanelEntry = shallowRef(makeEntry())
    const paymentDialogEntry = shallowRef(makeEntry(() => false))
    const paymentMethodAfterClose = shallowRef(null)
    const paymentDeleteEntry = shallowRef(makeEntry(() => false))
    const paymentDeleteAfterClose = shallowRef(null)
    const renewSettingsEntry = () => {
      const version = ++settingsRenderVersion
      settingsEntry.value = makeEntry(() => version === settingsRenderVersion)
    }
    const renewPaymentPanelEntry = () => {
      const version = paymentDataVersion
      paymentPanelEntry.value = makeEntry(() => version === paymentDataVersion && !paymentMethodLoading.value)
    }
    const draftState = reactive({ settings: formState, payment: computed(() => paymentMethodVisible.value ? paymentMethodFormState.value : null) })
    const { currentConfigSnapshot, savedConfigSnapshot, hasUnsavedChanges, requestRouteLeave } = useUnsavedDraft(draftState, { focusTriggerAfterClose: false })
    const SETTINGS_TAB_KEYS = ['site', 'auth', 'payment', 'risk', 'storage', 'notify']
    const { activeTab, setActiveTab } = useQuerySyncedTab(SETTINGS_TAB_KEYS, 'site')
    const savedSettingsObject = computed(() => {
      try { return JSON.parse(savedConfigSnapshot.value || '{}')?.settings || null } catch { return null }
    })
    const settingsFieldsDirty = fields => {
      const saved = savedSettingsObject.value
      if (!saved) return false
      return fields.some(field => JSON.stringify(formState[field]) !== JSON.stringify(saved[field]))
    }
    const settingsTabs = computed(() => [
      { key: 'site', label: '站点与安全', dirty: settingsFieldsDirty(['siteName', 'siteHosts', 'trustedProxies', 'recordEmptyAnswer']) },
      { key: 'auth', label: '注册与登录', dirty: settingsFieldsDirty(['registerEnabled', 'newUserBonusAmount', 'smsLoginEnabled', 'wechatLoginEnabled', 'wechatScanLoginEnabled', 'wechatCodeLoginEnabled', 'wechatDefaultLoginMode', 'wechatApiBaseUrl', 'wechatApiBearerToken', 'wechatCodeStaticQrcodeUrl', 'captchaProvider', 'captchaApiBaseUrl', 'captchaApiKey', 'captchaType', 'smsbaoUsername', 'smsbaoSecret', 'smsbaoCredentialType', 'smsbaoRegionMode', 'smsCodeSignName', 'smsCodeTemplate']) },
      { key: 'payment', label: '支付与退款', dirty: settingsFieldsDirty(['minRechargeAmount', 'epayGatewayUrl', 'epayPartnerId', 'epayPlatformPublicKey', 'epayMerchantPrivateKey', 'siteBaseUrl']) },
      { key: 'risk', label: '风控与归属地', dirty: settingsFieldsDirty(['deviceIdleRevokeAfterDays', 'deviceIdleRevokeAllowUserDisable', 'blacklistEnabled', 'sensitiveWordCheckEnabled', 'uapiApiKey']) },
      { key: 'storage', label: '日志与缓存保留', dirty: settingsFieldsDirty(['maxLogSizeValue', 'maxLogSizeUnit']) },
      { key: 'notify', label: '通知协作', tag: '独立保存' },
    ])
    const markSettingsDraftSaved = (snapshot = JSON.stringify(formState)) => {
      const saved = JSON.parse(savedConfigSnapshot.value || '{}')
      saved.settings = JSON.parse(snapshot)
      savedConfigSnapshot.value = JSON.stringify(saved)
    }
    const markPaymentDraftSaved = () => {
      const saved = JSON.parse(savedConfigSnapshot.value || '{}')
      saved.payment = paymentMethodVisible.value ? { ...paymentMethodFormState.value } : null
      savedConfigSnapshot.value = JSON.stringify(saved)
    }
    const dialogDirty = () => paymentMethodVisible.value && JSON.stringify(paymentMethodFormState.value) !== dialogOwner?.snapshot
    const closeOwnedPrompt = (name) => {
      const prompt = name === 'refresh' ? refreshPrompt : dialogPrompt
      if (!prompt) return
      if (name === 'refresh') refreshPrompt = null
      else dialogPrompt = null
      prompt.resolve(false); prompt.modal?.destroy()
    }
    const confirmOwned = (name, title, owns, content = '放弃将清除当前未保存的编辑。', okText = '放弃更改') => {
      closeOwnedPrompt(name)
      if (!owns()) return Promise.resolve(false)
      return new Promise(resolve => {
        const prompt = { resolve, modal: null }
        if (name === 'refresh') refreshPrompt = prompt
        else dialogPrompt = prompt
        const settle = allow => {
          if ((name === 'refresh' ? refreshPrompt : dialogPrompt) !== prompt) return
          if (name === 'refresh') refreshPrompt = null
          else dialogPrompt = null
          resolve(Boolean(allow && owns())); prompt.modal?.destroy()
        }
        prompt.modal = Modal.confirm({
          title, content, okText, cancelText: okText === '放弃更改' ? '保留编辑' : '取消',
          autoFocusButton: null, focusTriggerAfterClose: false,
          cancelButtonProps: {
            onVnodeMounted({ el }) {
              if ((name === 'refresh' ? refreshPrompt : dialogPrompt) === prompt && owns()) el.focus({ preventScroll: true })
            },
          },
          onOk: () => settle(true), onCancel: () => settle(false),
        })
      })
    }
    // Retire authority and private pixels now. Keep accepted Antd native-input refs
    // alive for two ticks before removing their owned subtree (pending setSelection).
    const hidePrivateForm = (form) => {
      const element = form?.$el || form
      if (!(element instanceof HTMLElement)) return
      const surface = element.closest('[role="dialog"]') || element
      surface.hidden = true; surface.style.display = 'none'
      for (const input of surface.querySelectorAll('input, textarea')) {
        input.value = ''
        if (input.tagName === 'INPUT' && input.type !== 'checkbox' && input.type !== 'radio') input.type = 'password'
      }
      if (surface.contains(document.activeElement)) document.activeElement.blur?.()
    }
    const retirePaymentDialog = () => {
      paymentCloseFocusVersion += 1
      clearPaymentMethodFieldErrors()
      clearPaymentSaveFailure()
      const owner = dialogOwner
      dialogOwner = null
      paymentWrite += 1
      paymentMethodSubmitting.value = false
      paymentDialogEntry.value = makeEntry(() => false)
      paymentMethodAfterClose.value = null
      closeOwnedPrompt('dialog')
      hidePrivateForm(paymentMethodForm.value)
      paymentMethodVisible.value = false
      paymentMethodIconCatalogId.value = null
      paymentMethodFormState.value = emptyPaymentMethod()
      paymentMethodEditing.value = false
      markPaymentDraftSaved()
      if (paymentMethodMounted.value) {
        dialogDrain = nextTick().then(() => nextTick()).then(() => {
          if (dialogOwner || (owner && paymentMethodKey.value !== owner.key)) return
          paymentMethodMounted.value = false
        }).then(() => nextTick())
      }
      return dialogDrain
    }
    const retirePaymentDeleteDialog = () => {
      const owner = deleteDialogOwner
      deleteDialogOwner = null
      paymentDeleteEntry.value = makeEntry(() => false)
      paymentDeleteAfterClose.value = null
      hidePrivateForm(paymentDeleteForm.value)
      paymentDeleteVisible.value = false
      paymentDeleteTarget.value = null
      paymentDeleteReason.value = ''
      paymentDeleteError.value = ''
      if (paymentDeleteMounted.value) {
        deleteDialogDrain = nextTick().then(() => nextTick()).then(() => {
          if (deleteDialogOwner || (owner && paymentDeleteKey.value !== owner.key)) return
          paymentDeleteMounted.value = false
        }).then(() => nextTick())
      }
      return deleteDialogDrain
    }
    // Only short-lived focus metadata: never a dialog snapshot, form or record.
    const makePaymentCloseFocus = (owns, opener, key, read, dataVersion, ticket) => () => {
      if (!owns() || settingsDraining.value || dialogOwner || paymentMethodMounted.value
        || paymentMethodVisible.value || key !== paymentMethodKey.value || read !== paymentRead
        || dataVersion !== paymentDataVersion || ticket !== paymentCloseFocusVersion) return
      if (!(opener instanceof HTMLElement) || !opener.isConnected || opener.tabIndex < 0
        || opener.matches(':disabled, [aria-disabled="true"]')) return
      const active = document.activeElement
      if (active !== document.body && active !== opener) return
      const isVisible = element => {
        for (let node = element; node; node = node.parentElement) {
          const style = window.getComputedStyle(node)
          if (node.hidden || node.inert || node.getAttribute('aria-hidden') === 'true'
            || style.display === 'none' || style.visibility === 'hidden') return false
        }
        return true
      }
      if (!isVisible(opener) || [...document.querySelectorAll('[role="dialog"]')].some(isVisible)) return
      if (active !== opener) opener.focus({ preventScroll: true })
    }
    const derivedNotifyUrl = computed(() => buildAbsoluteURL(formState.siteBaseUrl, notifyPath))
    const derivedReturnUrl = computed(() => buildAbsoluteURL(formState.siteBaseUrl, returnPath))
    const effectiveSensitiveWordKeyConfigured = computed(() => {
      const liveKey = normalizeString(formState.uapiApiKey)
      if (liveKey !== loadedUapiApiKey.value) return hasUsableUapiKey(liveKey)
      return formState.sensitiveWordKeyConfigured || hasUsableUapiKey(liveKey)
    })
    const paymentMethodModalTitle = computed(() => (paymentMethodEditing.value ? '编辑支付方式' : '新增支付方式'))
    const minimumLogSizeValue = computed(() => {
      const unit = LOG_SIZE_UNIT_MAP[formState.maxLogSizeUnit] || LOG_SIZE_UNIT_MAP.GB
      return Math.ceil(MIN_LOG_SIZE_BYTES / unit.bytes)
    })
    const rotating = ref(false)
    const proxyStatus = ref('')
    const proxyStatusLabel = computed(() => ({
      active: '已生效',
      failed: '加载失败，沿用上次配置',
      saved: '已保存，等待生效',
      unknown: '暂时无法核对代理状态',
      changed: '已保存的名单有变化，请刷新核对',
    })[proxyStatus.value] || '等待加载')
    let stopProxyPolling = () => {}
    // Capture only the normalized list from the server and a short-lived
    // owner. Never apply settings or mark the draft saved from a poll.
    const followProxyStatus = (status, entries) => {
      stopProxyPolling()
      proxyStatus.value = status || ''
      if (!['saved', 'failed'].includes(status)) return
      const expected = JSON.stringify(entries)
      const owns = captureOwner()
      const session = getCurrentSessionRevision()
      const controller = new AbortController()
      const current = () => !controller.signal.aborted && owns() && session === getCurrentSessionRevision()
      let timer = null
      let pendingDelay = 3000
      let polling = false
      let done = false
      const isHidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden'
      const schedule = delay => {
        pendingDelay = delay
        window.clearTimeout(timer)
        timer = null
        if (done || !current() || isHidden()) return
        timer = window.setTimeout(poll, delay)
      }
      const onVisibilityChange = () => {
        if (done || !current()) return
        if (isHidden()) {
          window.clearTimeout(timer)
          timer = null
          return
        }
        if (!polling && timer === null) schedule(pendingDelay)
      }
      if (typeof document !== 'undefined') {
        document.addEventListener('visibilitychange', onVisibilityChange)
      }
      stopProxyPolling = () => {
        done = true
        window.clearTimeout(timer)
        timer = null
        if (typeof document !== 'undefined') {
          document.removeEventListener('visibilitychange', onVisibilityChange)
        }
        controller.abort()
        stopProxyPolling = () => {}
      }
      const poll = async () => {
        timer = null
        if (done || !current() || isHidden()) return
        polling = true
        let res
        try { res = await getTrustedProxiesStatus(controller.signal) } catch { /* retry a transient read below */ }
        finally { polling = false }
        if (done || !current()) return
        const next = res?.data?.trustedProxiesStatus
        if (res?.status !== 200 || !Array.isArray(res.data?.trustedProxies) || !['active', 'saved', 'failed'].includes(next)) {
          proxyStatus.value = 'unknown'
          if (res?.status === 401 || res?.status === 403) { stopProxyPolling(); return }
        } else if (JSON.stringify(res.data.trustedProxies) !== expected) {
          proxyStatus.value = 'changed'
          stopProxyPolling()
          return
        } else {
          proxyStatus.value = next
          if (next === 'active') { stopProxyPolling(); return }
        }
        schedule(proxyStatus.value === 'saved' ? 3000 : 10000)
      }
      schedule(3000)
    }
    const searchIndex = ref({})
    const indexLabel = computed(() => ({ ready: 'Elasticsearch 正常', disabled: '数据库检索', fallback: '已回退数据库', building: '正在构建', syncing: '正在同步' })[searchIndex.value.state] || '数据库检索')
    const splitLines = value => [...new Set(String(value || '').split(/[\n,，;；]/).map(s => s.trim()).filter(Boolean))]
    let savedHosts = ''
    const rotateKey = async () => {
      if (rotating.value || !settingsLoaded.value || !canManageSettings() || hasUnsavedChanges.value) return
      const owns = captureOwner()
      if (!await confirmOwned('dialog', '更换 JWT 签名密钥？', owns, '所有网页登录（包括当前管理员）将立即失效，需要重新登录。', '确认更换') || !owns()) return
      rotating.value = true
      try {
        const res = await rotateJWTSecret()
        if (!owns()) return
        if (res.status !== 200) { message.error('更换失败，请刷新核对'); return }
        const adminEntry = getStoredCurrentUser()?.adminEntry === true
        clearStoredCurrentUser()
        window.location.replace(adminEntry ? '/admin-login' : '/login')
      } catch { if (owns()) message.error('未能确认更换结果，请刷新核对') }
      finally { rotating.value = false }
    }
    const applyDetail = (data = {}) => {
      savedHosts = formState.siteHosts = (data.siteHosts || []).join('\n')
      formState.trustedProxies = (data.trustedProxies || []).join('\n')
      formState.recordEmptyAnswer = data.recordEmptyAnswer === true
      followProxyStatus(data.trustedProxiesStatus, data.trustedProxies || [])
      searchIndex.value = data.searchIndex || {}
      formState.siteName = data.siteName || '题库'
      const maxLogSize = splitMaxLogSizeBytes(data.maxLogSizeBytes)
      formState.maxLogSizeValue = maxLogSize.value
      formState.maxLogSizeUnit = maxLogSize.unit
      formState.registerEnabled = !!data.registerEnabled
      formState.newUserBonusAmount = Number(data.newUserBonusAmount || 0)
      formState.minRechargeAmount = normalizeMinRechargeAmount(data.minRechargeAmount)
      formState.deviceIdleRevokeAfterDays = Number.isInteger(data.deviceIdleRevokeAfterDays) ? data.deviceIdleRevokeAfterDays : 10
      formState.deviceIdleRevokeAllowUserDisable = Boolean(data.deviceIdleRevokeAllowUserDisable)
      // 黑名单总开关：与其它布尔开关同规则 —— 只认显式 true。
      // 后端 resolveBoolSettingInput 对 nil 保持现值，这里读回的是落库后的真实值。
      formState.blacklistEnabled = data.blacklistEnabled === true
      formState.sensitiveWordCheckEnabled = data.sensitiveWordCheckEnabled === true
      formState.sensitiveWordCheckConfigured = data.sensitiveWordCheckConfigured === true
      formState.sensitiveWordKeyConfigured = typeof data.sensitiveWordKeyConfigured === 'boolean'
        ? data.sensitiveWordKeyConfigured
        : (data.sensitiveWordCheckConfigured === true || hasUsableUapiKey(data.uapiApiKey))
      formState.epayVersion = 'v2'
      formState.epayGatewayUrl = data.epayGatewayUrl || ''
      formState.epayPartnerId = data.epayPartnerId || ''
      formState.epayPlatformPublicKey = data.epayPlatformPublicKey || ''
      formState.epayMerchantPrivateKey = data.epayMerchantPrivateKey || ''
      formState.siteBaseUrl = inferSiteBaseURL(data)
      formState.epayNotifyUrl = data.epayNotifyUrl || ''
      formState.epayReturnUrl = data.epayReturnUrl || ''
      formState.smsProvider = data.smsProvider || 'smsbao'
      formState.smsbaoUsername = data.smsbaoUsername || ''
      formState.smsbaoSecret = data.smsbaoSecret || ''
      formState.smsCodeSignName = data.smsCodeSignName || ''
      formState.smsCodeTemplate = data.smsCodeTemplate || ''
      formState.smsLoginEnabled = !!data.smsLoginEnabled
      formState.wechatScanLoginEnabled = !!data.wechatScanLoginEnabled
      formState.wechatCodeLoginEnabled = !!data.wechatCodeLoginEnabled
      formState.wechatLoginEnabled = !!data.wechatLoginEnabled
      formState.wechatDefaultLoginMode = data.wechatDefaultLoginMode || (formState.wechatScanLoginEnabled ? 'scan' : 'code')
      formState.wechatCodeStaticQrcodeUrl = data.wechatCodeStaticQrcodeUrl || ''
      formState.wechatApiBaseUrl = data.wechatApiBaseUrl || ''
      formState.wechatApiBearerToken = data.wechatApiBearerToken || ''
      formState.captchaProvider = data.captchaProvider || 'remote'
      formState.captchaApiBaseUrl = data.captchaApiBaseUrl || 'https://captcha.api.zelly.cn'
      formState.captchaApiKey = data.captchaApiKey || ''
      formState.captchaType = data.captchaType || 'RANDOM'
      formState.smsbaoCredentialType = data.smsbaoCredentialType || 'apikey'
      formState.smsbaoRegionMode = data.smsbaoRegionMode || 'auto'
      // 明文回填（系统设置页仅管理员可见），密码框负责隐藏显示。
      formState.uapiApiKey = data.uapiApiKey || ''
      loadedUapiApiKey.value = normalizeString(formState.uapiApiKey)
      for (const field of LEGACY_CLEARABLE_SECRET_FIELDS) {
        loadedSecrets[field] = normalizeString(formState[field]).length > 0
      }
    }


    const loadSettings = () => {
      if (!canManageSettings() || settingsDraining.value || saving.value) return
      const owns = captureOwner(), ticket = ++settingsRead
      const before = JSON.stringify(formState)
      clearSettingsSaveFailure()
      clearSettingsReadFailure()
      const ownsFailure = captureSettingsReadFailureOwner(owns)
      let failure = null
      tabLoading.value = true; settingsError.value = ''
      return Promise.resolve().then(() => {
        if (!owns()) return null
        return getSystemSettings({ errorFeedback: 'local' }).catch(error => {
          // Only this GET rejection projects metadata, not applyDetail/cache errors.
          if (owns() && ticket === settingsRead) failure = projectSettingsSaveFailure(error)
          throw error
        })
      }).then(res => {
        if (!owns() || ticket !== settingsRead) return
        if (res?.status !== 200 || !res.data || typeof res.data !== 'object' || Array.isArray(res.data)) {
          settingsError.value = '获取系统设置失败，请重试；未加载成功前不能保存。'
          showSettingsReadFailure(projectSettingsSaveFailure(res), ownsFailure)
          return
        }
        // A refresh may finish after this same admin has resumed typing. Keep the
        // newer draft instead of replacing it with the older server snapshot.
        if (JSON.stringify(formState) !== before) return
        applyDetail(res.data)
        settingsLoaded.value = true
        markSettingsDraftSaved()
        renewSettingsEntry()
      }).catch(() => {
        if (owns() && ticket === settingsRead) {
          settingsError.value = '获取系统设置失败，请重试；未加载成功前不能保存。'
          showSettingsReadFailure(failure, ownsFailure)
        }
      }).finally(() => { if (owns() && ticket === settingsRead) tabLoading.value = false })
    }
    const loadPaymentMethods = () => {
      if (!canManageSettings() || settingsDraining.value) return
      const owns = captureOwner(), ticket = ++paymentRead
      clearPaymentListFailure()
      const ownsFailure = capturePaymentListFailureOwner(owns, ticket)
      let failure = null
      clearPaymentDeleteFailure()
      paymentDataVersion += 1
      renewPaymentPanelEntry()
      paymentMethodLoading.value = true; paymentMethodsError.value = ''
      return Promise.resolve().then(() => {
        if (!owns()) return null
        return getPaymentMethods({ errorFeedback: 'local' }).catch(error => {
          // Only this GET rejection projects metadata, not sorting/local exceptions.
          if (owns() && ticket === paymentRead) failure = projectSettingsSaveFailure(error)
          throw error
        })
      }).then(res => {
        if (!owns() || ticket !== paymentRead) return
        if (res?.status !== 200 || !Array.isArray(res.data)) {
          paymentMethodsError.value = '获取支付方式失败，请重试。'
          showPaymentListFailure(projectSettingsSaveFailure(res), ownsFailure)
          return
        }
        paymentMethods.value = sortPaymentMethodsForDisplay(res.data)
        paymentMethodsLoaded.value = true
      }).catch(() => {
        if (owns() && ticket === paymentRead) {
          paymentMethodsError.value = '获取支付方式失败，请重试。'
          showPaymentListFailure(failure, ownsFailure)
        }
      }).finally(() => {
        if (!owns() || ticket !== paymentRead) return
        paymentMethodLoading.value = false; renewPaymentPanelEntry()
      })
    }
    const fillBaseUrlFromBrowser = () => {
      if (!canManageSettings() || settingsDraining.value || !settingsLoaded.value) return
      if (typeof window === 'undefined' || !window.location) { message.error('当前无法获取浏览器地址栏'); return }
      const siteBaseUrl = window.location.origin || ''
      if (formState.siteBaseUrl !== siteBaseUrl) clearSettingsSaveFailure()
      formState.siteBaseUrl = siteBaseUrl
      message.success('已从浏览器地址栏获取站点地址')
    }
    const updateSetting = (field, value) => {
      if (canManageSettings() && !settingsDraining.value && settingsLoaded.value && !saving.value) {
        if (formState[field] !== value) clearSettingsSaveFailure()
        if (field === 'wechatLoginEnabled') {
          if (!value) {
            formState.wechatScanLoginEnabled = false
            formState.wechatCodeLoginEnabled = false
            formState.wechatLoginEnabled = false
          } else {
            if (!formState.wechatScanLoginEnabled && !formState.wechatCodeLoginEnabled) {
              if (formState.wechatDefaultLoginMode === 'code') formState.wechatCodeLoginEnabled = true
              else formState.wechatScanLoginEnabled = true
            }
            formState.wechatLoginEnabled = true
          }
          return
        }
        formState[field] = value
      }
    }
    const updatePaymentField = (field, value) => {
      if (dialogOwner?.isCurrent() && !paymentMethodSubmitting.value) {
        if (paymentMethodFormState.value[field] !== value) {
          clearPaymentSaveFailure()
          paymentFieldFocusVersion += 1
          if (field === 'name' || field === 'ePayType') paymentMethodFieldErrors[field] = ''
        }
        paymentMethodFormState.value[field] = value
      }
    }
    const handleLoad = async () => {
      if (!canManageSettings() || settingsDraining.value || saving.value) return
      const owns = captureOwner()
      if (hasUnsavedChanges.value && !await confirmOwned('refresh', '有未保存的更改，确认刷新？', owns)) return
      if (!owns() || settingsDraining.value) return
      await retirePaymentDialog()
      await retirePaymentDeleteDialog()
      if (!owns()) return
      loadSettings(); loadPaymentMethods()
    }
    const handleSave = () => {
      if (!canManageSettings() || settingsDraining.value || !settingsLoaded.value || tabLoading.value || saving.value) return

      const maxLogSizeBytes = composeMaxLogSizeBytes(formState.maxLogSizeValue, formState.maxLogSizeUnit)
      if (!Number.isSafeInteger(maxLogSizeBytes) || maxLogSizeBytes < MIN_LOG_SIZE_BYTES) {
        message.error('最大日志大小必须是不小于 200MB 的整数')
        return
      }
      const siteBaseUrl = trimTrailingSlash(formState.siteBaseUrl)
      const notifyUrl = buildAbsoluteURL(siteBaseUrl, notifyPath)
      const returnUrl = buildAbsoluteURL(siteBaseUrl, returnPath)
      const wechatScanLoginEnabled = !!formState.wechatScanLoginEnabled
      const wechatCodeLoginEnabled = !!formState.wechatCodeLoginEnabled
      const wechatLoginEnabled = !!formState.wechatLoginEnabled && (wechatScanLoginEnabled || wechatCodeLoginEnabled)
      let wechatDefaultLoginMode = normalizeString(formState.wechatDefaultLoginMode || 'scan')
      if (wechatDefaultLoginMode === 'code' && !wechatCodeLoginEnabled) {
        wechatDefaultLoginMode = wechatScanLoginEnabled ? 'scan' : 'code'
      }
      if (wechatDefaultLoginMode !== 'code' && !wechatScanLoginEnabled && wechatCodeLoginEnabled) {
        wechatDefaultLoginMode = 'code'
      }
      const minRechargeAmount = normalizeMinRechargeAmount(formState.minRechargeAmount)
      if (!Number.isFinite(minRechargeAmount) || minRechargeAmount <= 0) {
        message.error('充值最低金额必须是大于 0 的有效金额')
        return
      }
      // 4 个旧式密钥在后端空串会保持原值，清空已有值时显式发送 "__CLEAR__"。
      const serializeLegacySecret = field => {
        const value = normalizeString(formState[field])
        if (value === '' && loadedSecrets[field]) return SECRET_CLEAR_MARKER
        return value
      }
      const payload = {
        siteName: normalizeString(formState.siteName || '题库'),
        siteHosts: splitLines(formState.siteHosts), trustedProxies: splitLines(formState.trustedProxies), recordEmptyAnswer: formState.recordEmptyAnswer,
        maxLogSizeBytes,
        registerEnabled: !!formState.registerEnabled,
        newUserBonusAmount: normalizeBonusAmount(formState.newUserBonusAmount),
        minRechargeAmount,
        deviceIdleRevokeAfterDays: formState.deviceIdleRevokeAfterDays,
        deviceIdleRevokeAllowUserDisable: formState.deviceIdleRevokeAllowUserDisable,
        epayVersion: 'v2',
        epayGatewayUrl: normalizeString(formState.epayGatewayUrl),
        epayPartnerId: normalizeString(formState.epayPartnerId),
        epayPlatformPublicKey: normalizeString(formState.epayPlatformPublicKey),
        epayMerchantPrivateKey: serializeLegacySecret('epayMerchantPrivateKey'),
        epayNotifyUrl: notifyUrl,
        epayReturnUrl: returnUrl,
        smsProvider: normalizeString(formState.smsProvider || 'smsbao'),
        smsbaoUsername: normalizeString(formState.smsbaoUsername),
        smsbaoSecret: serializeLegacySecret('smsbaoSecret'),
        smsCodeSignName: normalizeString(formState.smsCodeSignName),
        smsCodeTemplate: normalizeString(formState.smsCodeTemplate),
        smsLoginEnabled: !!formState.smsLoginEnabled,
        wechatLoginEnabled,
        wechatScanLoginEnabled,
        wechatCodeLoginEnabled,
        wechatDefaultLoginMode,
        wechatCodeStaticQrcodeUrl: normalizeString(formState.wechatCodeStaticQrcodeUrl),
        wechatApiBaseUrl: normalizeString(formState.wechatApiBaseUrl),
        wechatApiBearerToken: serializeLegacySecret('wechatApiBearerToken'),
        captchaProvider: normalizeString(formState.captchaProvider || 'remote'),
        captchaApiBaseUrl: normalizeString(formState.captchaApiBaseUrl || 'https://captcha.api.zelly.cn'),
        captchaApiKey: serializeLegacySecret('captchaApiKey'),
        captchaType: normalizeString(formState.captchaType || 'RANDOM'),
        smsbaoCredentialType: normalizeString(formState.smsbaoCredentialType || 'apikey'),
        smsbaoRegionMode: normalizeString(formState.smsbaoRegionMode || 'auto'),
        // 明文提交；留空即为清空密钥（不做脱敏占位符的特殊处理）。
        uapiApiKey: normalizeString(formState.uapiApiKey),
        // 显式提交布尔值：后端用 *bool 区分「未提交」与「提交 false」。
        blacklistEnabled: !!formState.blacklistEnabled,
        sensitiveWordCheckEnabled: !!formState.sensitiveWordCheckEnabled,
      }

      const owns = captureOwner(), ticket = ++settingsWrite
      const snapshot = JSON.stringify(formState)
      clearSettingsSaveFailure()
      const ownsFailure = captureSettingsSaveFailureOwner(owns, ticket)
      let failure = null
      // Supersede older reads before writing a fully captured payload. An executed
      // request is not cancelled; only this page's stale display authority retires.
      settingsRead += 1; tabLoading.value = false; saving.value = true
      return Promise.resolve().then(async () => {
        if (!owns()) return null
        if (formState.siteHosts !== savedHosts && payload.siteHosts.length) {
          const preview = await checkSiteHostConflicts(payload.siteHosts)
          if (!owns() || ticket !== settingsWrite) return null
          if (preview?.status !== 200) { message.error(preview?.message || '无法核对站点占用'); return { cancelled: true } }
          const count = Number(preview.data?.count)
          if (count > 0 && !await confirmOwned('dialog', '保留站点将暂停 ' + count + ' 个短地址', owns, '保存后需要更换或重新生成短地址。已建立的租约继续有效。', '确认保存')) return { cancelled: true }
        }
        if (!owns() || ticket !== settingsWrite) return null
        return updateSystemSettings(payload, { errorFeedback: 'local' }).catch(error => {
          // Only this PUT rejection may project metadata; local processing errors may not.
          if (owns() && ticket === settingsWrite) failure = projectSettingsSaveFailure(error)
          throw error
        })
      }).then(res => {
        if (!owns() || ticket !== settingsWrite || res?.cancelled) return
        if (res?.status === 200) {
          const data = res.data && typeof res.data === 'object' && !Array.isArray(res.data) ? res.data : null
          if (typeof data?.siteName === 'string') applySiteName(data.siteName)
          const unchanged = JSON.stringify(formState) === snapshot
          if (unchanged && data) {
            if (Number.isSafeInteger(Number(data.maxLogSizeBytes)) && Number(data.maxLogSizeBytes) >= MIN_LOG_SIZE_BYTES) {
              const split = splitMaxLogSizeBytes(data.maxLogSizeBytes)
              formState.maxLogSizeValue = split.value
              formState.maxLogSizeUnit = split.unit
            }
            if (typeof data.blacklistEnabled === 'boolean') formState.blacklistEnabled = data.blacklistEnabled
            if (typeof data.sensitiveWordCheckEnabled === 'boolean') formState.sensitiveWordCheckEnabled = data.sensitiveWordCheckEnabled
            if (typeof data.sensitiveWordCheckConfigured === 'boolean') formState.sensitiveWordCheckConfigured = data.sensitiveWordCheckConfigured
            if (typeof data.sensitiveWordKeyConfigured === 'boolean') formState.sensitiveWordKeyConfigured = data.sensitiveWordKeyConfigured
            if (typeof data.smsLoginEnabled === 'boolean') formState.smsLoginEnabled = data.smsLoginEnabled
            if (typeof data.wechatScanLoginEnabled === 'boolean') formState.wechatScanLoginEnabled = data.wechatScanLoginEnabled
            if (typeof data.wechatCodeLoginEnabled === 'boolean') formState.wechatCodeLoginEnabled = data.wechatCodeLoginEnabled
            if (typeof data.wechatLoginEnabled === 'boolean') formState.wechatLoginEnabled = data.wechatLoginEnabled
            if (typeof data.wechatDefaultLoginMode === 'string' && data.wechatDefaultLoginMode) formState.wechatDefaultLoginMode = data.wechatDefaultLoginMode
            for (const key of ['epayPlatformPublicKey', ...LEGACY_CLEARABLE_SECRET_FIELDS, 'uapiApiKey']) {
              if (typeof data[key] === 'string') formState[key] = data[key]
            }
          }
          for (const field of LEGACY_CLEARABLE_SECRET_FIELDS) {
            if (data && typeof data[field] === 'string') {
              loadedSecrets[field] = normalizeString(data[field]).length > 0
            } else {
              loadedSecrets[field] = payload[field] !== '' && payload[field] !== SECRET_CLEAR_MARKER
            }
          }
          loadedUapiApiKey.value = data && typeof data.uapiApiKey === 'string'
            ? normalizeString(data.uapiApiKey)
            : payload.uapiApiKey
          if (unchanged && !(data && typeof data.sensitiveWordKeyConfigured === 'boolean')) {
            formState.sensitiveWordKeyConfigured = hasUsableUapiKey(loadedUapiApiKey.value)
          }
          savedHosts = formState.siteHosts
          followProxyStatus(data?.trustedProxiesStatus, data?.trustedProxies || payload.trustedProxies)
          searchIndex.value = data?.searchIndex || searchIndex.value
          try { window.localStorage.setItem('tiku-site-hosts-revision', String(Date.now())) } catch { /* focus refresh also checks for changes */ }
          message.success('保存成功')
          // Do not GET over a newer draft or read back secrets into a retired form.
          markSettingsDraftSaved(unchanged ? JSON.stringify(formState) : snapshot)
        } else {
          showSettingsSaveFailure(projectSettingsSaveFailure(res), ownsFailure)
          message.error(res?.status === 400 && res.message ? res.message : '保存失败，请重试；未保存的更改仍保留。')
        }
      }).catch(() => {
        if (owns() && ticket === settingsWrite) {
          showSettingsSaveFailure(failure, ownsFailure)
          message.error('保存失败，请重试；未保存的更改仍保留。')
        }
      }).finally(() => { if (owns() && ticket === settingsWrite) saving.value = false })
    }
    const handleLoadPaymentMethods = () => loadPaymentMethods()
    const openPaymentMethodModal = async (record, event) => {
      if (!canManageSettings() || settingsDraining.value || !paymentMethodsLoaded.value) return
      const owns = captureOwner()
      if (dialogDirty() && !await confirmOwned('dialog', '有未保存的支付方式，确认放弃？', () => owns() && Boolean(dialogOwner?.isCurrent()))) return
      if (!owns()) return
      await retirePaymentDialog()
      if (!owns() || settingsDraining.value) return
      paymentMethodEditing.value = Boolean(record)
      paymentMethodFormState.value = record ? { id: record.id, name: record.name || '', iconSVG: record.iconSvg || '',
        ePayType: record.epayType || '', enabled: !!record.enabled, sort: Number(record.sort || 0), remark: record.remark || '' } : emptyPaymentMethod()
      const owner = { key: ++paymentMethodKey.value, owns, snapshot: JSON.stringify(paymentMethodFormState.value), opener: event?.currentTarget || document.activeElement }
      owner.isCurrent = () => owns() && dialogOwner === owner && paymentMethodVisible.value && owner.key === paymentMethodKey.value
      dialogOwner = owner
      paymentMethodMounted.value = true; paymentMethodVisible.value = true
      paymentDialogEntry.value = makeEntry(owner.isCurrent)
      paymentMethodAfterClose.value = () => {
        if (owns() && dialogOwner === owner && !paymentMethodVisible.value) retirePaymentDialog()
      }
      markPaymentDraftSaved()
    }
    const openCreatePaymentMethodModal = event => openPaymentMethodModal(null, event)
    const openEditPaymentMethodModal = (record, event) => openPaymentMethodModal(record, event)
    const closePaymentMethodModal = async () => {
      const owner = dialogOwner
      if (!owner?.isCurrent()) return
      paymentFieldFocusVersion += 1 // An owned dirty-close prompt must not lose focus to an older rejection.
      const dirty = dialogDirty(), restoreFocus = !dirty && !paymentMethodSubmitting.value
      if (dirty && !await confirmOwned('dialog', '有未保存的支付方式，确认关闭？', owner.isCurrent)) return
      if (!owner.isCurrent()) return
      if (!restoreFocus) { retirePaymentDialog(); return }
      const owns = owner.owns, opener = owner.opener, key = owner.key
      const read = paymentRead, dataVersion = paymentDataVersion
      const drain = retirePaymentDialog(), ticket = paymentCloseFocusVersion
      return drain.then(makePaymentCloseFocus(owns, opener, key, read, dataVersion, ticket))
    }
    const handlePaymentIconSelect = id => {
      if (!dialogOwner?.isCurrent() || paymentMethodSubmitting.value) return
      try {
        const svg = serializePaymentIcon(id)
        if (!isSafePaymentIcon(svg)) throw new Error(PAYMENT_ICON_ERROR)
        if (paymentMethodFormState.value.iconSVG !== svg) { clearPaymentSaveFailure(); paymentFieldFocusVersion += 1 }
        paymentMethodFormState.value.iconSVG = svg; paymentMethodIconCatalogId.value = id
      } catch { message.error(PAYMENT_ICON_ERROR) }
    }
    const handlePaymentIconTextChange = () => { if (dialogOwner?.isCurrent() && !paymentMethodSubmitting.value) paymentMethodIconCatalogId.value = null }
    const handleSubmitPaymentMethod = () => {
      const owner = dialogOwner
      if (!owner?.isCurrent() || paymentMethodSubmitting.value) return
      paymentFieldFocusVersion += 1
      if (!isSafePaymentIcon(paymentMethodFormState.value.iconSVG)) { message.warning(PAYMENT_ICON_ERROR); return }
      const payload = normalizePaymentMethodForm(paymentMethodFormState.value)
      if (!payload.name) { showPaymentFieldError('name', '请输入支付方式名称'); message.warning('请输入支付方式名称'); return }
      if (!payload.epayType) { showPaymentFieldError('ePayType', '请输入易支付通道值'); message.warning('请输入易支付通道值'); return }
      clearPaymentMethodFieldErrors()
      const editing = paymentMethodEditing.value, ticket = ++paymentWrite
      clearPaymentSaveFailure()
      const ownsFailure = capturePaymentSaveFailureOwner(ticket)
      let failure = null
      paymentMethodSubmitting.value = true
      return Promise.resolve().then(() => {
        if (!owner.isCurrent()) return null
        const request = editing
          ? updatePaymentMethod(payload, { errorFeedback: 'local' })
          : createPaymentMethod(payload, { errorFeedback: 'local' })
        return request.catch(error => {
          // Only an actual create/update API failure may project safe metadata.
          if (owner.isCurrent() && ticket === paymentWrite) failure = projectSettingsSaveFailure(error)
          throw error
        })
      }).then(res => {
        if (!owner.isCurrent() || ticket !== paymentWrite) return
        if (res?.status === 200) {
          message.success(editing ? '更新支付方式成功' : '创建支付方式成功')
          retirePaymentDialog(); loadPaymentMethods()
        } else {
          showPaymentSaveFailure(projectSettingsSaveFailure(res), ownsFailure, editing)
          message.error(editing ? '更新支付方式失败，未保存的更改仍保留。' : '创建支付方式失败，未保存的更改仍保留。')
        }
      }).catch(() => {
        if (owner.isCurrent() && ticket === paymentWrite) {
          showPaymentSaveFailure(failure, ownsFailure, editing)
          message.error(editing ? '更新支付方式失败，未保存的更改仍保留。' : '创建支付方式失败，未保存的更改仍保留。')
        }
      }).finally(() => { if (owner.isCurrent() && ticket === paymentWrite) paymentMethodSubmitting.value = false })
    }
    const setPaymentDeleteReason = value => {
      if (!deleteDialogOwner?.isCurrent() || paymentMethodDeleting.value !== null) return
      paymentDeleteReason.value = String(value ?? '')
      if (paymentDeleteError.value) paymentDeleteError.value = ''
    }
    const closePaymentDeleteModal = () => {
      if (paymentMethodDeleting.value !== null) return
      retirePaymentDeleteDialog()
    }
    const handleDeletePaymentMethod = id => {
      if (!canManageSettings() || settingsDraining.value || !paymentMethodsLoaded.value || paymentMethodLoading.value || paymentMethodDeleting.value !== null) return
      const target = paymentMethods.value.find(row => row.id === id)
      if (!target) return
      const owns = captureOwner(), version = paymentDataVersion
      paymentDeleteTarget.value = { id: target.id, name: target.name || '', epayType: target.epayType || '' }
      paymentDeleteReason.value = ''
      paymentDeleteError.value = ''
      const owner = { key: ++paymentDeleteKey.value, owns, version, id: target.id }
      owner.isCurrent = () => owns() && deleteDialogOwner === owner && paymentDeleteVisible.value && owner.key === paymentDeleteKey.value && version === paymentDataVersion
      deleteDialogOwner = owner
      paymentDeleteMounted.value = true
      paymentDeleteVisible.value = true
      paymentDeleteEntry.value = makeEntry(owner.isCurrent)
      paymentDeleteAfterClose.value = () => {
        if (owns() && deleteDialogOwner === owner && !paymentDeleteVisible.value) retirePaymentDeleteDialog()
      }
    }
    const confirmDeletePaymentMethod = () => {
      const owner = deleteDialogOwner
      if (!owner?.isCurrent() || paymentMethodDeleting.value !== null) return
      const reason = normalizeString(paymentDeleteReason.value)
      if (Array.from(reason).length < 2) {
        paymentDeleteError.value = '请填写至少 2 个字的删除原因'
        return
      }
      paymentDeleteError.value = ''
      const id = owner.id, owns = owner.owns, version = owner.version
      const isCurrent = () => owns() && version === paymentDataVersion
      clearPaymentDeleteFailure()
      const ownsFailure = capturePaymentDeleteFailureOwner(owns, version)
      let failure = null
      paymentMethodDeleting.value = id
      return Promise.resolve().then(() => {
        if (!isCurrent()) return null
        return deletePaymentMethod({ id, reason }, { errorFeedback: 'local' }).catch(error => {
          // Only this DELETE rejection projects metadata, not list/reload exceptions.
          if (isCurrent()) failure = projectSettingsSaveFailure(error)
          throw error
        })
      }).then(res => {
        if (!isCurrent()) return
        retirePaymentDeleteDialog()
        if (res?.status === 200) { message.success('删除支付方式成功'); loadPaymentMethods() }
        else {
          showPaymentDeleteFailure(projectSettingsSaveFailure(res), ownsFailure)
          message.error('删除支付方式失败，请重试。')
        }
      }).catch(() => {
        if (isCurrent()) {
          retirePaymentDeleteDialog()
          showPaymentDeleteFailure(failure, ownsFailure)
          message.error('删除支付方式失败，请重试。')
        }
      })
        .finally(() => { if (owns() && paymentMethodDeleting.value === id) paymentMethodDeleting.value = null })
    }
    const retireScope = () => {
      stopProxyPolling()
      proxyStatus.value = ''
      clearPaymentListFailure()
      clearPaymentDeleteFailure()
      clearSettingsReadFailure()
      clearSettingsSaveFailure()
      epoch += 1; settingsRead += 1; paymentRead += 1; settingsWrite += 1; paymentDataVersion += 1
      settingsDraining.value = true
      hidePrivateForm(settingsForm.value)
      retirePaymentDialog()
      retirePaymentDeleteDialog()
      closeOwnedPrompt('refresh')
      requestRouteLeave({ path: '/login' }) // settles only useUnsavedDraft's owned prompt
      Object.assign(formState, defaults())
      loadedUapiApiKey.value = ''
      for (const field of LEGACY_CLEARABLE_SECRET_FIELDS) loadedSecrets[field] = false
      paymentMethods.value = []; settingsLoaded.value = false; paymentMethodsLoaded.value = false
      tabLoading.value = false; saving.value = false; paymentMethodLoading.value = false; paymentMethodDeleting.value = null
      settingsError.value = ''; paymentMethodsError.value = ''
      savedConfigSnapshot.value = currentConfigSnapshot.value
      renewSettingsEntry(); renewPaymentPanelEntry()
      const ticket = epoch
      nextTick().then(() => nextTick()).then(async () => {
        if (!alive || ticket !== epoch) return
        settingsFormMounted.value = false
        await nextTick()
        if (!alive || ticket !== epoch) return
        settingsFormKey.value += 1; settingsFormMounted.value = true; settingsDraining.value = false
        renewSettingsEntry(); renewPaymentPanelEntry()
        if (mounted && canManageSettings()) { loadSettings(); loadPaymentMethods() }
      })
    }
    watch(() => [principal(), role(), getCurrentUserLogoutEpoch()], (next, previous) => {
      const identityChanged = next[0] !== previous[0] || next[1] !== previous[1]
      const logoutChanged = next[2] !== previous[2]
      if (!identityChanged && !logoutChanged) return
      // Residual cache cannot re-authorize a logged-out entry. Preserve the
      // existing same-view recovery only for a later stable administrator.
      if (identityChanged && !logoutChanged && next[0] && isAdminUser(currentUser.value)) authorizedLogoutEpoch = next[2]
      retireScope()
    }, { flush: 'sync' })
    watch(() => [formState.wechatScanLoginEnabled, formState.wechatCodeLoginEnabled], ([scanEnabled, codeEnabled]) => {
      if (!scanEnabled && !codeEnabled) { formState.wechatLoginEnabled = false; return }
      if (!formState.wechatLoginEnabled) formState.wechatLoginEnabled = true
      if (formState.wechatDefaultLoginMode === 'code' && !codeEnabled) formState.wechatDefaultLoginMode = scanEnabled ? 'scan' : 'code'
      else if (formState.wechatDefaultLoginMode !== 'code' && !scanEnabled && codeEnabled) formState.wechatDefaultLoginMode = 'code'
    }, { flush: 'sync' })
    onMounted(() => { mounted = true; if (canManageSettings()) { loadSettings(); loadPaymentMethods() } })
    onBeforeUnmount(() => { alive = false; mounted = false; retireScope() })
    return {
      activeTab, setActiveTab, settingsTabs,
      paymentMethodFieldErrors,
      paymentListFailure, paymentListFailureContextKey, isCurrentPaymentListFailure,
      paymentDeleteFailure, paymentDeleteFailureContextKey, isCurrentPaymentDeleteFailure,
      paymentSaveFailure, paymentSaveFailureContextKey, paymentSaveFailureText, isCurrentPaymentSaveFailure,
      settingsReadFailure, settingsReadFailureContextKey, isCurrentSettingsReadFailure,
      settingsSaveFailure, settingsSaveFailureContextKey, isCurrentSettingsSaveFailure,
      fieldId, rotating, rotateKey, searchIndex, proxyStatus, proxyStatusLabel, indexLabel,
      paymentMethodIconCatalogId, settingsEntry, paymentPanelEntry, paymentDialogEntry, paymentMethodAfterClose,
      paymentDeleteForm, paymentDeleteVisible, paymentDeleteMounted, paymentDeleteKey,
      paymentDeleteTarget, paymentDeleteReason, paymentDeleteError, paymentDeleteEntry, paymentDeleteAfterClose,
      setPaymentDeleteReason, closePaymentDeleteModal, confirmDeletePaymentMethod,
      effectiveSensitiveWordKeyConfigured,
      settingsForm, settingsFormMounted, settingsFormKey, settingsDraining,
      paymentMethodForm, paymentMethodMounted, paymentMethodKey, paymentMethodDeleting,
      settingsLoaded, settingsError, paymentMethodsLoaded, paymentMethodsError, canManageSettings,
      hasUnsavedChanges, requestRouteLeave,
      labelCol: { style: { width: '164px' } }, wrapperCol: { span: 14 },
      paymentMethodLabelCol: { style: { width: '110px' } }, paymentMethodWrapperCol: { span: 17 },
      useRemoteCaptcha: computed(() => formState.captchaProvider !== 'local'),
      tabLoading, saving, paymentMethodLoading, paymentMethodVisible, paymentMethodSubmitting, paymentMethodEditing,
      paymentMethods, formState, MIN_LOG_SIZE_BYTES, LOG_SIZE_UNITS, minimumLogSizeValue, parseIntegerInput,
      paymentMethodFormState, derivedNotifyUrl, derivedReturnUrl, paymentMethodModalTitle,
      loadSettings, loadPaymentMethods, fillBaseUrlFromBrowser, updateSetting, updatePaymentField,
      handleLoad, handleSave, handleLoadPaymentMethods, openCreatePaymentMethodModal, openEditPaymentMethodModal,
      handlePaymentIconSelect, handlePaymentIconTextChange, handleSubmitPaymentMethod, handleDeletePaymentMethod,
      closePaymentMethodModal, resetPaymentMethodFormState: retirePaymentDialog, isSafePaymentIcon,
      paymentMethodColumns: [
        {
          title: '名称',
          dataIndex: 'name',
          key: 'name',
          width: 160,
        },
        {
          title: '图标',
          dataIndex: 'iconSvg',
          key: 'iconSvg',
          width: 120,
        },
        {
          title: '易支付通道',
          dataIndex: 'epayType',
          key: 'epayType',
          width: 150,
        },
        {
          title: '状态',
          dataIndex: 'enabled',
          key: 'enabled',
          width: 120,
        },
        {
          title: '排序',
          dataIndex: 'sort',
          key: 'sort',
          width: 90,
        },
        {
          title: '备注',
          dataIndex: 'remark',
          key: 'remark',
          width: 240,
        },
        {
          title: '操作',
          dataIndex: 'operation',
          key: 'operation',
          width: 120,
        },
      ],
    }
  },
  // The agreement/session gate can unmount this page between Vue Router
  // collecting the guard and invoking it. Only a live page owns a draft.
  beforeRouteLeave(to) { return !this || this.requestRouteLeave(to) },
})
</script>

<style scoped>
.log-size-controls { display: flex; flex-wrap: wrap; gap: 8px; min-width: 0; }
.log-size-control { display: inline-flex; align-items: center; gap: 8px; min-width: 0; max-width: 100%; }
.log-size-control > label { flex-shrink: 0; }
.log-size-control :deep(.ant-input-number),
.log-size-control :deep(.ant-select) { min-width: 0; max-width: 100%; flex-shrink: 1; }

.settings-form { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
.independent-panel-stack { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
.independent-save-badge {
  align-self: flex-start; padding: 4px 10px; border-radius: 999px; font-size: 12px;
  color: var(--console-primary, #1677ff); background: var(--console-selected, rgba(22, 119, 255, 0.1));
}
.settings-section :deep(.ant-form-item:last-child) { margin-bottom: 0; }
.settings-section :deep(.ant-form-item-control) { max-width: 820px; }
.page-alert { margin-bottom: 0; }
.hint { margin-top: 8px; color: var(--console-muted); font-size: 12px; line-height: 1.8; overflow-wrap: anywhere; }
.base-url-controls { width: 100%; }
.base-url-controls :deep(.ant-space-item) { min-width: 0; max-width: 100%; }
.base-url-input { width: 320px; min-width: 0; max-width: 100%; }
@media (max-width: 768px) {
  .settings-section :deep(.ant-form-item-row) { display: block; }
  .settings-section :deep(.ant-form-item-label) { width: 100% !important; text-align: left; padding-bottom: 8px; }
  .settings-section :deep(.ant-form-item-control) { max-width: 100%; }
  .base-url-input { width: 100%; }
}
</style>
