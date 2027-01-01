# CH552 WebHID 心跳验证版

本目录使用固定恢复层 Boot0 和单个 Boot1 + 心跳应用槽。它只提供厂商 HID，不模拟键盘，不执行命令。尚需在 CH552 样板上验证，不建议用于唯一可用设备。

## 已预装本版的设备

- 用桌面 Chrome 或 Edge 打开 [flash.html](flash.html)。页面内置配套整包，不访问网络。也可在网站「我的脚本 → 更新固件到辅助设备」打开「CH552 WebHID 维护台」。浏览器不允许本地文件使用 HID 时，可通过 HTTPS 或 localhost 打开。
- 连接时核对设备标识。恢复接口显示为 `CH552 Recovery`，正常接口默认显示为 `ChaoXing-Plus-Tools`。正常上电会先校验系统，再保留约 8 秒恢复窗口。窗口结束后自动进入已确认的应用。连接恢复接口会保持该模式，已确认的应用可点「返回正常模式」。
- 更新或修复前，请先核对设备、供电和单槽提示。**仅在确认芯片 VCC 为 5 V 的板卡上写入**，网页无法测量电压。固定 3.3 V 板不要试写或向其电源轨注入 5 V。参考 [CH552 手册第 6 章](https://atta.szlcsc.com/upload/public/pdf/source/20250604/42A3C50DAA04B3F8A21FE31210B5707D.pdf#page=11)。
- 更新时设备会重新枚举。如果浏览器要求授权，请重新选择同一台设备。网页完成同机、同事务、同版本核对和试运行确认后，再断电重插验证。正常 v2 每秒 4 次心跳。若显示「配置待修复」，在设备设置中重新写入诊断文本，留空即可清除。
- 连接中断或应用失联时，打开 [recover.html](recover.html)，点「等待修复设备」，重新插入并选择恢复接口。页面只接受与本版匹配的 [recovery.json](recovery.json)。未完成的包必须从头传输。单槽不保留上一版，无法自动回滚。
- 名称最多 32 个 UTF-16 码元，配置最多 2,544 个 UTF-8 字节。两者可单独修改。屏幕显示的是协议读回值，系统设备列表可能缓存旧名称。写入时请保持供电，不要频繁改写程序区。

## 镜像与兼容边界

| 文件 | 用途 |
| --- | --- |
| [Ch552WebHid.hex](Ch552WebHid.hex) / [Ch552WebHid.bin](Ch552WebHid.bin) | 工厂用户区镜像，两者内容相同，只写一种。包含 Boot0、已批准的 v2 应用及空诊断配置。 |
| [system.bin](system.bin) / [manifest.json](manifest.json) | 联合应用槽正文与清单，不含 Boot0、配置、提交标记或芯片保留区。不能作为首刷文件。 |
| [flash.html](flash.html) / [recover.html](recover.html) | 常规维护与独立救援，页面均自带同一份更新包。 |
| [legacy/Ch552WebHid/](legacy/Ch552WebHid/) | 原双槽心跳示例及其专用页面。旧版键盘仍使用网站原有的配置入口。 |

初次安装或替换固定层需要工厂操作。先备份旧内容，保留原厂引导、引导脚配置和芯片标识。用户区镜像止于 `0x37FF`，不含 DataFlash。若工装保留了旧 DataFlash，须先备份并单独使偏移 `0x48` 和 `0x64` 的旧启动标记失效，不能继承另一批次的试运行确认。不要擦除名称所在的 `0x00–0x47`。空白记录首次上电停在恢复模式，确认修复时直接核验已有应用、建立试运行记录，不重复写入 A 槽。

旧键盘和旧双槽心跳固件不能经配置接口安装新版 Boot0。本版也不自动迁移旧配置。只有固定层损坏或排除供电、授权和线缆问题后仍无法独立恢复，才考虑原厂硬件救援。普通维护页不提供进入原厂 ISP 的命令。

## 构建与复核

使用 CH55xDuino 0.0.26 板包的 SDCC build.13407_4、Python 3、C11 编译器，从本目录运行。可用 `ARDUINO_DIRECTORIES_DATA` 指定板包数据目录。新版本直接用 SDCC 链接，不再通过旧 Arduino 草图构建。

```bash
python3 tools/build.py
python3 tools/verify.py
python3 tools/verify.py --s51 --browser
```

最后一项需要 uCsim 的 `s51`、Node.js 20+、Playwright 和 Chromium。可用 `--s51 PATH`、`NODE_PATH` 与 `CHROMIUM_PATH` 指定测试环境。测试模拟寄存器、供电中断和浏览器传输，不连接硬件。要保留链接映射和工厂对照样本，运行 `python3 tools/build.py --check --keep build/verify`，目标目录必须尚不存在。

固定层在 [Approved.h](v2/Approved.h) 固化本批次两个完整 SHA-256 指纹。工厂对照版可启动，在线安装只接受已批准的 v2，不能降级或刷任意 BIN。更改源码后，构建器不会自动信任新程序。`python3 tools/build.py --candidates --keep build/review` 只生成待复核指纹，不修改任何出厂文件。扩展信任目录需要重新审核并部署固定层。此验证版没有面向任意未来版本的公钥签名升级能力。
