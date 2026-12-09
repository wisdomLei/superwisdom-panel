---
name: superwisdom-deploy
description: 将自研 Windows 服务或 Linux systemd 项目接入并部署到用户的 SuperWisdom 内网服务器（.20 / panel.example.com）。当用户用中文说“把项目部署到服务器/20/SuperWisdom/SWP/服务台/内网服务器”，或项目涉及 superwisdom.deploy.json、swpctl、SuperWisdom panel 时使用；明确的云平台、静态站点、Docker 和第三方 GitHub 项目部署不适用。
metadata:
  short-description: 准备并部署项目到 SuperWisdom 内网服务器
---

# SuperWisdom 项目部署

把可自建为 Windows 服务或 Linux systemd 服务的项目接入 SuperWisdom panel。服务器是 `.20`，
地址是 `https://panel.example.com`。先完成项目准备和本地验证，再询问用户是否上传；
SuperWisdom 面板中的部署批准始终由管理员手动完成。

> 本仓库副本使用示例地址；安装到实际环境时，把 `panel.example.com` 替换为你的
> SuperWisdom 入口域名，并确保发布包声明的 ingress 主机位于同一域名下。

## 适用范围

适用于：

- 用户自己的项目，能在开发机构建为 Windows 可执行程序并由 WinSW 作为服务运行，或构建为
  Linux 可执行程序并由 systemd 作为服务运行。Linux 目标必须使用发布契约 v2。
- 用户要“部署到服务器”“部署到 20”“部署到 SuperWisdom/SWP”“发布到服务台”或
  “放到内网服务器”。
- 项目需要 `superwisdom.deploy.json`、`swpctl`、健康检查、升级备份或 SuperWisdom ingress。

不适用于静态站点、Docker、第三方 GitHub 项目、SuperWisdom 自身更新、云平台部署、自建
nginx 配置，以及自动修改 DNS 或证书。明确属于这些场景时不要套用 SuperWisdom 部署流程。
SuperWisdom 自己管理的入口站点由部署流程写入并重载，不属于自建 nginx 配置。

用户项目语境中没有额外说明的“服务器”默认指 SuperWisdom 的 `.20`。如果上下文明确提到
其他云平台或外部服务器，则按原目标处理。

## 1. 读取有效契约

不要凭记忆复制字段。先读取当前版本和线上契约。Windows 目标可继续使用 v1；Linux 目标或
同时声明两个平台的发布包必须使用 v2：

```powershell
# 通用：确认线上契约版本
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v1/version
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v2/version

# Windows 目标（v1）
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v1/README.md
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v1/superwisdom.deploy.schema.json
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v1/superwisdom.deploy.template.json

# Linux 目标（v2）
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v2/README.md
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v2/superwisdom.deploy.schema.json
curl.exe --ssl-no-revoke -sS https://panel.example.com/contract/v2/superwisdom.deploy.template.json
```

- 新项目优先使用 `superwisdom-deploy/v2`；现有 Windows 项目可保留
  `superwisdom-deploy/v1`。Linux 目标只接受 v2。
- 内网证书没有 CRL 时使用 `--ssl-no-revoke`；它仍校验证书链和主机名。不要使用
  `curl -k`。证书链错误应先修复开发机信任，或让 `swpctl` 使用明确提供的
  `-ca` 文件。
- SuperWisdom 暂时不可达时，可以依据
  [references/superwisdom-deploy-v1.md](references/superwisdom-deploy-v1.md) 准备项目，但必须
  在恢复连接并重新校验后才能上传。
- 契约主版本变化或现有 `swpctl` 不接受当前 Schema 时停止，不猜测兼容行为。

## 2. 找到部署工具

按以下顺序定位 `swpctl`：

1. `SWPCTL_EXE` 指向的文件。
2. `Get-Command swpctl`。
3. `C:\Users\<user>\.superwisdom\bin\swpctl.exe`。
4. 当前 SuperWisdom panel 仓库中的 `bin\swpctl.exe`。

执行 `swpctl version`。找不到工具、版本明显过旧或命令无法启动时，明确告诉用户
需要从 SuperWisdom panel 仓库重新安装，不要临时实现另一套上传逻辑。

## 3. 检查项目

先读取项目结构和已有配置，不要覆盖用户正在维护的 `superwisdom.deploy.json`。

确认并落实以下约定：

- 稳定的小写 `id`，只使用字母、数字和连字符；已有服务沿用原 ID。
- 应用程序只监听回环地址；Windows 服务和 WinSW 配置、或 Linux systemd unit，都由
  SuperWisdom 部署流程生成，不需要用户手工创建。
- 提供无需认证、快速返回 HTTP 2xx 的 loopback 健康接口，例如
  `http://127.0.0.1:<port>/healthz`。缺少时做最小实现，不引入无关框架。
- 需要跨升级保留的数据放在声明的相对数据目录中；程序目录只能放可替换产物。
- 配置和秘密放在持久配置文件中，通过环境变量引用文件路径。不要把密码、令牌、
  私钥或数据库凭据写入 `service.environment`。
- 项目应把 UTF-8 文本日志写入 `SWP_LOG_DIR`；SuperWisdom 自动部署会声明
  `management.logs.directory = "logs"` 并把该变量注入为安装根下的 `logs\`。
  不要把密码、令牌、私钥或用户敏感数据写进日志。
- 默认使用 `https://<id>.panel.example.com`；ingress 上游使用
  `127.0.0.1:<port>`。健康检查通过后 SuperWisdom 会写入自己的 nginx 站点、执行
  `nginx -t` 并 reload；不要手工编辑该站点文件。
- 端口、版本、入口和构建命令必须从项目推导或询问用户，不要凭空编造。

## 4. 生成部署描述

以线上模板为准，增量创建 `superwisdom.deploy.json`：

- `build` 只在开发机执行；参数必须能在项目根目录或声明的相对工作目录中运行。
- `package.include` 只包含构建产物和必要运行时文件，不包含源码、测试缓存、
  `.env`、令牌、私钥或发布包本身。
- Windows 目标使用唯一且未受保护的 `SuperWisdom.*` 名称：v2 写在
  `service.windows.name`，v1 写在 `service.name`；默认由 ID 转为
  `SuperWisdom.<PascalCase(id)>`。
- Linux 目标使用 `service.linux.unit`，命名规则是
  `superwisdom-<id>.service`（必须匹配 `^superwisdom-[a-z0-9][a-z0-9._-]{0,63}\.service$`）。
  同一份 v2 描述可以同时声明 `service.windows` 和 `service.linux`。
- `service.entrypoint`、`workingDirectory`、`data.directories` 和 ingress 地址
  必须是包内相对路径或 `127.0.0.1` 上游，不使用绝对路径和 `..`。
- 有价值的数据项目使用 `backup.mode = "copy"`；首次部署默认保留 2 份，除非用户
  明确选择其他策略。
- 首次发布使用 `1.0.0`。更新已有配置时不静默改版本；用户要求上传但目标版本不清楚
  时，先询问目标版本。

字段和边界详见 [references/superwisdom-deploy-v1.md](references/superwisdom-deploy-v1.md)。

### Linux 目标

用户明确要部署到 Linux 主机，或发布描述声明了 `service.linux.unit` 时：

- 使用 `superwisdom-deploy/v2`，不要用 v1 的 `service.name` 代替 `service.linux.unit`。
- 在开发机为 Linux 构建，例如 `GOOS=linux GOARCH=amd64 go build -trimpath -o dist/<name> ./cmd/<name>`；
  入口文件没有 `.exe` 后缀，`service.entrypoint` 指向包内的 Linux 可执行文件。
- 不要把 zip 的权限位当作可执行保证。Linux 部署在解包后由面板对
  `service.entrypoint` 执行 `chmod 0755`；项目不需要、也不应要求用户手工 chmod。
- unit 由面板写入 `/etc/systemd/system/<service.linux.unit>`，执行
  `systemctl daemon-reload`，首次安装时 `systemctl enable`，随后由部署流程
  `systemctl start`。unit 使用 `Restart=on-failure`、`RestartSec=2`，停止超时取
  `max(5, service.startTimeoutSeconds)`。
- 服务器路径约定：清单 `/etc/superwisdom/services.d/<id>.json`，部署根
  `/opt/superwisdom/apps/<id>`，服务状态和日志由 systemd journal 或声明的 `logs/` 提供。
- 服务以 `-service-user` 指定的账号运行（安装脚本默认 `superwisdom`）；数据目录和
  配置文件必须允许该账号读写，秘密放在持久配置文件中，通过环境变量引用路径。
- `swpctl deploy -dry-run` 仍要在开发机通过；跨平台构建失败时修正项目构建命令，
  不要放宽契约或跳过校验。

Windows 流程保持不变：WinSW 服务、`SuperWisdom.*` 名称和已有的 v1/v2 发布描述继续
按上面的通用规则处理。

## 5. 本地验证

先运行项目已有的测试和格式检查，再执行：

```powershell
swpctl deploy -project "<项目绝对路径>" -dry-run
```

必须确认：

- 构建成功，入口文件位于打包结果中。
- 包中不含秘密、源码缓存和不需要的文件。
- 上传用 `release.json` 已删除 `build` 命令。
- ID、版本、服务名、健康地址、持久目录、备份和 ingress 与项目一致。
- 项目日志目录已按 `SWP_LOG_DIR` 写入，日志内容不包含秘密。

验证失败时修复项目或描述并重新执行。不要通过放宽 Schema、关闭 TLS 校验或修改 SuperWisdom
服务端来让 dry-run 通过。

## 6. 上传确认

dry-run 成功后，向用户汇总以下内容并明确询问是否上传：

- 项目 ID、目标版本和服务名；
- 入口、端口、健康检查和数据目录；
- 备份策略、ingress 与是否为首次安装。

获得明确同意后才执行上传。令牌约定位于：

```text
C:\Users\<user>\.superwisdom\<id>.token
```

- 只用 `Test-Path` 检查文件，不读取或输出内容。
- 不要把令牌粘贴到对话、命令参数、日志或仓库中。
- 文件不存在时，让用户在 SuperWisdom 面板创建仅限该 ID 的部署令牌并保存到该路径。
- 上传命令使用 `-server https://panel.example.com -token-file <路径>`。

```powershell
swpctl deploy -project "<项目绝对路径>" `
  -server https://panel.example.com `
  -token-file "C:\Users\<user>\.superwisdom\<id>.token"
```

上传成功只代表已进入待部署队列，不代表服务已经更新。返回 deployment job ID，并提示
用户登录 `https://panel.example.com` 手动核对和批准。不要使用管理员密码、浏览器会话或
API 代替批准。

需要查询任务时可执行：

```powershell
swpctl deployment -server https://panel.example.com `
  -token-file "C:\Users\<user>\.superwisdom\<id>.token" `
  -service "<id>" -job "<jobId>"
```

## 安全边界

- 不上传未经用户确认的包，不自动批准部署。
- 不启停、卸载或迁移未授权服务，不修改相册数据和审计记录。
- 不修改 DNS、证书、防火墙或 nginx 主配置；入口站点由 SuperWisdom 部署流程写入并重载。
- 日志查看是管理员只读功能；不要尝试下载、删除、搜索日志或绕过声明的相对日志目录。
- 不执行发布包中的构建命令之外的任意脚本；构建命令只在开发机运行。
- 不绕过网络、路径、服务名、包大小、哈希或 TLS 校验。
