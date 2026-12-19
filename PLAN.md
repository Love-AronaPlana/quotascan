# QuotaScan 计划与进展

## 里程碑

| 阶段 | 内容 | 状态 |
| --- | --- | --- |
| M0 | 用真实站点验证接口 | 已完成 |
| M1 | 配置、存储、两个适配器、调度器 | 已完成 |
| M2 | 页面和 JSON API | 已完成 |
| M3 | 告警和通知 | 已完成 |
| M4 | 打包、测试、部署文件 | 已完成，Docker 镜像已构建并在容器内实测通过 |

## 相对最初计划的变化

- 技术栈：Go 单二进制 + SQLite + 服务端渲染页面，没有前端构建链。
- 部署：Docker Compose 为首选，端口只绑定 127.0.0.1。
- 通知：通用 Webhook 为主，另外实现了 Telegram、飞书、钉钉、企业微信、Bark、Gotify、邮件。
- 数据模型：以账号为单位，同一站点可挂多个账号。
- 汇率：三种模式（站点提供、自定义、全局默认），看板可切换 CNY 或 USD。
- 凭据：AES-256-GCM 加密存储，页面只显示脱敏提示。

## 实测记录（2026-12-18）

- example.com（New API 旧版分支）：`GET /api/user/self`，余额等于 `quota / quota_per_unit`。
- api.example.com（Sub2API v0.2.29 分支）：`GET /v1/usage`，`remaining` 即钱包余额。
- 同一份二进制在 Windows 和 WSL2（Linux）上运行通过。
- Docker 镜像构建成功（33.5 MB），容器内走完首次初始化、登录、添加两个渠道、抓取余额、手动刷新、设置热改。
- 容器以 uid 10001 非 root 运行，`/data` 可写，重启后账号和加密凭据保留，初始化完成后 `/setup` 关闭。
- 镜像和日志里不含任何凭据。
- 构建不依赖 Docker Hub 的 `docker/dockerfile` 前端镜像，基础镜像可通过环境变量替换。

## 待办

- 无。
