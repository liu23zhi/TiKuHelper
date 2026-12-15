# 部署

本目录是可直接运行的部署样例（`config.yaml` + `docker-compose.yml` + Nginx 反代）。

启动后可通过 `http://localhost:8680` 访问 WebUI/API，启用脚本泛域后仍可使用此本机入口。HTTPS 可选；需要时将证书与匹配私钥放进 `nginx/ssl/`（说明见该目录 README），没有有效配对证书不影响 HTTP 启动。

使用 Windows Docker Desktop 共享目录时，按 [Windows 诊断专用卷](#windows-docker-desktop-诊断专用卷)启动。

基础 Nginx 模板编译在镜像内；需要额外 `server` 或片段时放入可选的 `nginx/extra-config/` 目录。本部署文件不读取宿主机的 `${...}` 插值；可选参数直接编辑 `docker-compose.yml` 的空值，再执行：

```bash
cd run && ./prepare-log-storage.sh && docker compose up -d --build
```

Compose 将 `./nginx/html/` 目录只读挂载到 `/usr/share/nginx/html/`；可选二维码文件路径为 `./nginx/html/Wechat_qc_code.jpg`。二维码与其他普通 API 一样由 Go 校验请求 Host；当前或历史独立脚本 Host 不提供该资源，未被独立脚本占用的 Host 可按普通站规则获取图片。文件缺失、为空或不是可读 JPEG 时返回 404，不影响服务启动，也不会因为缺少单文件挂载源而被 Docker 创建成目录。

Nginx 始终向后端透传原始 Host，不直接回复图片，也无需重载网关来识别文件。替换绑定挂载文件后请确认容器仍见到新文件（宿主若原子替换单文件，需重建挂载）。

业务数据库持久化在容器的 `/app/data`。诊断回执、历史日志和保留设置另外存放，备份时也需要包含实际诊断存储。

## 扩展诊断日志存储

### Windows Docker Desktop 诊断专用卷

Windows 共享目录在 Linux 容器里可能固定显示 `0777`。如果日志报错点名 `/app/logs` 的组和其他用户写权限，请使用包含本次修复的镜像和 [docker-compose.windows.yml](docker-compose.windows.yml)。此配置保留原来的应用日志、数据库和端口设置，单独将客户端诊断放入 Docker 命名卷。

1. 将覆盖文件放在当前部署的 `docker-compose.yml` 旁。下列 PowerShell 命令假设服务名为 `tikuhelper`，使用原有的 Compose 项目名和部署目录。自定义部署请保留原 `/app/data` 和 `/app/logs` 挂载，核对 `docker compose config`，避免误用另一个项目的卷。
2. 已有部署先执行 `docker compose stop tikuhelper`，停止其他写入同一目录的进程。确认旧日志可信，完整备份实际的 `data` 和 `logs`，预留复制诊断数据的空间。全新安装没有 `logs` 时先执行 `New-Item -ItemType Directory logs`。
3. 更新镜像后启动。使用已构建的镜像时直接运行下列命令。从源码构建时按原有构建参数先构建新镜像。

```powershell
docker compose -f docker-compose.yml -f docker-compose.windows.yml up -d
docker compose -f docker-compose.yml -f docker-compose.windows.yml exec -T tikuhelper stat -c "%a %n" /app/diagnostics/store
```

确认诊断根目录为 `700`，在后台刷新「同意记录」和「客户端诊断日志」，核对原有设置、列表和导出。新安装在首次有效上报前不会创建回执库。

未使用 Compose 时，在原启动命令中保留现有挂载，并为同一实例固定使用 `-e TIKU_DIAGNOSTIC_STORAGE=volume --mount type=volume,source=tikuhelper-client-diagnostics,target=/app/diagnostics`。不同实例应使用不同的卷名。

覆盖文件设置 `TIKU_DIAGNOSTIC_STORAGE=volume`，将项目专用的 `client-diagnostics` 命名卷挂到 `/app/diagnostics`。首次启用只复制 `/app/logs` 下的 `client`、`extension`、`d04-status-v11`，保留各模式的历史记录、原回执库和回传设置。校验通过后一次性启用 `/app/diagnostics/store`。原目录中的诊断文件保留为切换时的副本。若初始化失败，先检查容器日志、卷挂载、旧库完整性和空间，不要删除回执库或强行改权限。

**后续升级和重建继续带上两个 `-f` 参数并使用同一项目名。** 新回执和设置只写入命名卷，重启不会重新导入旧副本。另行备份命名卷，避免 `docker compose down -v` 删除数据。回滚前先停服并备份新卷，直接移除覆盖文件无法带回切换后的新增数据。仅更新镜像而不启用此卷的站点仍使用原存储。

### 支持 POSIX 权限的宿主目录

部署示例将宿主机的 `run/logs/` 挂载为容器的 `/app/logs/`。启动前执行 `./prepare-log-storage.sh`；部署目录应由可信账号管理，不能允许组或其他用户写入。脚本仅在日志目录不存在时以 `0750` 创建，已有权限不自动修改。Compose 不再自动创建此绑定源。请确认容器实际运行账号可以写入。独立运行 Go 时，扩展诊断默认使用工作目录下的 `logs/`，不随 Gin 日志的 `-log-dir` 移动。

若清理报告 `receipt journal requires its own private storage path`，先确认实际挂载与服务账号。可在 Compose 目录只读查看：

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

Docker Desktop 可能显示内部转接路径。若共享目录固定为 `0777`，使用[专用卷](#windows-docker-desktop-诊断专用卷)。下列权限修复命令适用于可持久修改权限的挂载。

如果报错点名 `/app/logs`（如 `0777`），先确认这是当前服务实际使用的日志挂载、属主和已有数据可信，并完成备份。更新镜像后，可在部署所用的 Compose 目录中直接修复运行中容器的实际挂载（也适用于自定义宿主路径）：

```bash
docker compose exec -T tikuhelper /app/container-gateway --repair-log-storage
```

命令使用容器服务账号，拒绝符号链接；成功时打印修复前后的权限，如 `0777 -> 0755`。不需要重启，后台清理会自动重试。若尚未更新镜像、容器未运行或服务账号无权修改权限，请在宿主机以有权限的账号修复实际绑定源。样例 Compose 确认源是当前部署目录下的 `logs/` 后，可执行：

```bash
./prepare-log-storage.sh --repair-existing
```

两种方式均只去除日志根目录本身的组和其他用户写位，不递归、不接管属主、不修改已有回执数据库。不要换库；不支持 POSIX 权限的文件系统需将原日志与回执完整备份并迁移到支持权限的存储。

`logs` 和 `logs/client` 必须是真实目录，不能允许组或其他用户写入；`.diagnostic-receipts` 及其 `journal.sqlite` 需为属主私有（通常为 `0700` 和 `0600`）。只在确认路径、所属账号与数据来源，并备份后，修复被点名的目录或文件。不要递归修改日志权限，不要跟随符号链接修复，也不要删除或重置回执库。若错误指向 SQLite 的 `application_id`、`user_version` 或 `journal_mode`，应先确认是否误挂载、误换库或被外部工具改动，不要让程序接管不明数据库。已运行的服务修复挂载源后，后台清理会重新尝试；更新部署时，先执行目录预配，再启动 Compose。

诊断子目录或回执库文件权限异常时，另有显式的 `--repair-diagnostic-storage` 命令。仅适用于已核实来源和属主、完成备份且支持 `openat2` 的 Linux 挂载。命令只收紧固定路径权限，详见[排查和验证](../../TikuDoc/plans/2026-12-14-diagnostics-and-script-consent.md#远端-503-排查)。

首次登录：内置账号为 `admin`，首次建库使用 `TIKU_ADMIN_PASSWORD`，留空时使用 `123456`。用库中实际密码即可网页登录；默认密码提示仅写终端日志。重启与升级不会重置既有密码。

## 用子域名作为脚本短地址

以自有域 `example.test` 为例：将 `tiku.example.test` 与脚本泛域指向此入口；使用 HTTPS 时，证书须覆盖相应主机名。下面是配置示例，不会自动修改 DNS 或签发证书。

- 在管理员脚本域名配置中允许 `*.example.test`，为一个脚本分配标签 `a`。访问 `https://a.example.test/` 时，后端按 Nginx 透传的原始 Host 定位已分配的短地址，不需要再拼 `/aaa`。域名不代替既有的授权状态、时段、次数和会话校验。
- `tiku.example.test` 未被独立脚本占用时可访问普通 WebUI/API。`siteHosts` 可留空；它不是平台访问白名单，只用于保护明确列出的根地址 Host 不被脚本占用。需要保护 `tiku.example.test` 时，将它加入 `siteHosts` 或脚本禁止名单 `DeniedDomains`。
- 启用泛域后，未被独立脚本占用的 Host 均可访问普通 WebUI/API，包括尚未分配的泛域子域，无需逐一加入 `siteHosts`。管理员自定义脚本禁止名单 `DeniedDomains` 只禁止脚本使用，不会让未占用的 Host 失去平台访问。
- `localhost`、`*.localhost`、回环地址（如 `127.0.0.1`、`::1`）和未指定地址（如 `0.0.0.0`、`::`）内置禁止分配给脚本，这些请求 Host 仍可访问普通 WebUI/API，清空可编辑的禁止名单也不能释放它们供脚本使用。
- 已占用的独立脚本 Host 不提供普通站页面或普通 API；脚本迁移、改名后的历史独立地址仍保留占用。路径型脚本只占用对应路径，不独占整个 Host，原来明确配置并且仍获授权的路径型短地址可继续使用。

## Compose 可选参数

Compose 中保留这些变量名是为了让服务读取统一配置，但值默认直接写成空字符串；不要在命令行或 `.env` 中期待自动替换。

| 配置 | 是否必填 | 空值行为 | 手动填写限制 |
|---|---|---|---|
| `TIKU_APP_MODE` | 否 | 等同 `production` | 只能填 `production` 或 `development`；不区分大小写。 |
| `JWT_SECRET` | 否 | 从数据库复用密钥；没有时生成随机密钥并持久化 | 至少 32 个 UTF-8 字节；没有最大长度和字符集限制，可用特殊符号。首尾空白会裁剪；更换后旧 JWT 失效。 |
| `TIKU_ADMIN_PASSWORD` | 否 | 首次建库创建 `admin`，密码为 `123456` | 最多 72 个 UTF-8 字节，可用特殊符号。生产模式建议至少 8 个字符并包含大小写、数字、特殊字符；不满足时记录警告但仍启动。已有账号密码不会被环境值重置。 |
| `TRUSTED_PROXIES` | 否 | 与文件都无有效内容时信任所有 `X-Forwarded-For` 来源 | 非空时优先于文件；填写逗号分隔的 IP/CIDR。`none` 与空值相同，不能用来表达“完全不信任”。 |
| `TRUSTED_PROXIES_FILE` | 否 | 空值读取 `/app/trusted_proxies.txt` | 可填写容器内文件路径。空值对应的默认文件不存在按空文件处理；明确填写的路径不存在会拒绝启动。文件为空且 `TRUSTED_PROXIES` 为空时信任所有；文件含不可解析条目会拒绝启动。 |
| `TZ` | 否 | 固定 `Asia/Shanghai` | 本部署不从宿主环境读取；需要其它时区时直接修改 Compose 文件。 |

可信代理的优先级是 `TRUSTED_PROXIES` 非空值，然后是 `TRUSTED_PROXIES_FILE` 指向的文件，最后才是空配置的全信任回退。`TRUSTED_PROXIES` 配置具体 IP/CIDR 时，服务端仍会补入本地、Docker 和私网段；这些设置只影响来源 IP 和转发协议判断，不会改变脚本域名禁止规则。

工单图片始终启用，图片仍会加密保存并经过内容检测。首次启动自动生成图片加密密钥并随数据库保存，无需另配开关或环境变量。备份时须完整备份数据库，勿删除或修改 `system_settings` 中的 `ticket_attachment_encryption_key`。已有部署的 `TIKU_TICKET_ATTACHMENT_KEY`（或兼容的 `TIKU_REFUND_PROOF_KEY`）会作为初始密钥保存；保存后即使取消该环境变量也能读取原图。修改环境密钥会因与已保存密钥不一致而拒绝启动，避免历史图片失效。

## 网关与热更新

镜像内的 `/app/container-gateway` 同时托管 Nginx 和 Go。Go 仅监听 `127.0.0.1:8061`；Nginx 负责宿主回环入口 `8060`、HTTP `8680` 和有证书时的 HTTPS `9043`。直接运行 Go 二进制的默认端口仍为 8060。

| 改了文件 | 是否需要重启 | 行为 |
|---|---|---|
| `nginx/extra-config/*.conf`、`*.inc` | 不需要 | 以 HTTP 上下文合并到镜像模板；冲突或语法错误的单文件跳过，其他配置继续通过 `nginx -t` 后 reload |
| `nginx/ssl/` | 不需要 | 递归按 PEM 内容与 SAN 匹配证书/密钥；使用私有快照，不依赖源文件持续完整 |
| `trusted_proxies.txt`、`TRUSTED_PROXIES`、`TRUSTED_PROXIES_FILE` | 需要重启 `tikuhelper` | 入口来源策略在启动时读取；文件路径为空时默认读取 `/app/trusted_proxies.txt` |
| `nginx/html/*` | 不需要 | 静态文件直接读取 |

`TRUSTED_PROXIES` 非空时优先于文件。它留空且 `TRUSTED_PROXIES_FILE` 为空时，服务先尝试读取工作目录默认文件 `trusted_proxies.txt`（容器内为 `/app/trusted_proxies.txt`）；默认文件不存在或为空，才回退为读取任意来源的 `X-Forwarded-For`。如果明确填写了文件路径，该路径不存在会拒绝启动。填写具体 IP/CIDR 时仍补充已有的本地与私网范围；文件含不可解析条目会拒绝启动。HTTPS 协议头只接受明确填写的上游 IP/CIDR，未受信来源不能伪造 HTTPS；直接访问 9043 时始终按 TLS 判定。Go 只信任本容器回环 Nginx 的转发头。

首次没有有效证书时 HTTP 正常运行、9043 不监听，日志及健康检查输出会标明“HTTPS 未启用”。后续放入有效证书会自动启用 HTTPS；源文件暂时缺失/损坏时保留仍有效的快照，快照全部过期后关闭 TLS。Nginx 的配置检查与实际 worker 代际切换都成功才接受候选版本。

健康检查同时验证活动 Nginx 配置、直连 Go 的 `/readyz` 和经 Nginx 的 `/readyz`，因此数据库或代理不可用会显示 unhealthy。HTTP 健康通过只表示 HTTP 可用，TLS 状态在健康输出中单独显示。任一子进程退出会终止整个容器，由 `restart: unless-stopped` 恢复；正常停止会先排空 Nginx，再结束 Go。

升级前备份 `data/`、`logs/`、`nginx/extra-config/` 和 `nginx/ssl/`，保留原有卷目录。旧版双容器部署升级前停止并移除旧 `nginx` 服务，避免占用 8680/9043：`./prepare-log-storage.sh && docker compose up -d --build --remove-orphans`。网关不修改数据库内容。

部署回归可执行 `node --test test/deployment-nginx.test.mjs`；设置 `TIKU_GATEWAY_TEST_IMAGE` 为待测镜像标签后，还会创建独立临时容器验证代理、TLS 与热更新，不使用本目录的数据或现有容器。
