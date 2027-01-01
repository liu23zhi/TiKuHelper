package controller

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

var errScriptSaveInputInvalid = errors.New("invalid script save input")

// Save errors are a public contract for the editor. Classify the error chain
// without serializing any of it (including wrapped domain policy details).
func writeScriptSaveError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "SCRIPT_SAVE_FAILED", "暂时无法保存脚本，请刷新列表核对后重试。"
	var parameterErr *service.ScriptParameterError
	switch {
	case errors.As(err, &parameterErr):
		status, code, message = http.StatusBadRequest, "SCRIPT_PARAMETERS_INVALID", parameterErr.Message
	case errors.Is(err, service.ErrScriptParameterCapability):
		status, code, message = http.StatusConflict, "SCRIPT_EXE_CAPABILITY_REQUIRED", "当前 EXE 版本不支持所选脚本交互设置，请联系管理员上传新版 EXE。"
	case errors.Is(err, service.ErrScriptParametersIncompatible):
		status, code, message = http.StatusConflict, "SCRIPT_EXE_CAPABILITY_REQUIRED", "脚本配置与当前 EXE 版本不兼容，请刷新后重试或联系管理员。"
	case errors.Is(err, service.ErrScriptManifestInvalid):
		status, code, message = http.StatusBadRequest, "SCRIPT_MANIFEST_INVALID", "脚本 EXE 能力清单无效，请使用本次构建生成的清单文件。"
	case errors.Is(err, service.ErrScriptRenewalBusy):
		status, code, message = http.StatusConflict, "SCRIPT_RENEWAL_BUSY", service.ErrScriptRenewalBusy.Error()
	case errors.Is(err, service.ErrScriptRenewalStale):
		status, code, message = http.StatusConflict, "SCRIPT_RENEWAL_STALE", service.ErrScriptRenewalStale.Error()
	case errors.Is(err, service.ErrScriptRenewalPolicyChanged):
		status, code, message = http.StatusConflict, "SCRIPT_RENEWAL_POLICY_CHANGED", service.ErrScriptRenewalPolicyChanged.Error()
	case errors.Is(err, service.ErrScriptRenewalConfirmRequired):
		status, code, message = http.StatusBadRequest, "SCRIPT_RENEWAL_CONFIRM_REQUIRED", service.ErrScriptRenewalConfirmRequired.Error()
	case errors.Is(err, service.ErrScriptAgreementRequired):
		status, code, message = http.StatusConflict, "SCRIPT_AGREEMENT_REQUIRED", "请阅读并签收当前用户协议后重新创建。"
	case errors.Is(err, service.ErrScriptBindingsRequired):
		status, code, message = http.StatusForbidden, "SCRIPT_BINDINGS_REQUIRED", "创建脚本前请绑定手机号和微信"
	case errors.Is(err, service.ErrScriptLauncherHTTPSRequired):
		status, code, message = http.StatusBadRequest, "SCRIPT_LAUNCHER_HTTPS_REQUIRED", "当前站点无法生成 HTTPS 脚本地址，请通过 HTTPS 打开控制台后重试"
	case errors.Is(err, service.ErrScriptDomainUnavailable), errors.Is(err, service.ErrScriptDomainRequired),
		errors.Is(err, service.ErrScriptDomainFormatLegacy), errors.Is(err, service.ErrScriptDomainFormatInvalid),
		errors.Is(err, service.ErrScriptDomainSlotInvalid), errors.Is(err, service.ErrScriptDomainWildcardOnScript):
		status, code, message = http.StatusBadRequest, "SCRIPT_DOMAIN_UNAVAILABLE", "脚本域名不可用，请刷新后重新选择，或联系管理员。"
	case errors.Is(err, service.ErrScriptShortAddressInUse):
		status, code, message = http.StatusConflict, "SCRIPT_ADDRESS_IN_USE", "脚本地址冲突，请刷新后重试。"
	case errors.Is(err, service.ErrScriptNameRequired):
		status, code, message = http.StatusBadRequest, "SCRIPT_NAME_REQUIRED", "请输入脚本名称。"
	case errors.Is(err, service.ErrScriptNameTooLong):
		status, code, message = http.StatusBadRequest, "SCRIPT_NAME_TOO_LONG", "脚本名称最多 128 个字符。"
	case errors.Is(err, service.ErrScriptVersionNotFound):
		status, code, message = http.StatusNotFound, "SCRIPT_VERSION_UNAVAILABLE", "当前 EXE 版本不可用，请联系管理员。"
	case errors.Is(err, service.ErrScriptVersionInvalid):
		status, code, message = http.StatusBadRequest, "SCRIPT_VERSION_UNAVAILABLE", "当前 EXE 版本不可用，请联系管理员。"
	case errors.Is(err, service.ErrScriptNativeVersionRequired):
		status, code, message = http.StatusBadRequest, "SCRIPT_NATIVE_VERSION_REQUIRED", "当前 EXE 版本不支持此脚本，请联系管理员更新。"
	case errors.Is(err, service.ErrScriptDurationInvalid):
		status, code, message = http.StatusBadRequest, "SCRIPT_DURATION_INVALID", "令牌有效期须为 1 至 150 分钟。"
	case errors.Is(err, service.ErrScriptBillingModeInvalid):
		status, code, message = http.StatusBadRequest, "SCRIPT_BILLING_MODE_INVALID", "脚本创建方式或资格不正确，请重新选择。"
	case errors.Is(err, service.ErrScriptEscrowInsufficient), errors.Is(err, service.ErrScriptBalanceInsufficient):
		status, code, message = http.StatusPaymentRequired, "SCRIPT_ESCROW_INSUFFICIENT", "可用余额不足以创建脚本，请充值后重试。"
	case errors.Is(err, service.ErrScriptActivationEntitlementUnavailable), errors.Is(err, service.ErrScriptActivationRunConsumed):
		status, code, message = http.StatusConflict, "SCRIPT_ACTIVATION_UNAVAILABLE", "脚本创建资格已使用或不可用，请重新获取。"
	case errors.Is(err, service.ErrIdempotencyPending):
		status, code, message = http.StatusConflict, "SCRIPT_IDEMPOTENCY_PENDING", "上次保存结果待确认，请刷新列表核对，勿重复提交。"
	case errors.Is(err, service.ErrIdempotencyConflict):
		status, code, message = http.StatusConflict, "SCRIPT_IDEMPOTENCY_CONFLICT", "本次请求与上次提交不一致，请刷新列表核对后重试。"
	case errors.Is(err, errScriptSaveInputInvalid), errors.Is(err, service.ErrIdempotencyKeyInvalid):
		status, code, message = http.StatusBadRequest, "SCRIPT_INVALID_INPUT", "脚本参数有误，请检查表单。"
	case errors.Is(err, service.ErrScriptForbidden):
		status, code, message = http.StatusForbidden, "SCRIPT_FORBIDDEN", "当前账号无权保存脚本。"
	case errors.Is(err, service.ErrScriptNotFound):
		status, code, message = http.StatusNotFound, "SCRIPT_NOT_FOUND", "脚本不存在或已不可用，请刷新列表。"
	case errors.Is(err, service.ErrScriptEscrowClosePending):
		status, code, message = http.StatusConflict, "SCRIPT_ESCROW_CLOSE_PENDING", "脚本正在关闭，暂不能编辑。"
	case errors.Is(err, service.ErrScriptEscrowInvalid):
		status, code, message = http.StatusBadRequest, "SCRIPT_ESCROW_POLICY_UNAVAILABLE", "当前暂不能使用冻结金，请稍后重试或联系管理员。"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
