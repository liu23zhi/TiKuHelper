# Agent 协作约定

## 硬规则：内置默认用户协议

- 无论如何修改内置默认用户协议，网站、浏览器扩展、Windows 多浏览器和 Windows 考试模式的默认版本号一律固定为 `v1.0`。正文、模板、首次初始化、管理界面和接口返回必须一致。修订日期、修订序号和变更记录只写在源码注释中，不得写入面向用户的版本号、标题、摘要或正文。
- 修改正文后同步更新对应客户端和服务端的正文摘要校验及回归测试。签收按用途、发布记录和确切正文核验，不能仅凭同为 `v1.0` 继承新增权限。
- 内置模板修改不覆盖已发布正文、管理员草稿或历史签收，不自动代签。管理员自定义协议、历史兼容标识和图片传输协议的版本独立处理。

## 关联仓库

三个仓库在同一父目录下，分别管理代码与文档：

| 仓库 | 相对位置 | 职责 |
| --- | --- | --- |
| TiKuHelper | `.` | 题库服务端、管理界面与接口 |
| ChaoXing-Plus | `../ChaoXing-Plus/` | 调用题库服务的扩展与客户端 |
| TikuDoc | `../TikuDoc/` | 两个代码仓库的统一文档 |

涉及接口或跨端行为时，同时检查关联仓库的实现与兼容性；三个仓库各自维护 Git 状态和提交。

## 文档统一存放

- 设计、规格、实施计划、排查记录、验证报告、任务清单和跨轮次记录统一写入 `../TikuDoc/`，不要在本仓库新建这些文档或恢复 `docs/`、`tasks/` 文档目录。
- TikuDoc 中的项目目录按当前仓库名 `TiKuHelper/` 维护。原 `docs/<文件>` 对应 `../TikuDoc/TiKuHelper/docs/<文件>`；原 `tasks/<文件>` 对应 `../TikuDoc/TiKuHelper/tasks/<文件>`。
- 当前开发清单入口为 `../TikuDoc/TiKuHelper/TASKLIST.md`；文档维护规则见 `../TikuDoc/README.md`。
- 技能默认要求生成 `docs/superpowers/specs/` 或 `docs/superpowers/plans/` 时，分别写入 `../TikuDoc/TiKuHelper/docs/superpowers/specs/` 与 `../TikuDoc/TiKuHelper/docs/superpowers/plans/`，并在 TikuDoc 仓库提交。
- 本项目为内部项目，根目录与各子目录的 `README.md` 必须保持极简（仅保留简短目录标识与指向 `../TikuDoc/` 的指针，不写操作手册、部署长文、构建细则或内部测试说明）；所有说明与文档统一写入 `../TikuDoc/`。

## 路径与协作

- 仓库说明和新增文档中的本地路径一律使用相对路径，不写绑定个人机器的绝对路径。
- 引用实现时标明仓库、仓库内路径和函数或组件名；跨仓库文件链接使用兄弟仓库的相对路径。
- 修改前检查相关仓库的工作区，保留已有改动；完成后分别验证并创建中文本地提交。未经用户要求，不推送、不重写历史。

## Git 同步方式

- **非必要不要 rebase，尽量 merge。** 拉取上游更新用 `git merge origin/main`（或 `git pull --no-rebase`），不要默认 `git rebase origin/main`；需要合并本地提交与上游时，产生一个 merge commit 是可接受的。
- 为什么：rebase 会改写本地提交的 SHA。实测代价（2026-12-01，TiKuHelper）：5 个已完成的提交 rebase 后 SHA 全部改变（`d161a9b→143c9b1c`、`f68fd97→36ef17f6`、`2aba9ef→da27c8da`、`13512c3→a0347a66`、`c5743f5→32f0b7ab`），而 TikuDoc 文档里已经写死了这些 SHA，于是引用瞬间全部指向远端不可达的对象（`git branch -r --contains <旧SHA>` 为空）。merge 不改写既有 SHA，文档引用与外部引用都保持有效。
- 例外：用户明确要求线性历史，或分支尚未推送且只是自己刚提交的少量整理；即使如此也先确认。
- 配套：文档引用提交时优先写**提交标题**（`git log --oneline --grep='<标题>'` 稳定可查），SHA 只作为当时快照并注明。
