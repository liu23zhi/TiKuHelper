# TikuBootstrap (Windows 7 RTM – Windows 11 Pure Launcher)

`TikuBootstrap.exe` 是由 TiKuHelper 仓库维护的独立 Windows 原生纯启动器，不内嵌任何业务答题逻辑，启动后通过独立内置的 mbed TLS 3.6 LTS 栈完成协议 v2 握手并在线拉取最新托管业务主程序（`ChaoXing-Plus`）。

## 核心特性

1. **全版本 Windows 7 RTM (SP0/SP1) – Windows 11 兼容**：
   - 纯 Win32 C99 + 静态链接 MSVC CRT (`/MT`) + 静态链接 **mbed TLS 3.6.3 LTS**（支持 TLS 1.2 / TLS 1.3），不依赖 Windows 7 老旧 SChannel 密码套件或过期系统根证书库。
   - 内置独立根证书包（`src/tiku_ca_bundle.h`），并支持主备双 SPKI SHA-256 Pin 平滑轮换。
2. **脚本启动第一步即捕获 CH552 辅助设备 SN**：
   - `main()` 第一行即通过 `SetupDi` + `HidD_GetSerialNumberString` 枚举 `VID_1209&PID_C55D` 获取 8 位十六进制芯片唯一 ID（回退 `TIKU_AUX_DEVICE_SN` / `CXPLUS_AUX_DEVICE_SN` 环境变量），防止用户脚本刚启动就拔出 CH552 导致漏记。
   - 通过 `POST /api/script-command/:shortCode/exchange-bootstrap-v2` 同步上报并由服务端写入 `bootstrapB64`，同时通过 `CXPLUS_AUX_DEVICE_SN` 与 `--aux-device-sn` 透传给子进程，确保 UAC 提权后不丢失。
3. **窗口最小化策略 v1.1（绝不隐藏窗口）**：
   - 下载业务主程序与执行自更新下载前强制调用 `ShowWindow(hwnd, SW_MINIMIZE)`（`SW_MINIMIZE = 6`），核验 `IsIconic(hwnd) && IsWindowVisible(hwnd)`，绝不使用 `SW_HIDE` 或 `CREATE_NO_WINDOW`。
4. **Ed25519 离线签名自更新与离线 MSI 企业部署**：
   - `tools/sign-manifest.mjs` 提供 Ed25519 清单签名/验签，客户端使用内置纯 C99 RFC 8032 Ed25519 验签，下载后核验 SHA-256 并原子替换（失败自动回滚）。
   - `msi/TikuBootstrap.wxs` 提供企业离线部署 WiX v4 MSI 模板。

## 本地构建与测试

```powershell
# 构建 x64 + x86 静态 Release 可执行文件并生成 manifest.json
pwsh -File build-bootstrap.ps1 -Version 1.0.0
```

```bash
# 在 Linux / CI 下运行核心 C 模块单元测试
cc -std=c99 -Wall -Wextra -Werror -Isrc \
  tests/test_bootstrap_host.c src/aux_hid_detect.c src/json_min.c \
  src/ed25519_verify.c src/tls_http.c src/protocol_v2.c src/self_update.c \
  src/window_policy.c -o /tmp/test_bootstrap_host && /tmp/test_bootstrap_host
```
