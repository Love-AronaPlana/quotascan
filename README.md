# QuotaScan

定时扫描 New API 和 Sub2API 站点的**账户剩余额度**，统一换算成人民币，记录历史，并在余额不足时发通知。

口径是整个账户的钱包余额，不是单个 API Key 的配额。

## 功能

- **两类上游**：New API（新版 `nap_` 访问令牌和旧版系统访问令牌都支持）、Sub2API（普通 API Key，必要时可用面板账号密码兜底）
- **多账号**：同一个站点可以添加多个账号
- **汇率换算**：每个账号可选「站点提供的汇率」「自定义汇率」「全局默认汇率」，看板可切换人民币或美元显示
- **看板**：汇总卡片、账号卡片、余额趋势图、最近记录。界面是 React 应用，桌面有侧栏，手机有底部标签栏，支持浅色、深色和跟随系统
- **告警**：余额低于阈值、按近 24 小时消耗速度估算的剩余可用时长低于任意一档阈值（可配置多个，如 72/24/6 小时）、连续抓取失败、凭据失效；恢复时也会通知。恢复判定带余量（默认 10%，即 6 小时阈值要回到 6.6 小时以上）并要求连续两次采集确认，阈值附近来回抖动不会反复发消息。抓取失败或本轮拿不到可判定的余额时，余额/时长类告警保持原状态，不会误报「已恢复」。
- **实时状态**：独立的状态页汇总账户总余额和当前告警，每 10 秒自动刷新；页面和 JSON 接口都要求登录
- **通知**：默认通用 Webhook（JSON，带 HMAC-SHA256 签名），另有 Telegram、飞书、钉钉、企业微信、Bark、Gotify、邮件、WxPusher
- **鉴权**：所有页面和接口都要登录；写操作带 CSRF 校验；登录失败按来源地址限流并有全局上限
- **凭据保护**：凭据用 AES-256-GCM 加密存储，页面和接口只返回脱敏提示（如 `sk-…7b21`）
- **热改**：轮询间隔、汇率、阈值、通知渠道等都在页面上改，保存即生效

## 快速开始

### Docker（推荐）

```bash
docker compose up -d --build
docker compose logs -f quotascan
```

首次运行会生成主密钥，并在日志里打印一次性初始化令牌。打开 <http://127.0.0.1:8080/setup>，填入令牌创建管理员。

也可以设置 `QUOTASCAN_ADMIN_PASSWORD`，这样首次启动直接创建管理员，不需要令牌。

端口被占用时改宿主机端口：

```bash
QUOTASCAN_PORT=18080 docker compose up -d
```

网络访问不了 Docker Hub 时，把基础镜像换成镜像源或本机已有的镜像：

```bash
QUOTASCAN_GO_IMAGE=golang:1.26.12-alpine \
QUOTASCAN_RUNTIME_IMAGE=alpine:3.23 \
docker compose up -d --build
```

镜像构建有三个阶段：先在 `node:24-alpine` 里构建前端，再在 `golang:1.26.12-alpine` 里编译并嵌入，最后放进 `alpine:3.23`。Go 1.26.12 已包含当前扫描发现的标准库安全修复。前端产物在镜像里重新构建，不依赖仓库里那份，所以仓库里的 `internal/server/web/dist` 过期也不会进镜像。

`npm ci` 拉不到包时换 npm 源：

```bash
QUOTASCAN_NPM_REGISTRY=https://registry.npmmirror.com docker compose up -d --build
```

### 直接运行

```bash
go run ./cmd/quotascan
```

默认监听 `127.0.0.1:8080`，数据在 `./data`。前端产物已经提交在仓库里，直接运行不需要 Node。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `QUOTASCAN_ADDR` | `127.0.0.1:8080` | 监听地址。容器里用 `0.0.0.0:8080` |
| `QUOTASCAN_DATA_DIR` | `./data` | 数据库和主密钥的存放目录 |
| `QUOTASCAN_MASTER_KEY` | 空 | 加密凭据的主密钥，32 字节，base64 或 hex。不填则首次启动生成到 `master.key` |
| `QUOTASCAN_ADMIN_USERNAME` | `admin` | 首次启动创建的管理员用户名 |
| `QUOTASCAN_ADMIN_PASSWORD` | 空 | 首次启动创建的管理员密码，至少 8 位 |
| `QUOTASCAN_SETUP_TOKEN` | 空 | 允许从远程地址执行首次初始化的令牌。不填则只在首次运行时临时生成一个 |
| `QUOTASCAN_TRUST_PROXY` | `false` | 是否读取 `X-Forwarded-For` 和 `X-Forwarded-Proto`。只有配合 `QUOTASCAN_TRUSTED_PROXIES` 才生效 |
| `QUOTASCAN_TRUSTED_PROXIES` | 空 | 可信反向代理的地址或网段，逗号或空格分隔，例如 `172.18.0.0/16,127.0.0.1`。不在名单里的来源，其转发头一律不采信 |
| `QUOTASCAN_ALLOW_PRIVATE_UPSTREAM` | `false` | 允许抓取指向本机或内网的地址。默认拒绝，避免看板被用来读取内网服务 |
| `QUOTASCAN_COOKIE_SECURE` | `auto` | Cookie 的 Secure 标记：`auto`、`true`、`false` |
| `QUOTASCAN_PUBLIC_URL` | 空 | 通知里附带的看板地址 |
| `QUOTASCAN_USER_AGENT` | 浏览器 UA | 抓取上游时使用的 User-Agent |
| `QUOTASCAN_DEBUG` | `false` | 详细日志 |

其余配置（轮询间隔、汇率、阈值、保留天数、通知渠道）都在页面的「设置」里。

构建镜像时还有四个变量，只影响构建：`QUOTASCAN_GO_IMAGE`、`QUOTASCAN_RUNTIME_IMAGE`、`QUOTASCAN_NODE_IMAGE` 换基础镜像，`QUOTASCAN_NPM_REGISTRY` 换 npm 源。

当前推荐 `QUOTASCAN_GO_IMAGE=golang:1.26.12-alpine`、`QUOTASCAN_RUNTIME_IMAGE=alpine:3.23`。本机用更早的 Go 工具链直接编译时，二进制会继承该工具链的标准库，请同步升级本机 Go。

## 账号凭据怎么拿

### New API

- **新版**：账户与安全（`/security`）→ 访问令牌 → 创建访问令牌，勾选 `profile:read`。令牌以 `nap_` 开头，只显示一次。
- **旧版**：个人资料 → 访问令牌 → 重新生成。重新生成会立即使旧令牌失效，同样只显示一次。
- 站点地址填面板地址，例如 `https://example.com`。
- 鉴权方式一般用「自动」，旧版站点如果拒绝 Bearer，会自动改用裸令牌重试。

### Sub2API

- 用一把普通的 API Key（`sk-` 开头），不需要登录面板。站点地址可以填到 `/v1`。
- 建议单独建一把不设额度、不设限速的 Key：Key 自带额度或限速时，接口返回的是这把 Key 的配额而不是账户余额。
- 如果必须用带额度的 Key，可以同时填写面板邮箱和密码作为兜底。面板账号开启两步验证时无法自动登录。

## Webhook 报文

QuotaScan 向渠道地址发送 `POST`，`Content-Type: application/json`：

```json
{
  "title": "余额不足",
  "body": "余额 $12.34（约 ¥88.85）低于阈值 $20.00",
  "severity": "critical",
  "rule": "low_balance",
  "account": "example",
  "site": "example.com",
  "at": 1797567992,
  "values": [{ "label": "剩余额度", "value": "$12.34" }],
  "link": "https://quota.example.com"
}
```

`severity` 为 `info`、`warning` 或 `critical`。`rule` 为 `low_balance`、`burn_hours_<小时>`（每个阈值一条，如 `burn_hours_6`）、`fetch_fail`、`auth_fail` 或 `test`。

填写签名密钥后，请求会带上：

- `X-QuotaScan-Timestamp`：上面的 `at`
- `X-QuotaScan-Signature`：`sha256=` 加 HMAC-SHA256 的 base64，签名内容是 `时间戳.请求体原文`

校验示例（Python）：

```python
import base64, hashlib, hmac

def verify(secret: str, timestamp: str, body: bytes, signature: str) -> bool:
    mac = hmac.new(secret.encode(), timestamp.encode() + b"." + body, hashlib.sha256).digest()
    return hmac.compare_digest("sha256=" + base64.b64encode(mac).decode(), signature)
```

## WxPusher 接入

WxPusher 是把通知推到微信和桌面的服务，基础推送免费。它有两种凭据，用途不同，不能互换。

| 凭据 | 收件人 | 适合 |
| --- | --- | --- |
| `SPT_` 开头 | 只有令牌本人 | 只给自己发提醒 |
| `AT_` 开头（AppToken） | 已订阅该应用的 UID 或 Topic | 给多人或多主题推送 |

### 只给自己发，用 SPT

1. 在 WxPusher App 的「我的 → SPT」复制令牌，或打开 <https://wxpusher.zjiecode.com/api/qrcode/RwjGLMOPTYp35zSYQr0HxbCPrV9eU0wKVBXU1D5VVtya0cQXEJWPjqBdW3gKLifS.jpg> 扫码获取。
2. QuotaScan「设置 → 通知渠道 → 添加渠道」，类型选 **WxPusher**。
3. 凭据填 `SPT_…`，收件人留空，保存后点「测试」。

这是最省事的接法，不需要创建应用。

### 给多人或主题推送，用 AppToken

1. 打开 <https://wxpusher.zjiecode.com/admin/>，用微信扫码登录，首次登录会自动注册。
2. 「应用管理 → 应用信息」里填应用名称、推送内容说明，保存后可以看到应用二维码。
3. 「应用管理 → 关注订阅」拿到订阅链接或二维码，让收件人扫码关注。
4. 「应用管理 → 用户管理」核对已关注用户的 `UID_…`。
5. 如果要群发，先在「主题管理」建主题，拿到数字 Topic ID，让用户订阅这个主题。
6. 「应用管理 → appToken」拿 `AT_…`。页面只提供重置按钮，重置后旧令牌立即失效。
7. QuotaScan 里类型选 **WxPusher**，凭据填 `AT_…`，收件人填 UID 或 Topic ID，多个用逗号分隔。

收件人支持混填，例如 `UID_abc, UID_def, 42`。以 `UID_` 开头的按用户发送，纯数字按 Topic 发送。

### 字段对应关系

| QuotaScan 字段 | 填什么 |
| --- | --- |
| API 地址 | 留空用官方地址，自建镜像或测试服务器时才填 |
| 凭据 | `SPT_…` 或 `AT_…`，加密存储，页面只显示脱敏值 |
| 收件人 | SPT 模式可留空，AppToken 模式填 UID 或 Topic ID |
| 最低级别 | 低于这个级别的告警不发送 |

推送正文用 WxPusher 的 HTML 富文本卡片，显示告警级别、账号、站点、余额和时间。填写 `QUOTASCAN_PUBLIC_URL` 后，卡片里还有「打开控制台」按钮，点开进入首页，仍会要求先登录。所有账号名、站点名和上游返回的说明都会先转义，再放进卡片。长度超过限制会自动截断。

QuotaScan 会检查返回里的业务码，只有 `1000` 算成功，HTTP 200 但带错误码会记为发送失败并显示原因。

已知限制

- 单次请求最多 10 个 SPT、2000 个 UID、5 个 Topic。
- 发送接口默认限流约每 10 秒 20 次。
- 消息里的链接会作为点击跳转地址，可以填 `QUOTASCAN_PUBLIC_URL`，让手机通知点开直接进看板。用手机访问时这个地址必须是手机能打开的公网地址或隧道地址；只填 `127.0.0.1` 时，手机无法访问通知里的按钮。

### 实时状态页

登录后打开 `/status`。页面会显示账户总余额、钱包账号数量、正常/异常账号和当前告警，每 10 秒拉取一次 `/api/status`。账号列表只显示当前已启用的账号，页面数据里没有 API Key、面板密码或完整的上游地址。

`/status` 和 `/api/status` 都受登录会话保护。匿名打开页面会跳转到 `/login`，匿名调用 JSON 接口返回 `401`。这是会话鉴权，不提供绕过登录的公开状态链接，所以转发通知不会泄露余额。

## 数据与安全

- 账号凭据、通知渠道的地址和密钥都用 AES-256-GCM 加密后存进 SQLite，主密钥来自环境变量或 `master.key`。主密钥丢失后已保存的凭据无法解密。
- 会话用 HttpOnly Cookie，数据库里只存令牌哈希；写操作要求 `X-CSRF-Token`。HTTPS 下 cookie 带 `__Host-` 前缀，兄弟子域无法覆盖。
- 所有看板和 JSON API 都要求有效登录会话。创建、修改、删除、刷新、测试通知、改密码、清理数据等写操作另需 CSRF 校验；匿名请求无法读取状态，也无法执行操作。
- 会话空闲 7 天过期，最长 30 天后必须重新登录；同一账号最多保留 5 个会话。
- 登录失败按来源地址限流（默认 5 次 / 15 分钟），另有全局上限。攻击者一旦开始轮换地址，每个地址每轮只剩一次机会。
- 转发头（`X-Forwarded-For`、`X-Forwarded-Proto`）只在请求来自 `QUOTASCAN_TRUSTED_PROXIES` 名单内的代理时才采信。只打开 `QUOTASCAN_TRUST_PROXY` 而不配名单，转发头一律忽略。
- 抓取和通知都拒绝连接本机、内网和云元数据地址，域名解析后还会再校验一次；默认也拒绝跳转到其他主机。
- 上游响应里回显的令牌或密码会先被抹掉再入库，页面、接口和日志都不会出现凭据。
- 出站连接一律直连，不读取 `HTTP_PROXY` / `HTTPS_PROXY`。需要经代理出网的环境目前无法使用抓取和通知。
- 建议只在本机或内网访问。要暴露到公网时，在前面放反向代理并启用 HTTPS，同时把 `QUOTASCAN_TRUST_PROXY`、`QUOTASCAN_TRUSTED_PROXIES` 和 `QUOTASCAN_COOKIE_SECURE` 配好。
- 备份需要同时备份数据库和主密钥。

## 目录结构

```
cmd/quotascan        入口
internal/provider    New API 和 Sub2API 的适配器
internal/collector   调度、汇率换算、告警判定、通知分发
internal/store       SQLite 存储
internal/server      页面、JSON API、鉴权
internal/notify      通知渠道
internal/auth        密码哈希、会话令牌、登录限流
internal/secretbox   凭据加密与脱敏
internal/netguard    出站连接的地址校验，拦截本机与内网地址
web/                 前端源码（React + Vite + Tailwind），构建产物在 internal/server/web/dist
```

## 测试

```bash
go test ./...
```

## 改前端

看板是 React 应用，源码在 `web/`，构建产物被 Go embed 进二进制，所以改完必须重新构建：

```bash
cd web
npm install
npm run build      # 产物写到 internal/server/web/dist
cd ..
go build ./cmd/quotascan
```

`internal/server/web/dist` 需要提交到仓库，否则 `go build` 会因为缺少 embed 目录而失败。提交前记得重新构建，否则仓库里的产物和源码不一致。

本地调试用 `npm run dev`：

1. 在另一个终端起后端：`QUOTASCAN_ADDR=127.0.0.1:18082 go run ./cmd/quotascan`
2. 打开 <http://localhost:5173>，先登录一次

开发服务器自己渲染三个已登录页面的外壳，源码改动即时生效；`/api`、`/login`、`/setup`、`/logout`、`/healthz` 代理到 18082。登录页和初始化页用的是上一次 `npm run build` 的样式表，所以改了样式表要先 build 一次。

## 已知限制

- Sub2API 的 Key 带额度或限速时，`/v1/usage` 不返回账户余额，需要换一把不设限制的 Key 或配置面板登录。
- 旧版 New API 的系统访问令牌是账号全权限，站点升级到新版后会在 30 天后退役，需要重新配置。
- 两边上游都没有接口版本承诺。返回结构不认识时按失败处理并保留上一次成功值，不会记成 0。
