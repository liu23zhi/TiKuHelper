# CH552 WebHID 心跳示例

解压后使用 [Ch552WebHid.hex](Ch552WebHid.hex) 首刷，之后打开 [flash.html](flash.html) 即可。网页内置两版心跳应用，不联网，运行时无需本地服务。设备仅提供厂商 HID 接口，不会模拟键盘或执行脚本。

## 从旧键盘固件恢复

已刷入 `51d82fa6` 时，单独保存并用桌面 Chrome 或 Edge 打开 [recover.html](recover.html) 即可。它内置配套的 HEX 和验证页，恢复会替换键盘应用。**仅在确认芯片 VCC 为 5 V 的板卡上写入。** 旧固件可能在重新插入时自动输入，请避免反复插拔。

1. 先点「保存 HEX 固件」，在 WCHISPStudio 中准备好 CH552 用户程序。保留原厂 ISP 及原有引导脚配置。
2. 已经在原厂 ISP 的设备可直接烧录。仍在键盘模式时，点「选择并检查」选择 CH55xduino，匹配 `CH552ISP` 后点击「请求进入 ISP」。网页发送一次引导请求，不打开或占用原厂 USB 接口。HID 断开不代表已进入 ISP，网页看不到未授权的 USB 设备时仍可用原厂工具检查。
3. 在 WCHISPStudio 里确认目标芯片，写入并校验保存的 HEX。正常启动后，在本页「验证新固件」里连接 CH552 WebHID，先确认「维护模式」，再按需安装 v1、v2 检查心跳。

旧设备不响应、未暴露特征报告或签名不符时，按板卡说明用硬件 BOOT 进入原厂 ISP。恢复后的心跳固件不接收旧键盘的引导请求，以后如需原厂 ISP 仍需硬件 BOOT。

## 首次使用

**只在支持 5 V 编程且已确认 CH552 的 VCC 实际为 5 V 的板卡上烧录。** 网页勾选框只记录人工确认，无法测量电压。固定 3.3 V 板不可试写，勿把 5 V 接入 3.3 V 电源轨。参见 [CH552 手册第 6 章](https://atta.szlcsc.com/upload/public/pdf/source/20250604/42A3C50DAA04B3F8A21FE31210B5707D.pdf#page=13)。

1. 首刷会覆盖原应用。先保留原固件、确认板卡的原厂 ISP 恢复方式，按板卡说明进入原厂引导。如果 WinUSB 下出现代码 10，为 **引导设备** `4348:55E0` 或 `1A86:55E0` 恢复 WCH 原厂驱动。
2. 在 [WCHISPStudio](https://www.wch.cn/downloads/WCHISPTool_Setup_exe.html) 选择 CH552，保留原厂 ISP 和板卡原有引导脚配置。使用 `Ch552WebHid.hex` 作为用户程序，写入并校验。无需再写 BIN 或单独提供 IAP 文件。
3. 关闭原厂工具，正常重新插拔。应用设备 `1209:C55D` 使用系统 HID 驱动。用桌面 Chrome 或 Edge 打开 `flash.html`，点击「连接设备」，选择 **CH552 WebHID**。若本地文件受浏览器策略限制，可使用 HTTPS 或 localhost。
4. 初始显示「维护模式」。选择 v1、确认供电并烧录，观察每秒 1 次心跳。改选 v2，再次确认并烧录，观察每秒 4 次心跳。拔插后重新连接，确认版本保留。心跳计数从启动时重新开始。

每个应用是一个单独编译的 8051 函数。网页只传输配套的两份应用代码，固件逐字节核对，通过后才写入非活动槽并读回。相同版本不重复烧录。复用旧槽仍会改写提交记录，程序区编程寿命有限，请避免频繁切换。若传输中断，请重新连接检查实际版本。两个槽均无效时仍可在维护模式重试。

## 文件与构建

- `Ch552WebHid.bin` 与 HEX 表示相同的 14 KiB 应用区，止于 `0x37FF`。常驻程序低于 `0x3000`，两个 1 KiB 槽分别从 `0x3000`、`0x3400` 开始，原厂区从 `0x3800` 开始。
- `apps/heartbeat-v*.bin` 仅供本示例内部使用，缺少复位向量，不能当作首刷镜像。修改应用需重建配套的 HEX 和 HTML 并重装常驻程序。不兼容旧的 WebUSB 烧录页。
- `tools/build.py` 从 [心跳源码](apps/heartbeat.c)、当前目录的常驻程序和 [页面源码](ui/) 生成镜像、`Catalog.h`、`flash.html` 和 `recover.html`。请修改源文件后重建。

在此目录使用 Python 3、Arduino CLI 1.6.1、[CH55xDuino](https://github.com/DeqingSun/ch55xduino/tree/0.0.26) 0.0.26 和板包自带的 SDCC。在 Linux 或 WSL 可执行以下命令。

```bash
index=https://raw.githubusercontent.com/DeqingSun/ch55xduino/ch55xduino/package_ch55xduino_mcs51_index.json
arduino-cli core update-index --additional-urls "$index"
arduino-cli core install CH55xDuino:mcs51@0.0.26 --additional-urls "$index"
python3 tools/build.py
```

## 离线测试

可选的机器码测试使用 sdcc-ucsim 的 s51，浏览器测试需要 Node.js 20+、Playwright 和 Chromium。以下测试均无需连接硬件。构建检查会保留映射文件，`--keep` 需要一个尚不存在的目录。

```bash
mkdir -p build
python3 tools/build.py --check --keep build/verify
python3 tests/mcs51.py --build build/verify
cc -std=c11 -O2 -Wall -Wextra -Werror -Itests -I. tests/usb.c -o build/usb
cc -std=c11 -O2 -Wall -Wextra -Werror tests/device.c -o build/device
./build/usb
./build/device
node tests/browser.cjs build/device
node tests/recovery.cjs
node tests/browser.cjs build/device --recovery
```
