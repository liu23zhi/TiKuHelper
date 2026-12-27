# HidKeyboard

CH552（CH55xDuino）USB HID 键盘固件，供「我的脚本」页面作为辅助设备使用。网页通过 WebHID 写入动作和长命令配置；完整应用代码通过下载的 14 KiB BIN 镜像烧录。

## 适配芯片

| 项目 | 要求 |
| --- | --- |
| MCU | CH552（Chip ID `0x52`，设备类型 `0x11`） |
| 工具链 | CH55xDuino，FQBN `CH55xDuino:mcs51:ch552:clock=24internal,usb_settings=user148,bootloader_pin=p36` |
| 应用 USB | VID `1209`、PID `C55D`，HID 键盘接口 |
| 配置更新接口 | 键盘 HID 顶层集合内的厂商 Feature Report：Usage Page `0xFF52`、Usage `1`，8 字节，Report ID `0`；单个顶层集合 |
| 引导模式 | 片内出厂 bootloader，VID `4348` 或 `1A86`、PID `55E0` |
| 应用代码区 | 14 KiB（`0x0000–0x37FF`），固件保留 `0x3800` 后的片内 bootloader |
| 网页镜像大小 | 14,336 字节，`0x2400` 起保留配置区 |

只用于 **CH552**。CH551 的程序区更小，CH554 的芯片 ID 为 `0x54`；固件更新器会拒绝非 CH552。`user148` 是当前固件 USB 缓冲区需要的配置，`bootloader_pin=p36` 需与实际板卡一致；更换板卡或下载脚配置时，同步修改 FQBN、固件和网页镜像识别参数后再烧录。

## 功能

- 插入电脑并在主机完成 USB 枚举后执行一次动作。
- 默认动作：`Win+R` → `https://tiku.zelly.cn` → 回车，使用默认浏览器打开。
- 写入长命令后，`PS1` 和 `HTA` 都固定按 Windows 处理：
  - 不超过 255 字符：`Win+R` → 完整命令 → 回车（覆盖绝大多数 HTA 命令和短 PS1 命令，不额外弹出终端）。
  - 超过 255 字符：HTA 与 PS1 统一走 `Win+R` → `cmd` → 回车，再输入完整命令并回车；Windows 7/8/10/11 的 `cmd.exe` 均支持 8,191 字符命令行，同时避免交互式 PowerShell 冷启动慢和 PSReadLine 吞字问题。
- USB 中断端点轮询间隔为 `1 ms`，所有按键报告均经主机 IN ACK 确认后再推进下一帧，并完整处理 `HID_SET_IDLE` / `HID_GET_IDLE` / `HID_GET_PROTOCOL` / `HID_SET_PROTOCOL` 与 `0x21` HID 描述符请求；自动打字期间持续服务 WebHID 更新请求，一旦收到 `BEGIN` 会话立即释放全部按键并让步。
- 网页在线更新通过 WebHID 写入配置区，不触发芯片引导模式，也不依赖 WebUSB；写入后重新插拔设备，下一次上电执行新动作。
- 支持两种输入法处理：默认 Alt 码兼容模式（约 `21–25 ms/字`）完全绕过 IME；CapsLock 快速模式（约 `6–7 ms/字`）适合微软拼音等支持 CapsLock 切英文的输入法。动作结束时恢复初始 CapsLock/NumLock 状态并释放所有按键。

## 目录

| 文件 | 说明 |
| --- | --- |
| [HidKeyboard.ino](./HidKeyboard.ino) | 初始化 USB，等待主机后处理 WebHID 更新并执行一次动作 |
| [FirmwareConfig.c](./FirmwareConfig.c) / [FirmwareConfig.h](./FirmwareConfig.h) | 读取配置记录并校验 CRC-16/CCITT |
| [FirmwareUpdateHid.c](./FirmwareUpdateHid.c) / [FirmwareUpdateHid.h](./FirmwareUpdateHid.h) | 厂商 Feature Report 协议、会话状态、配置 Flash 写入和读回 |
| [FirmwareActions.c](./FirmwareActions.c) / [FirmwareActions.h](./FirmwareActions.h) | Win+R、cmd、Alt 码与键码输入序列，协作轮询 WebHID |
| [FirmwareGenerated.h](./FirmwareGenerated.h) | 由网页布局定义生成的常量，请勿手工修改 |
| [USBconstant.c](./USBconstant.c) | HID 报告描述符（单个键盘集合，内含厂商更新 Feature Report，EP1 轮询 `1 ms`） |
| [USBhandler.c](./USBhandler.c) | USB 控制请求、标准 HID 类请求、Feature Report 转发和 LED 状态 |
| [USBHIDKeyboard.c](./USBHIDKeyboard.c) | 8 字节 HID 键盘 ACK 同步发键与 LED 状态管理 |
| [tools/export-web-firmware.mjs](./tools/export-web-firmware.mjs) | 编译固件、生成 14 KiB 网页镜像和 manifest |
| [tools/generate-firmware-header.mjs](./tools/generate-firmware-header.mjs) | 从网页布局定义生成 `FirmwareGenerated.h` |
| [tools/export-binaries.ps1](./tools/export-binaries.ps1) | 导出普通 `.hex` / `.bin` 文件 |
| [tests/firmware_update_hid_test.c](./tests/firmware_update_hid_test.c) | WebHID 更新器主机状态机测试（`HOST_TEST`） |
| [tests/firmware_actions_test.c](./tests/firmware_actions_test.c) | 全 95 个可打印 ASCII、HTA/PS1、速度与 WebHID 中止仿真测试（`HOST_TEST`） |

## 配置区

网页镜像固定为 14,336 字节（`0x3800`），配置区与片内工厂区域分开。

| 项目 | 值 |
| --- | --- |
| 应用代码区 | `0x0000–0x23FF` |
| 配置区 | `0x2400–0x37FF`（5,120 字节） |
| 记录头 | 16 字节 |
| 长命令上限 | 5,104 字节 |
| 魔数 / 版本 | `TKHW` / 1 |
| 校验 | CRC-16/CCITT |

记录字段依次为：魔数、版本、动作（默认网站 / 长命令）、命令格式（URL / PS1 / HTA）、输入法模式、命令长度、保留字段和 CRC。配置记录无效时回退到 Windows 默认网站动作。命令必须是 `0x20–0x7E` 的可打印 ASCII。

第 7 字节为输入法模式：`0` 为 Alt 码兼容（默认），`1` 为 CapsLock 快速。旧记录该字节为 `0`，升级后使用默认 Alt 码模式。

当前只有单个配置槽。写入过程中断电可能让配置记录失效，设备会回退默认网站，重新连接后可重试写入。CH552 的 iFlash 可重复编程次数有限，固件会比较目标字，相同字跳过重复编程。

## WebHID 配置更新协议

网页端实现位于 `web/src/utils/hidKeyboardUpdater.mjs`。设备沿用单个键盘顶层集合，在同一个 HID 接口内提供 8 字节厂商 Feature Report。Windows 不接受多个没有 Report ID 的顶层集合，因此页面按 VID/PID 过滤设备，不把厂商 Usage 用作顶层集合过滤条件。

Feature Report 固定 8 字节，Report ID `0`：

| 方向 | 字节 |
| --- | --- |
| 请求 | `op, seq, tokenLo, tokenHi, p0, p1, p2, p3` |
| 应答 | `status, seq, tokenLo, tokenHi, receivedLo, receivedHi, opEcho, protocolVersion` |

- `op`：`1` INFO、`2` BEGIN、`3` DATA、`4` COMMIT、`5` CANCEL。
- BEGIN 的 `p0..p3` 为记录总长（小端）、flags、保留字节；flags bit0 是固件写入使能位，网页自动置 1。记录总长必须为 4 的倍数，网页会在记录末尾补 `0xFF`，因此 DATA 每帧固定携带 4 字节。
- DATA 写入 4 字节配置记录，设备按顺序写入配置区，`received` 表示已处理的记录字节数。
- COMMIT 要求已接收长度等于 BEGIN 长度，并使用配置记录自身的 CRC-16/CCITT、动作/格式/长度校验和逐字读回做最终检查。
- 设备维护 16 位 token 和递增 sequence；空闲会话 30 秒超时。状态码为 OK、FRAME、BUSY、ORDER、CONTENT、FLASH_ERROR、POWER、CHIP。
- 写入完成后不自动重启，需重新插拔设备执行新配置。

`INFO` 用于确认协议版本和新固件。旧固件没有当前配置更新协议，页面握手失败时停止写入；需先按首次安装步骤烧录最新 BIN。

## 构建

从代码仓库根目录执行网页镜像构建：

```powershell
node firmware/HidKeyboard/tools/export-web-firmware.mjs
```

依赖 `arduino-cli` 和已安装的 `CH55xDuino` CH552 核心；默认 FQBN 为：

```text
CH55xDuino:mcs51:ch552:clock=24internal,usb_settings=user148,bootloader_pin=p36
```

脚本会：

1. 由 `web/src/utils/hidFirmwareImage.mjs` 生成 `FirmwareGenerated.h`。
2. 编译固件并检查代码结束地址低于 `0x2400`。
3. 写入默认网站配置记录（输入法默认 Alt 码），生成 `web/public/firmware/hid-keyboard/HidKeyboard.bin`。
4. 生成带 SHA-256、布局、USB HID 更新字段、命令上限和输入法模式的 `manifest.json`。

只导出普通二进制：

```powershell
pwsh ./tools/export-binaries.ps1
```

输出为 `HidKeyboard.ch552.hex` 和 `HidKeyboard.ch552.bin`。

### 主机测试

在 Linux / WSL（使用 `cc`）或 Windows MSVC Developer Command Prompt（使用 `cl`）中，从代码仓库根目录编译并运行两套 `HOST_TEST` 套件：

```bash
cc -std=c11 -Wall -Wextra -Werror -DHOST_TEST -Ifirmware/HidKeyboard -Ifirmware/HidKeyboard/tests/host firmware/HidKeyboard/FirmwareUpdateHid.c firmware/HidKeyboard/tests/firmware_update_hid_test.c -o /tmp/firmware_update_hid_test && /tmp/firmware_update_hid_test
cc -std=c11 -Wall -Wextra -Werror -DHOST_TEST -Ifirmware/HidKeyboard -Ifirmware/HidKeyboard/tests/host firmware/HidKeyboard/USBHIDKeyboard.c firmware/HidKeyboard/FirmwareConfig.c firmware/HidKeyboard/FirmwareActions.c firmware/HidKeyboard/tests/firmware_actions_test.c -o /tmp/firmware_actions_test && /tmp/firmware_actions_test
```

`firmware_update_hid_test.c` 用内存映射替代配置 Flash，覆盖写入使能位、BEGIN/BUSY、token/顺序、分帧写入、COMMIT、写失败/读回失败、超时、CANCEL、非 CH552 和未知操作；`firmware_actions_test.c` 仿真 Windows HID 键盘与 Alt+小键盘码解码，验证全部 95 个可打印 ASCII（含 `d–m` / `100–109`）、短/长 HTA 与 PS1 走 `Win+R` / `cmd`、NumLock/CapsLock 恢复、发键速度与 WebHID 会话抢占释放按键。两套测试均不依赖 CH552 工具链或实体硬件。

## 网页使用

在「我的脚本」点击「更新固件到辅助设备」：

1. 页面读取站点内置的 BIN 和 manifest，按当前选择构造配置记录。
2. 浏览器弹出 WebHID 设备选择器，按 VID/PID 过滤设备。
3. 页面确认协议版本，发送 BEGIN、每帧 4 字节的 DATA、COMMIT；成功后提示重新插拔辅助设备。
4. 在线写入只更新配置区。完整键盘应用代码更新和首次安装仍使用下载的 BIN。

要求桌面版 Chrome/Edge，页面运行在 HTTPS 或 localhost。网页不调用 WebUSB，也不请求引导设备；浏览器访问 CH552 HID 接口。网页不使用服务端烧录接口，固件、manifest 和镜像都由静态站点提供。

### 首次安装或完整固件升级

首次使用、应用代码升级或从旧固件迁移时：

1. 在弹窗点击「下载镜像（.bin）」，保存包含当前配置的 `HidKeyboard.bin`（固定 14,336 字节 / `0x3800`）。
2. 安装 WCHISPStudio，并按工具要求准备 WCH CH375 驱动。
3. 按住 BOOT/P3.6 重新插入设备进入原厂引导模式；在 WCHISPStudio 中选择 CH552，从地址 `0x0000` 烧录并校验。
4. 重新插拔回到正常模式，再回到页面使用 WebHID 更新配置。

如果 Windows 当前提示「该设备无法启动（代码 10）」并显示「HID 报告描述符验证失败」，原因是此前测试版把厂商 Feature Report 放在第二个顶层集合，多个未声明 Report ID 的顶层集合不被 Windows 接受。按上面的 WCHISPStudio 步骤重新烧录本版 BIN 后，设备应恢复为单个键盘顶层集合并正常枚举。

弹窗的「输入法处理」随配置记录一起写入，默认选择 **Alt 码兼容**。两种模式的差异：

- **Alt 码兼容（默认）**：每个字符通过 `Alt+0+十进制小键盘码` 输入，完全绕过输入法状态；经 1 ms USB ACK 同步优化后约 `21–25 ms/字`（约 40–47 字/秒），兼容 Windows 7/10/11 和常见第三方输入法。输入前在 `Win+R` 之前统一打开 NumLock，结束时恢复原状态。
- **CapsLock 快速**：按标准 US/QWERTY 键码输入（约 `6–7 ms/字`，约 140–165 字/秒），Shift 提前一帧发送，每个文字焦点（运行框、`cmd`）执行一次 CapsLock 预处理；完成后恢复初始大写锁定状态。该模式依赖输入法把 CapsLock 当作进入英文的单向开关（如微软拼音）；Windows 7 或第三方输入法建议保持默认 Alt 码模式。输入法本身会停留在英文状态，由用户按自己的输入法习惯切回中文。

## 烧录注意事项

1. **确认芯片和固件匹配**：只用于 CH552。不要把本站点镜像烧到 CH551、CH554 或其他芯片。使用 Arduino CLI 时保持 `clock=24internal,usb_settings=user148,bootloader_pin=p36` 与本板配置一致。
2. **首次连接应用设备**：应用模式 `1209:C55D` 使用系统 HID 驱动。浏览器弹出的 WebHID 选择器按 VID/PID 列出 CH552；旧固件没有当前更新协议，需要先按上面的首次安装步骤烧录 BIN。
3. **保留 bootloader**：镜像大小固定 `0x3800`，程序代码必须在 `0x2400` 前结束。构建脚本会检查代码边界，手动构建后也要确认编译输出的代码大小。
4. **供电和写入**：CH552 配置 Flash 写入要求稳定的 5V 供电。页面自动发送写入使能位，不显示单独的确认勾选。写入期间不要拔线或断电；每帧写入都会读回，失败时网页会显示状态并结束会话。
5. **浏览器和页面**：使用桌面版 Chrome/Edge，页面需为 HTTPS 或 localhost。网页只依赖 WebHID。
6. **重新插拔**：WebHID 更新不会自动重启设备；写入成功后重新插拔，新动作会在下一次上电执行。保持桌面可用，避免按键输入落到其他程序。
7. **长命令耗时**：默认网站模式会打开 `https://tiku.zelly.cn`，≤255 字符的 HTA/PS1 直接走 `Win+R`，>255 字符统一走 `Win+R` → `cmd` 执行；Alt 码兼容模式约 `21–25 ms/字`，CapsLock 快速模式约 `6–7 ms/字`。
8. **完整代码升级**：在线路径只写配置，不写应用代码。应用代码变化后重新构建并下载 BIN，用 WCHISPStudio 从 `0x0000` 烧录。
9. **网页之外的工具**：`export-binaries.ps1` 只生成 `.hex` / `.bin`，不执行烧录；BIN 需由 WCHISPStudio 烧录。页面会校验站点镜像的 SHA-256。

## 编码约定

- `FirmwareGenerated.h` 必须通过构建脚本生成；修改布局时同步更新 `web/src/utils/hidFirmwareImage.mjs` 和 `web/src/utils/hidKeyboardUpdater.mjs`。
- 长命令直输阈值由 `runCommandLimit: 255` 定义。
- 编译后应检查 `arduino-cli` 输出的代码大小以及脚本打印的代码结束地址，确认仍低于配置区起点。
