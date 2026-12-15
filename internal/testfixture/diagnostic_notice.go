// Package testfixture provides historical agreement text for isolated tests,
// including native fixtures that restart the test executable in a clean directory.
package testfixture

import (
	_ "embed"

	"github.com/itihey/tikuAdapter/internal/entity"
)

//go:embed diagnostic-v1.0-optional-windows.txt
var optionalWindowsBody string

func OptionalWindowsNotice() entity.AgreementContent {
	return entity.AgreementContent{Version: "v1.0", Summary: "用户协议与必要运行日志告知", Body: optionalWindowsBody}
}

//go:embed diagnostic-v1.0-windows.txt
var automaticWindowsBody string

func AutomaticWindowsNotice() entity.AgreementContent {
	return entity.AgreementContent{Version: "v1.0", Summary: "用户协议与必要运行日志告知", Body: automaticWindowsBody}
}
