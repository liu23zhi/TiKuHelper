# TiKuHelper

[![持续集成](https://github.com/liu23zhi/TiKuHelper/actions/workflows/ci.yml/badge.svg)](https://github.com/liu23zhi/TiKuHelper/actions/workflows/ci.yml)

内部项目，不接受外部贡献。

## 部署与升级

从 [部署说明](run/README.md) 开始。单容器内运行 Go、Nginx 和 Elasticsearch。修改 [Compose](run/docker-compose.yml) 中的 `SQL_DSN` 即可选择 SQLite、MySQL、MariaDB 或 PostgreSQL。高级环境变量和原字段的对应关系见[配置说明](configs/README.md)。

**旧版升级前先做一致备份并安排脚本链接更换。** 新版服务不再读取 `config.yaml`。首次升级会使旧网页登录失效，暂停旧长短地址和启动链接。已有管理员密码保留。在原库的隔离副本上完成升级和旧设置导入，核对渠道凭据、价格、站点与代理后再切换。更改连接串不会迁移数据。

在仓库根目录运行中文向导，可预检、迁移、校验数据库或导入旧设置。详见[部署说明中的升级流程](run/README.md#升级与迁移)。

```bash
python3 tools/数据库迁移工具.py
```

## 第一次登录

新库使用 `admin` 和初始密码 `123456`。在限制外部访问的环境启动，从宿主机打开 [本机控制台](http://127.0.0.1:8060/)。仍使用初始密码的管理员首次登录后会看到改密提醒，可以暂时跳过。请在对外开放前修改公开的初始密码。

## 本地构建

```powershell
pwsh ./scripts/prepare-web-dist.ps1
go build -o tiku-adapter.exe ./cmd/adapter-service
$env:SQL_DSN = 'sqlite:data/tiku.db'
$env:TIKU_LISTEN_ADDRESS = '127.0.0.1:8060'
.\tiku-adapter.exe
```

Go 编译时通过 `//go:embed all:dist` 嵌入前端。仓库只跟踪 `cmd/adapter-service/dist/.gitkeep`。本地构建或更新前端后，先运行上面的准备脚本，也可以运行 `go generate ./cmd/adapter-service`。缺少这一步时，Go 仍可能编译成功，但访问页面会返回 503 或旧内容。Docker 构建会自动构建并检查前端。

独立 Go 服务默认使用工作目录下的 `tiku.db` 和数据库检索。默认监听 `:8060`，仅供本机使用时请按示例显式绑定回环。容器部署的端口与独立运行不同，详见[网络入口](run/README.md#网络入口)。

## 本地格式检查

Windows 上 `core.autocrlf=true` 可能导致 `gofmt -l` 报告仅有换行差异的文件。以下命令区分实际格式变化和 CRLF 差异。

```powershell
.\scripts\local-gofmt.ps1
.\scripts\local-gofmt.ps1 -Fix
```

第二条命令只修复实际格式问题，并写回 LF。
