# HidKeyboard

CH552（CH55xDuino）USB HID 键盘固件，供「我的脚本」页面作为辅助设备烧录和更新。

## 适配芯片

| 项目 | 要求 |
| --- | --- |
| MCU | CH552（Chip ID `0x52`，设备类型 `0x11`） |
| 工具链 | CH55xDuino，FQBN `CH55xDuino:mcs51:ch552:usb_settings=user148,bootloader_pin=p36` |
| 应用 USB | VID `1209`、PID `C55D`，HID 键盘 |
| 引导模式 | 片内出厂 bootloader，VID `4348` 或 `1A86`、PID `55E0` |
| 应用代码区 | 14 KiB（`0x0000–0x37FF`），当前固件不覆盖 `0x3800` 后的 bootloader |
| 网页镜像大小 | 14,336 字节，`0x2400` 起保留配置区 |

本目录和网页烧录流程只识别 **CH552**。CH551 的程序区更小，CH554 的芯片 ID 为 `0x54`；网页端会在识别阶段停止，不会对它们执行擦除。`user148` 是当前固件 USB 缓冲区需要的配置，`bootloader_pin=p36` 需与实际板卡一致；更换板卡或下载脚配置时，同步修改 FQBN、固件和网页镜像识别参数后再烧录。

## 功能

- 插入电脑并在主机完成 USB 枚举后执行一次动作。
- 默认动作：`Win+R` → `https://tiku.zelly.cn` → 回车，使用默认浏览器打开。
- 写入长命令后，`PS1` 和 `HTA` 都固定按 Windows 处理：
  - 不超过 255 字符：`Win+R` → 完整命令 → 回车。
  - 超过 255 字符：HTA 走 `Win+R` → `cmd` → 回车，PS1 走 `Win+R` → `powershell` → 回车，再输入完整命令。
  - HTA 路径不依赖 PowerShell，适配 Windows 7。
- 保留 `CH552ISP` HID Feature Report 引导入口，可从网页进入出厂 USB bootloader。
- 支持两种输入法处理：默认 Alt 码兼容模式完全绕过 IME；CapsLock 快速模式适合微软拼音等支持 CapsLock 切英文的输入法。动作结束时恢复初始 CapsLock/NumLock 状态并释放所有按键。

## 目录

| 文件 | 说明 |
| --- | --- |
| [HidKeyboard.ino](./HidKeyboard.ino) | 初始化 USB，等待主机后执行一次动作 |
| [FirmwareConfig.c](./FirmwareConfig.c) / [FirmwareConfig.h](./FirmwareConfig.h) | 读取配置记录并校验 CRC-16/CCITT |
| [FirmwareActions.c](./FirmwareActions.c) / [FirmwareActions.h](./FirmwareActions.h) | Win+R、cmd、PowerShell 和键盘输入序列 |
| [FirmwareGenerated.h](./FirmwareGenerated.h) | 由网页布局定义生成的常量，请勿手工修改 |
| [USBhandler.c](./USBhandler.c) | USB 控制请求、HID Feature Report 和进入 bootloader |
| [USBHIDKeyboard.c](./USBHIDKeyboard.c) | 8 字节 HID 键盘报告 |
| [tools/export-web-firmware.mjs](./tools/export-web-firmware.mjs) | 编译固件、生成 14 KiB 网页镜像和 manifest |
| [tools/generate-firmware-header.mjs](./tools/generate-firmware-header.mjs) | 从网页布局定义生成 `FirmwareGenerated.h` |
| [tools/export-binaries.ps1](./tools/export-binaries.ps1) | 导出普通 `.hex` / `.bin` 文件 |
| [tools/Enter-Bootloader.ps1](./tools/Enter-Bootloader.ps1) | 通过现有 HID Feature Report 触发 bootloader |

## 配置区

网页烧录镜像固定为 14,336 字节（`0x3800`），不覆盖从 `0x3800` 进入的 bootloader。

| 项目 | 值 |
| --- | --- |
| 应用代码区 | `0x0000–0x23FF` |
| 配置区 | `0x2400–0x37FF`（5,120 字节） |
| 记录头 | 16 字节 |
| 长命令上限 | 5,104 字节 |
| 魔数 / 版本 | `TKHW` / 1 |
| 校验 | CRC-16/CCITT |

记录字段依次为：魔数、版本、动作（默认网站 / 长命令）、命令格式（URL / PS1 / HTA）、输入法模式、命令长度、保留字段和 CRC。配置记录无效时回退到 Windows 默认网站动作。命令必须是 0x20–0x7E 的可打印 ASCII。

第 7 字节原为保留位，现用于输入法模式：`0` 为 Alt 码兼容（默认），`1` 为 CapsLock 快速。旧记录该字节为 `0`，升级后会使用默认 Alt 码模式。

## 构建

从代码仓库根目录执行网页镜像构建：

```powershell
node firmware/HidKeyboard/tools/export-web-firmware.mjs
```

依赖 `arduino-cli` 和已安装的 `CH55xDuino` CH552 核心；默认 FQBN 为：

```text
CH55xDuino:mcs51:ch552:usb_settings=user148,bootloader_pin=p36
```

脚本会：

1. 由 `web/src/utils/hidFirmwareImage.mjs` 生成 `FirmwareGenerated.h`。
2. 编译固件并检查代码结束地址低于 `0x2400`。
3. 写入默认网站配置记录（输入法默认 Alt 码），生成 `web/public/firmware/hid-keyboard/HidKeyboard.bin`。
4. 生成带 SHA-256、布局、USB ID、命令上限和输入法模式的 `manifest.json`。

只导出普通二进制：

```powershell
pwsh ./tools/export-binaries.ps1
```

输出为 `HidKeyboard.ch552.hex` 和 `HidKeyboard.ch552.bin`。

## 网页烧录

在网页「我的脚本」点击「更新固件到辅助设备」。浏览器读取站点内置镜像，按所选动作改写配置区并校验摘要，然后：

1. 通过 WebHID 读取 `CH552ISP` 签名并触发现有固件进入 bootloader。
2. 通过 WebUSB 打开 WCH ISP 设备 `4348:55E0`。
3. 识别 CH552，擦除 1 KiB 扇区（至少 8 个，14 KiB 镜像为 14 个），按 56 字节块写入并校验，最后复位。

要求桌面版 Chrome/Edge，页面运行在 HTTPS 或 localhost。Windows 首次连接引导设备需要为其准备 WinUSB 驱动。已授权过的引导设备可在后续更新中复用。设备未响应 HID 触发时，可按住 BOOT 键重新插入进入引导模式，再在弹窗中使用手动选择设备的入口。

网页不使用任何服务端烧录接口；固件、manifest 和镜像都由静态站点提供。

弹窗的「输入法处理」随镜像一起写入配置区，默认选择 **Alt 码兼容**。两种模式的差异：

- **Alt 码兼容（默认）**：每个字符通过 `Alt+小键盘数字` 输入，完全绕过输入法状态；兼容 Windows 7/10/11 和常见第三方输入法。缺点是逐字发送较慢，长命令会明显延长输入时间；窗口需要支持 Alt 小键盘码（Windows 7/10 conhost 和现代 Windows Terminal 支持，旧终端需更新或改用快速模式）。输入前自动打开 NumLock，结束时恢复原状态。
- **CapsLock 快速**：按标准 US/QWERTY 键码输入，每个文字焦点（运行框、cmd、PowerShell）都执行一次 CapsLock 预处理；完成后恢复初始大写锁定状态。该模式依赖输入法把 CapsLock 当作进入英文的单向开关（如微软拼音）；Windows 7 或自定义输入法建议保持默认 Alt 码模式。输入法本身会停留在英文状态，由用户按自己的输入法习惯切回中文。

弹窗提供「下载镜像」按钮：它把当前选择的动作（默认网站，或指定脚本的 PS1/HTA 长命令）和输入法处理模式写入配置区，然后下载为**原始 `.bin` 二进制文件**（文件名 `HidKeyboard.bin`，固定 14,336 字节 / 0x3800）。下载不依赖 WebHID/WebUSB，可在驱动有问题的电脑上先保存镜像，再用 CH375 驱动配合 WCHISPStudio 手动烧录；WCHISPStudio 询问起始地址时填 `0x0000`。

### Windows 安装 WinUSB（`USBDevice Access denied` / 代码 10）

浏览器报 `Failed to execute 'open' on 'USBDevice': Access denied.` 时，先按驱动绑定问题处理；这不是固件镜像错误。常见原因是引导设备还没有绑定 WinUSB，或被 WCHISPTool、Zadig、其他浏览器标签占用。

1. 关闭 WCHISPTool、Zadig 和其他浏览器标签，只保留当前页面。
2. 让 CH552 进入引导模式，设备在 Windows 上应为 `4348:55E0` 或 `1A86:55E0`。
3. 以管理员身份运行 [Zadig](https://zadig.akeo.ie/)，打开 `Options → List All Devices`，选择上面的引导设备。
4. 目标驱动选择 **WinUSB**，点击 **Replace Driver** 或 **Install Driver**。只对引导设备操作，不要选择应用模式的 `1209:C55D` 键盘。
5. 重新插拔设备，回到网页点击「我已进入引导模式，选择设备并写入」。更新成功后设备恢复为 HID 键盘；后续更新可复用已授权设备。

如果仍然提示 Access denied，关闭所有可能占用 USB 的程序后重试，并优先使用直连 USB 端口。驱动绑定需要在 Windows 侧完成，网页只能检测和提示。

如果设备管理器显示 `USB Module`（WinChipHead，`VID_4348&PID_55E0`）并提示**代码 10 / 0xC0000001**，说明 Windows 没有正常启动 WCH bootloader 的 WinUSB 设备。这是 WCH bootloader 与 Windows WinUSB 的已知启动兼容问题（部分 Windows 11 版本可以复现）。先关闭其他工具，在设备管理器中卸载设备及其驱动，改用直连 USB 口或 USB 2.0 集线器，重新按住 BOOT 上电后重试。网页 WebUSB 依赖 WinUSB，如果换口后仍为代码 10，换一台能正常启动该设备的电脑完成网页烧录，或在当前电脑改用 WCH 的 CH375 驱动配合 WCHISPStudio 烧录。

参考：[WinUSB 启动 WCH bootloader 失败的已知问题](https://github.com/mdmower/qmk-8051/issues/2)、[CH375 与 WinUSB 的驱动选择](https://techbenchlab.com/wch-isp-bootloader-driver-windows-11-4348-55e0/)。

## 烧录注意事项

1. **确认芯片和固件匹配**：只用于 CH552。不要把本站点镜像烧到 CH551、CH554 或其他芯片；网页会在识别到非 CH552 时停止。使用 Arduino CLI 时保持 `usb_settings=user148,bootloader_pin=p36` 与本板配置一致。
2. **首次连接先准备驱动**：应用模式 `1209:C55D` 使用系统 HID 驱动；引导模式 `4348:55E0` 首次连接 Windows 需要安装 WinUSB。若 WCHISPTool 或其他工具占用引导设备，先关闭它们，再让浏览器选择设备。
3. **不要把固件和 bootloader 混在一起**：镜像大小固定 0x3800，程序代码必须在 0x2400 前结束。构建脚本会检查代码边界，手动构建后也要确认编译输出的代码大小。
4. **烧录过程中不要拔线或断电**：擦除、按 56 字节块写入和校验都依赖 USB 持续连接。校验通过并自动复位后设备才会重新枚举；中途断开后需要重新进入引导模式再试。
5. **首次选择两个设备**：浏览器先选择应用模式键盘（用于发送 `CH552ISP` 引导请求），再在 WebUSB 选择器中授权 `4348:55E0` 引导设备。后续更新可复用已授权的引导设备；授权时需要很快选择设备，否则片内 bootloader 会超时退出。
6. **浏览器和协议**：使用桌面版 Chrome/Edge，页面需为 HTTPS 或 localhost。Firefox、Safari 没有 WebHID/WebUSB，不会显示可用的更新流程。
7. **手动进入引导模式**：如果 WebHID 无法触发或当前固件较旧，按板卡说明在重新上电时进入 bootloader（本构建使用 P3.6 作为 bootloader 引脚；具体电平/按键以板卡原理图为准），然后使用弹窗里的手动选择设备入口。也可先运行 [Enter-Bootloader.ps1](./tools/Enter-Bootloader.ps1) 检查并触发 HID 引导签名；该脚本只发送报告，不负责后续烧录。
8. **每次更新是整片应用镜像重写**：不是只保存单条命令的配置写入。不要依赖频繁重复烧录；同一个 CH552 可以换成另一个脚本，但需要重新走完整的擦除、写入和校验流程。
9. **烧录后的首次动作**：设备复位约两秒后开始执行写入的动作；Alt 码兼容模式会继续逐字发送，长命令耗时更长。默认网站模式会打开 `https://tiku.zelly.cn`；长命令模式会打开 `Win+R` 或对应的 `cmd` / PowerShell 窗口。更新时请先保存当前窗口工作，避免按键输入落到其他程序。
10. **网页之外的工具**：`export-binaries.ps1` 只生成 `.hex` / `.bin`，不执行烧录。弹窗的「下载镜像」提供当前配置的 14 KiB `.bin`，供 WCHISPStudio 等工具手动烧录（在 WCHISPStudio 中从 `0x0000` 写入）。若要用 WCHISPTool 等外部工具，需要按工具要求进入 bootloader 并自行确认地址和镜像大小；网页在线烧录会校验站点镜像的 SHA-256。

## 编码约定

- `FirmwareGenerated.h` 必须通过构建脚本生成；修改布局时同步更新 `web/src/utils/hidFirmwareImage.mjs`。
- 长命令直输阈值由 `runCommandLimit: 255` 定义。
- 编译后应检查 `arduino-cli` 输出的代码大小以及脚本打印的代码结束地址，确认仍低于配置区起点。
