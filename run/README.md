# 部署

[docker-compose.yml](docker-compose.yml) 包含一个 `tikuhelper` 服务，运行 Go、Nginx 和单节点 Elasticsearch。下列命令默认在 `run/` 执行。升级已有部署请先读[升级与迁移](#升级与迁移)。

## 首次启动

**先限制外部访问。** Compose 默认向宿主机所有接口发布 8680 和 9043。请在可信网络内初始化。宿主机可访问 [IPv4 回环](http://127.0.0.1:8060/) 或 [IPv6 回环](http://[::1]:8060/)。

1. 选择数据库。保持 `SQL_DSN: "sqlite:data/tiku.db"` 即使用当前目录的 `data/tiku.db`。外接 MySQL、MariaDB、PostgreSQL 时提前建库并授权，只需修改 Compose 中的 `SQL_DSN`。连接示例与高级变量见[配置说明](../configs/README.md)。
2. 准备日志目录。Linux 或 WSL 的 POSIX 文件系统使用 `./prepare-log-storage.sh`。Windows Docker Desktop 共享目录请按[Windows 直接挂载](#windows-docker-desktop-直接挂载)设置访问权限。
3. 首次构建会自动从源码编译并内嵌 Windows 管理员脱机工具，无需在宿主机预先生成 `userexam-crypto.exe`，也不需要额外的构建参数。工具内容与 Windows 本机构建说明见[脱机工具说明](../tools/userexam-crypto/README.md)。

```bash
docker compose config --quiet
VUE_APP_SOURCE_REVISION="$(git rev-parse HEAD)" docker compose build tikuhelper
docker compose up -d --no-build
docker compose ps
docker compose exec -T tikuhelper /app/container-gateway --healthcheck
```

页头显示构建提交号的前 8 位，悬停可查看完整值。GitHub Actions、本地 Web 构建和仓库根目录的 `build.sh` 自动读取提交号。直接使用 Compose 时，按上例在构建前传入提交号。无 Git 元数据或构建参数时，标签隐藏。运行中的容器改环境变量不会改变已嵌入的前端。

构建也可与启动合并为 `VUE_APP_SOURCE_REVISION="$(git rev-parse HEAD)" docker compose up -d --build`。构建会下载与 amd64 或 arm64 匹配的 Elasticsearch 8.19.26 压缩包并核对 SHA-512。脱机工具由固定的 `linux/amd64` 构建阶段通过 Wine 编译，在 arm64 宿主上构建时需启用 x86-64 模拟（Docker Desktop 默认提供；独立 Buildx 环境需配置 binfmt）。

4. 新库内置账号为 `admin`，初始密码为 `123456`。首次登录并完成必要的协议流程后，仍使用公开初始密码的管理员可选择「修改并重新登录」或「暂时跳过」。关闭弹窗也会记录已提示。建议在对外开放前完成改密。重启和升级保留已有密码。首次改密时首尾空格也属于密码，按完整输入校验 72 字节上限。
5. 在「系统设置」确认站点和可信代理，在「默认账号配置」核对调用开关和价格。需要 HTTPS 时将匹配的证书与私钥放入 `nginx/ssl/`，并核对实际域名、证书链和有效期。

## 升级与迁移

**首次升级会使旧网页登录失效一次，并暂停升级前的脚本长短地址和启动链接。** 请安排维护时段，通知使用者更换入口。已有客户端仍可在有效租约内继续使用原主机。换发后旧入口不再接收新启动。若未设置短地址模板，可从允许分配的 HTTPS 站点随机生成同主机短路径。旧的未用票据不能再激活新会话。

1. 停止写入，保留旧镜像、Compose 文件、旧配置、代理名单、完整业务库、上传文件、日志、证书和实际诊断卷。SQLite 应使用一致备份，避免只复制仍有未合并 WAL 的主文件。不要执行 `docker compose down -v`。
2. 在隔离副本上用新版服务完成结构升级。旧版覆盖文件中的配置和代理名单挂载应移除。**改连接串只会切换数据库**，更换数据库类型还需迁移业务表。
3. 在仓库根目录运行 `python3 tools/数据库迁移工具.py` 进入中文向导。Python 需 3.10 或更高版本，依赖见 [requirements.txt](../tools/migration/requirements.txt)。先预检，再迁移至空库并校验。SQLite 目标使用新文件，服务型数据库使用已建好的空库或空 schema。连接参数中的路径按运行工具时的工作目录解析。

交互迁移会在预览后关闭源库快照。确认停写后，工具重新建立只读快照并复检，再复制和校验。使用 `--yes` 时，运行命令前就要完成停写。保持停写直至独立校验并切换完成。工具在复制业务数据之后、发布目标库之前，按目标数据库方言创建空的搜索索引变更队列和六个内置触发器。工具保留对自定义触发器和改动过的索引触发器的阻断。目标库首次启动重新生成索引标识和同步位置，旧队列、旧标识和旧同步位置均留在源库。当目标为 PostgreSQL 时，发布并完成全量核对后会自动对本次迁移的全部表（含索引变更队列）执行 `ANALYZE`，避免切库初期因统计信息未更新导致查询退化。

如果源库是 MySQL 或 MariaDB，源连接账号需要能查看业务表的触发器。服务器会向缺少 `TRIGGER` 权限的账号隐藏相关定义，迁移工具无法用这些账号判断自定义触发器是否存在。源快照仍以只读事务读取。若账号看不到两张历史表中的任一张，工具还会检查是否具有源库级的 `SELECT` 或 `TRIGGER` 权限，防止把无权查看的表误判为不存在。

以下示例从仓库根目录执行。`SOURCE_DSN`、`TARGET_DSN` 代表事先设置的两个连接串变量。示例路径指向自行备份的旧文件。只需导入旧设置时直接执行最后一条命令，按实际情况省略其中一个文件选项。

```bash
python3 tools/数据库迁移工具.py preflight --source-env SOURCE_DSN --target-env TARGET_DSN
python3 tools/数据库迁移工具.py migrate --source-env SOURCE_DSN --target-env TARGET_DSN
python3 tools/数据库迁移工具.py verify --source-env SOURCE_DSN --target-env TARGET_DSN
python3 tools/数据库迁移工具.py import-settings --target-env TARGET_DSN --config backup/config.yaml --proxies backup/trusted_proxies.txt --dry-run
```

**历史库预检**　请将 `preflight --json` 的 `tables` 和 `compatibility` 与备份清单核对。工具可迁移结构匹配的 `ai_model_architectures` 和 `location_cache`，保留旧版 15 种自增主键的 BIGINT 宽度，并检查现有值和下一编号是否在应用的 int32 范围内。旧版同时缺少三个脚本续用字段时，目标的 `short_entry_disabled`、`archived_script_id`、`archived_script_name` 分别按关闭、NULL 和空字符串补齐。缺少的已知查询索引在目标补建。其他结构差异仍需先在隔离副本核对。

**迁往 PostgreSQL 时遇到账单题干 NUL**　默认停止。若预检提示旧版尾部填充，先备份，再给上述 `preflight`、`migrate` 和 `verify` 三条命令都追加 `--strip-billing-nul-padding`。仅当 `billing_records.question_text` 恰好 512 字符、去掉尾部 NUL 后超过 512 个 UTF-8 字节且与同一行计费快照解码出的题干一致时，才在目标副本去掉填充。`billingNulPadding` 报告涉及行数及字符数。源库、计费快照和二进制内容保持原样。其他文本 NUL 仍会阻止迁移。

如果 MySQL 或 MariaDB 目标库启用了 binlog 且应用账号创建触发器报 `1419`，给 `preflight` 和 `migrate` 加 `--trigger-admin-env TARGET_TRIGGER_DDL_DSN`。该变量仅在运行迁移工具时提供，并指向与 `TARGET_DSN` 相同的库。工具用目标应用账号作为触发器的 `DEFINER`。独立 `verify` 仍使用 `TARGET_DSN`，同时核对队列结构及六个触发器。

4. 仅原样保留的停用出厂样例会被跳过，改过请求头或正文的渠道仍会保留。确认旧设置预览后，去掉 `--dry-run` 再执行，按提示确认。目标必须有新版表结构。该操作仅补缺失项，导入原 `siteHosts`、`recordEmptyAnswer`、代理名单及自定义 `api[]`，跳过未启用的出厂样例。核对内网地址并授权后再启用相关渠道。服务日常启动不扫描旧文件。
5. 停止隔离服务，将 Compose 指向已验证的库，重建并核对登录、余额、代理、渠道凭据和账单。在「我的脚本」或「脚本管理」中按需更换短地址、重新生成长地址和长命令，重新分发后再恢复对外访问。重复启动不会再次暂停已更换的入口。

从旧双容器部署升级时，先核对同一 Compose 项目中的旧 Nginx 服务，防止端口被占用。确认后可在启动命令中使用 `--remove-orphans`。若需回退，切换前先停写。新库已有写入时先完成数据核对和补偿。直接恢复旧备份会丢失新写入，也可能重新启用已暂停的链接和旧密钥。

## 网络入口

| 宿主端口 | 处理路径 | 用途 |
| --- | --- | --- |
| `127.0.0.1:8060`、`[::1]:8060` | 直接进入 Go 8060 | 本机 WebUI、API 和协议，不经过 Nginx |
| `8680` | Nginx HTTP → Go 8061 | 普通页面及通过核验的本机和局域网会话 |
| `9043` | Nginx HTTPS → Go 8061 | 有证书时提供 TLS，对外服务使用此入口 |

Go 8061 仅在容器内回环监听，Elasticsearch 9200 和 9300 同样只对容器内部开放。两个 Go 入口共用数据库、任务队列和计费状态。不要把 8060 改成面向公网或局域网的发布方式。

本地 HTTP 业务同时核对真实连接来源和实际 Host。允许 `127.0.0.1`、`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`[::1]`、IPv6 唯一本地和链路本地地址。局域网客户端请使用私有 IP 和 8680 端口，例如 `http://192.168.1.8:8680` 或 `http://[fd00::8]:8680`。明文可能暴露题目与凭据，客户端需逐地址确认。浏览器无法解析带接口区号的 IPv6 地址时，请换用其他可达地址。公网受保护业务、D04 状态上报和正式 PS1 脚本启动仍需 HTTPS。

Win7 等旧版系统可使用 HTA 启动入口（`mshta <脚本地址>`，同时兼容旧版 `mshta <脚本地址>/payload.hta`）。对裸脚本地址的 `GET` 请求会按 `User-Agent` 自动区分 `mshta`（IE/Trident，返回 `application/hta` 与 `Cache-Control: private, no-cache`）与 PowerShell（返回 `text/plain` 与 `Cache-Control: no-store`），并统一返回 `Vary: User-Agent`，外部反代/CDN 不应对脚本入口做跨客户端共享缓存。HTA 入口默认与脚本协议一致（公网默认 HTTPS）；若需在无 TLS 1.2 的旧版系统上使用明文 HTTP，管理员可在「系统设置 / 脚本地址设置」中显式开启「允许旧版系统 HTA 使用明文 HTTP」（默认关闭）。该开关仅放宽 HTA 预览、取票、兑换与二进制下载四步链路，普通 WebUI、PS1 脚本、D04 上报与客户端激活/远程自毁仍强制要求 HTTPS。如需对外提供无端口 `http://<host>/...` HTA 入口，请将外部 80 端口反代转发到容器 8680 端口，且不要对该 HTA 域名配置强制 301 HTTPS 重定向或 HSTS。

「系统设置 → 可信代理 IP」支持逐行填写 IPv4、IPv6、CIDR 及 IPv4 范围。填写后，普通客户端 IP 解析还会补入本机和私网段。**留空会信任所有来源的 `X-Forwarded-For`，客户端 IP 可能被伪造。** 仅显式配置的上游可转发 HTTPS 协议和协议审计来源，转发头不能取得本地会话资格。

保存后 Go 和网关约每三秒复核数据库。页面自动核对已保存名单的生效状态，区分「已保存，等待生效」「已生效」及「加载失败」。状态检查不会覆盖编辑中的内容。网关校验配置并确认新 worker 启动后再切换。读取失败保留上一次有效配置，冷启动读取成功前不信任外部转发头。

## 系统设置与渠道

- 「保留站点 Host」填写精确域名或 IP，保护该主机全部端口和路径。保留项自动显示在脚本管理的禁止名单顶部。允许模板 `*.example.test` 会跳过保留的 `tiku.example.test`，其他符合规则的主机仍可分配。冲突短地址在确认保存后暂停，撤销保留也需要更换原链接。
- 保留项留空时，普通未占用主机仍可提供站点能力。独立脚本主机保持隔离。长地址可使用保留站点，路径为 `/api/script-long-addresses/{id}/{linkId}`。GET、POST、PUT、PATCH、DELETE 等请求均只读展示。HEAD 无响应正文，OPTIONS 用于预检。访问仍需登录、WebUI 签收和本人或管理员权限，查询不会发放启动凭据或创建租约。
- 「更换 JWT 密钥」需单独确认。服务使用密码学随机源生成 32 字节密钥并写入业务库，页面不显示密钥。更换后所有网页登录包括当前管理员会话失效。普通访问令牌、设备绑定与已有租约不受影响。签名初始化标记丢失但已有新版密钥时，服务会停止初始化。请从一致备份恢复整组签名记录，勿手动删除或补写标记。
- 「记录无答案的问题」默认关闭。开启后，已执行且确认无答案的题目可在题库管理中筛选并补答。鉴权失败、接口异常、超时和要求不收录的请求不写空答案。
- 「默认账号配置」可新增自定义渠道。启用后会使用已保存的默认凭据，请逐项检查旧版曾关闭「使用默认参数」的渠道。请求自带凭据优先，匿名请求不能使用系统凭据和本地题库。
- 「直接答题」和「AI 搜索」分别设置渠道开关与单价。默认直接答题优先查本地，未命中时可并发请求，多个渠道提供可用答案会分别计费。AI 每题调用上限为 `0` 表示不限次数，未命中和失败也占用调用额度，按实际提供可用候选的次数收费。缓存和请求复用不额外计费，联网搜索单独计次。使用自带模型密钥时，沿用默认模型名或地址不会产生系统模型费。实际命中的系统题库仍按设置计费。更换 AI 服务来源时须单独设置新密钥或清空原密钥。
- 已移除旧的每 IP 每 60 秒 120 次全局限制。登录失败保护、协议登记保护、设备配额、风控、请求体限制和上游限额仍有效。

## 搜索与备份

Elasticsearch 以非特权账号在同一容器内运行，初始堆为 512 MiB。单独的 `tiku-esdata` 命名卷挂载到 `/var/lib/tiku-elasticsearch`。索引可从业务库重建，初次建索引、同步落后或故障时仍可使用数据库。进入「系统设置 → 搜索索引」查看已索引数量、待同步数量和异常状态。独立运行 Go 时使用数据库检索。

恢复业务库时先停写并停止服务。再次启动时，系统会核对业务库记录的同步位置与索引 UUID、写入序号。旧版没有同步记录，或保留的索引卷与恢复的业务库不一致时，服务会自动重建索引，期间由 SQL 提供检索。

### 补全索引触发器

索引服务在启动时及运行期间约每 30 秒检查 `tiku`、`tiku_answer_evidence` 的新增、修改和删除触发器。缺失时使用 `SQL_DSN` 指定的账号补齐并重建索引。发现定义冲突时保留现有触发器，系统设置显示异常并回退 SQL。

MySQL 或 MariaDB 开启 binlog 时，如果页面报 `1419`，可用已更新的服务镜像运行一次性维护命令。执行后按提示输入与 `SQL_DSN` 指向同一实例和库名的 DBA 连接串。请在可信的维护环境中运行，远程连接按数据库策略配置 TLS。

```bash
docker compose exec tikuhelper /app/tiku-adapter --repair-search-triggers
```

命令只创建缺失的内置触发器，按应用连接匹配的账号设置 `DEFINER`。DBA 连接仅在维护进程中使用，无需写入 Compose。应用账号授权和 binlog 全局配置保持原样。追踪系统设置里的索引状态，待显示「Elasticsearch 正常」并且待同步为零后，再验证题库检索。

一次性维护会核对定义者是否直接拥有两张题库表的 `TRIGGER`、读取 `id` 的 `SELECT` 和变更队列的 `INSERT` 权限。MariaDB 仅靠定义者的默认角色授权时，其他账号的题库写入也可能失败。跨库迁移会先在暂存表上创建触发器，因此目标 MariaDB 需具备对应的库级直接授权。

业务库应完整备份，包括 `system_settings` 中的密钥。SQLite 默认位于宿主机 `data/tiku.db`，外部数据库需单独备份。工单图片密钥保存在业务库中，不能只还原图片文件。旧部署若使用 `TIKU_TICKET_ATTACHMENT_KEY` 或 `TIKU_REFUND_PROOF_KEY`，保留现有值直到确认原图片可读，切勿随意更换。上传文件、证书、日志、诊断回执及其保留设置也需分别保存。

## 扩展诊断日志存储

### Windows Docker Desktop 直接挂载

默认 Compose 直接把当前目录的 `logs` 挂载到 `/app/logs`。应用日志、诊断回执、保留设置、JSONL 文件和设备状态快照都保存在这个宿主机目录。启动前请在 Windows 文件夹的“安全”选项中限制读写权限，只允许服务运行账号和受信任的管理员访问。使用本机磁盘，避免网络盘、同步盘和多人写入同一份 SQLite 文件。

在部署目录打开 PowerShell，创建缺失的目录后即可构建并启动；脱机工具会在首次构建时自动编译。已有部署升级前先停服务并备份 `data` 和 `logs`。

```powershell
New-Item -ItemType Directory -Force .\logs | Out-Null
docker compose up -d --build
docker compose exec -T tikuhelper stat -c "%a %n" /app/logs
```

服务启动时会核对 `/app/logs` 的实际挂载和文件系统选项，再用空临时文件检查能否保留 `0600` 权限。请先在 Windows 上限制此文件夹的访问权限。

- 从 PowerShell 直接挂载时，Docker Desktop 的 `9p` 可能带有 `aname=drvfs` 和 `metadata`。Windows 创建的目录显示 `0777`，但新文件可以保留私有权限。此时若挂载根目录属于服务进程用户，启动时会核对挂载与目录身份，只把该根目录从 `0777` 收紧到 `0755` 并复查。子目录、回执文件及属主保持不变。
- 如果新建私有文件仍固定显示 `0777`，已识别的共享目录依靠 Windows 访问控制。服务仍检查文件类型、链接和挂载范围。若无法自动识别，请核对 Windows 共享来源和访问权限，或改用能保存 POSIX 权限的目录。
- 已经运行的旧镜像若提供 `--repair-log-storage`，核对路径和备份后，可按下文命令显式收紧支持文件权限的挂载根目录。无需删除回执库或改为特权容器。

在后台打开「客户端诊断日志」，核对历史回执。重建容器后再次查询，同一事件应只出现一次。

#### 曾使用旧版命名卷的部署

旧覆盖文件创建的 `client-diagnostics` 卷内，`/app/diagnostics/store` 可能比宿主机 `logs` 更新。请先保留原卷、旧覆盖文件、Compose 项目名和部署目录。继续使用时将原卷挂到 `/app/diagnostics`，启动和诊断维护命令均自动识别。挂入空卷会在验证后一次性复制旧诊断数据，原目录保持不变。两个位置都有历史且无法确认同源时，服务会停止并提示核对，请保留两份备份并只挂载选定的历史。不要删除原卷或使用 `down -v`。

如要切换到直接挂载，请先停止原容器和其他写入者，保持旧容器存在，另存原 `logs` 和 `data`。在一个新的空备份目录中复制旧容器的整个 `/app/diagnostics/store`，例如 `docker cp tikuhelper:/app/diagnostics/store ./diagnostics-backup`。核对文件和归属后，把备份内的 `client`、`extension`、`d04-status-v11` 等实际存在的诊断目录作为一组放到新的 `logs` 下，保留隐藏目录及完整数据库文件，另外恢复原有应用日志。不要将两个不同回执库合并或覆盖已有目录。切换为主 Compose 后核对历史回执、设置和快照。若验证有误，先停止新容器，再用保留的旧版覆盖文件及原卷恢复。两个存储之间不会自动同步新增记录。

### 支持 POSIX 权限的宿主目录

部署示例将宿主机的 `run/logs/` 挂载为容器的 `/app/logs/`。启动前执行 `./prepare-log-storage.sh`。部署目录应由可信账号管理，不能允许组或其他用户写入。脚本仅在日志目录不存在时以 `0750` 创建，已有权限不自动修改。当前 Compose 使用简写挂载，请主动准备目录，避免 Docker 按默认权限创建。请确认容器实际运行账号可以写入。独立运行 Go 时，扩展诊断默认使用工作目录下的 `logs/`，不随 Gin 日志的 `-log-dir` 移动。

若清理报告 `receipt journal requires its own private storage path`，先确认实际挂载与服务账号。可在 Compose 目录执行以下只读检查。

```bash
docker inspect --format '{{range .Mounts}}{{if eq .Destination "/app/logs"}}{{printf "%s %s rw=%t\n" .Type .Source .RW}}{{end}}{{end}}' \
  "$(docker compose ps -q tikuhelper)"
docker compose exec -T tikuhelper sh -c '
  pwd; id
  for p in logs logs/client logs/client/.diagnostic-receipts logs/client/.diagnostic-receipts/journal.sqlite; do
    if [ -e "$p" ] || [ -L "$p" ]; then stat -c "%a %u:%g %F %n" "$p"; fi
  done
'
```

Docker Desktop 可能显示内部转接路径。若共享目录固定为 `0777`，请按 [Windows 直接挂载](#windows-docker-desktop-直接挂载)核实访问控制和挂载类型。下列权限修复命令适用于可持久修改权限的挂载。

如果报错点名 `/app/logs`（如 `0777`），先确认这是当前服务实际使用的日志挂载、属主和已有数据可信，并完成备份。更新镜像后，可在部署所用的 Compose 目录中直接修复运行中容器的实际挂载。该操作也适用于自定义宿主路径。

```bash
docker compose exec -T tikuhelper /app/container-gateway --repair-log-storage
```

命令使用容器服务账号，拒绝符号链接。成功时打印修复前后的权限，如 `0777 -> 0755`。不需要重启，后台清理会自动重试。若尚未更新镜像、容器未运行或服务账号无权修改权限，请在宿主机以有权限的账号修复实际绑定源。样例 Compose 确认源是当前部署目录下的 `logs/` 后，可执行以下命令。

```bash
./prepare-log-storage.sh --repair-existing
```

两种方式均只去除日志根目录本身的组和其他用户写位，不递归、不接管属主、不修改已有回执数据库。对于已识别的 Windows 共享盘，维护命令仅核对存储路径并提示使用 Windows 访问控制，保留原有权限显示。

`logs` 和 `logs/client` 必须是真实目录，不能允许组或其他用户写入。`.diagnostic-receipts` 及其 `journal.sqlite` 需为属主私有（通常为 `0700` 和 `0600`）。只在确认路径、所属账号与数据来源，并备份后，修复被点名的目录或文件。不要递归修改日志权限，不要跟随符号链接修复，也不要删除或重置回执库。若错误指向 SQLite 的 `application_id`、`user_version` 或 `journal_mode`，应先确认是否误挂载、误换库或被外部工具改动，不要让程序接管不明数据库。已运行的服务修复挂载源后，后台清理会重新尝试。更新部署时，先执行目录预配，再启动 Compose。

诊断子目录或回执库文件权限异常时，另有显式的 `--repair-diagnostic-storage` 命令。仅适用于已核实来源和属主、完成备份且支持 `openat2` 的 Linux 挂载。命令只收紧固定路径权限，详见[排查和验证](../../TikuDoc/plans/2026-12-14-diagnostics-and-script-consent.md#远端-503-排查)。

## 网关与热更新

| 修改项 | 生效方式 |
| --- | --- |
| `nginx/extra-config/*.conf` 和 `*.inc` | 网关自动检测并校验，跳过冲突或语法错误的扩展文件 |
| `nginx/ssl/` | 按 PEM 内容和 SAN 配对证书、私钥，自动更新快照 |
| `nginx/html/Wechat_qc_code.jpg` | 按当前目录挂载读取。二维码由 Go 校验 Host，缺失或无效时返回 404 |
| Compose 环境变量与挂载 | 重建容器，例如 `docker compose up -d --no-build --force-recreate tikuhelper` |

首次没有能配对的证书时，HTTP 仍可用，9043 不监听。更新期间源文件缺失或损坏时，仍有效的快照可以继续服务。只有过期配对时，网关可能保留 TLS 监听并报告「HTTPS 未就绪」。请以实际域名验证证书，不能以 HTTP 健康或端口可连接代替。

健康检查覆盖 Nginx 配置、Go 的两个监听器和 8680 代理链路。Go 或 Nginx 异常退出时由 Compose 恢复容器。索引服务失败时单独重试，业务可以回退数据库。

在仓库根目录运行 `node --test test/deployment-nginx.test.mjs` 可检查部署模板和日志准备脚本。设置 `TIKU_GATEWAY_TEST_IMAGE` 为本次构建的测试镜像标签后，还会创建独立的临时容器验证双栈发布、代理、证书热更新、诊断卷与启动流程。
