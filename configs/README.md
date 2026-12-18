# 运行配置

[配置解析器](../internal/registry/config.go)从环境变量读取进程参数。部署时编辑 [Compose](../run/docker-compose.yml) 中 `tikuhelper.environment`，重建容器生效。独立运行时在启动进程前设置变量。服务不读取 YAML 配置或代理名单文件。

## 数据库连接

`SQL_DSN` 替代原来的 `mysql` 与 `database.path`。以下示例使用占位凭据。

| 数据库 | `SQL_DSN` 示例 |
| --- | --- |
| SQLite | `sqlite:data/tiku.db` |
| MySQL / MariaDB | `tiku:CHANGE_ME@tcp(mysql.example.com:3306)/tiku` |
| MySQL / MariaDB 本地套接字 | `tiku:CHANGE_ME@unix(/run/mysqld/mysqld.sock)/tiku` |
| PostgreSQL | `postgresql://tiku:CHANGE_ME@pg.example.com:5432/tiku?sslmode=verify-full` |

- SQLite 相对路径从进程工作目录解析。留空时容器使用 `/app/data/tiku.db`，独立 Go 使用工作目录的 `tiku.db`。已有 `file:` URI 仍可用。内存库只用于测试。
- 外部数据库请预先建库并授权，套接字或私有 CA 须挂入容器。PostgreSQL 也支持 `postgres://`，用户名和密码按 URI 规则编码。Compose 中字面美元符号写成 `$$`。不要提交真实连接串。
- 非空连接串无效或连接失败时启动报错。SQLite 路径写错可能创建新空库，切换前务必核对实际文件位置。数据搬迁见[升级与迁移](../run/README.md#升级与迁移)。

## 可选环境变量

| 原配置或用途 | 环境变量 | 默认行为 |
| --- | --- | --- |
| 运行模式 | `TIKU_APP_MODE` | 留空为 `production`，也可用 `development` |
| 独立 Go 监听地址 | `TIKU_LISTEN_ADDRESS` | `:8060`，例如设为 `127.0.0.1:8060`。容器内部回源地址由网关管理 |
| `database.mysqlPool.maxOpenConns` | `TIKU_DB_MAX_OPEN` | 32 |
| `database.mysqlPool.maxIdleConns` | `TIKU_DB_MAX_IDLE` | 8，至多等于最大连接数 |
| `database.mysqlPool.connMaxLifetimeSeconds` | `TIKU_DB_LIFETIME_SECONDS` | 1800 秒 |
| `database.mysqlPool.connMaxIdleTimeSeconds` | `TIKU_DB_IDLE_SECONDS` | 300 秒 |
| `oss.endpoint` | `TIKU_OSS_ENDPOINT` | 留空 |
| `oss.accessKeyID` | `TIKU_OSS_ACCESS_KEY_ID` | 留空 |
| `oss.accessKeySecret` | `TIKU_OSS_ACCESS_KEY_SECRET` | 留空 |
| `oss.bucketName` | `TIKU_OSS_BUCKET_NAME` | 留空 |
| `sqpProxy.enabled` | `TIKU_SQP_ENABLED` | 智能导入代理默认开启，填 `false` 关闭 |
| `sqpProxy.timeoutSeconds` | `TIKU_SQP_TIMEOUT_SECONDS` | 60 秒 |
| `sqpProxy.maxConcurrent` | `TIKU_SQP_MAX_CONCURRENT` | 4 个并发请求 |

池大小、超时和并发数填写正整数。SQLite 保持单连接。OSS 仅在四项都填写后初始化。业务时区使用 `Asia/Shanghai`。

## 后台管理

「系统设置」维护保留站点 Host、可信代理 IP、无答案收录开关及 JWT 密钥更换，另可查看搜索索引状态。「默认账号配置」管理自定义渠道、默认凭据、直接答题与 AI 搜索的独立开关、价格及 AI 每题调用上限。

旧配置只在明确执行[数据库迁移工具](../tools/数据库迁移工具.py)的「导入旧设置」时读取。旧密钥、管理员密码和全局 IP 限流不导入。已保存的签名密钥随业务库备份，禁止手动删除或改值。
