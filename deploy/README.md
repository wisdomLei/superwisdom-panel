# SuperWisdom panel 部署说明

目标主机是 `192.0.2.10`（示例地址），入口域名示例为 `panel.example.com`。路由设备只负责
DNS 和路由，本文不修改它；部署时把示例值替换为你的环境。

固定目录：

```text
C:\ProgramData\SuperWisdom\
  console\superwisdom-panel.exe
  console\superwisdom-panel-service.exe
  console\superwisdom-panel-service.xml
  secrets\admin-password.txt
  services.d\<id>.json
  audit\actions.jsonl
  state\deploy.d\
  state\retired-delete.d\
  state\uninstall.d\
  retired.d\

D:\SuperWisdomApps\<id>\
  app\
  releases\
  data\
  config\
  logs\
  service\
  backups\
```

## 1. 前置检查

确认以下地址都解析到 `192.0.2.10`：

- `panel.example.com`
- `*.panel.example.com`（证书还需要单独包含根域名）

```powershell
Resolve-DnsName panel.example.com
Resolve-DnsName sample.panel.example.com
Get-NetTCPConnection -LocalPort 32684 -ErrorAction SilentlyContinue
```

nginx 由 `SuperWisdom.Nginx` 单实例管理，监听 `80`、`443` 和 `32683`。SuperWisdom 控制台
只监听 `127.0.0.1:32684`，由 nginx 代理，不直接暴露到局域网。

## 2. 目录、密码和 ACL

以管理员身份打开 PowerShell：

```powershell
$root = "C:\ProgramData\SuperWisdom"
New-Item -ItemType Directory -Force `
  "$root\console", "$root\secrets", "$root\services.d", "$root\audit", `
  "$root\state\deploy.d", "$root\state\uninstall.d", "$root\state\retired-delete.d", `
  "$root\retired.d" | Out-Null

$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
$bytes = New-Object byte[] 32
$rng.GetBytes($bytes)
$password = [Convert]::ToBase64String($bytes)
$password | Set-Content -LiteralPath "$root\secrets\admin-password.txt" -Encoding ascii -NoNewline
Write-Host "SuperWisdom 管理员密码（只显示这一次）：$password"

icacls $root /inheritance:r | Out-Null
icacls $root /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" "Users:(OI)(CI)RX" | Out-Null
foreach ($private in @("$root\secrets", "$root\state", "$root\retired.d")) {
  icacls $private /inheritance:r | Out-Null
  icacls $private /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null
}
```

登录用户名是 `admin`，密码读取自
`C:\ProgramData\SuperWisdom\secrets\admin-password.txt`。程序没有默认密码；密码文件
不可读时控制功能会拒绝启动。

中文系统的组名可能不同，核心要求不变：密码、部署状态、卸载状态和隔离区只允许
`SYSTEM` 和管理员访问。

## 3. 构建和安装控制台

在开发机执行：

```powershell
go test ./...
go vet ./...
go build -trimpath -o bin\superwisdom-panel.exe .\cmd\superwisdom-panel
go build -trimpath -o bin\swpctl.exe .\cmd\swpctl
```

复制 `superwisdom-panel.exe` 和 `swpctl.exe` 到 `C:\ProgramData\SuperWisdom\console\`。
Windows 不能覆盖正在运行的程序，替换前先停止 `SuperWisdom.Panel`。

复制 [`winsw/superwisdom-panel.xml.example`](winsw/superwisdom-panel.xml.example) 为
`C:\ProgramData\SuperWisdom\console\superwisdom-panel-service.xml`，确认 XML 中的路径后：

```powershell
cd C:\ProgramData\SuperWisdom\console
.\superwisdom-panel-service.exe install
.\superwisdom-panel-service.exe start
Get-Service SuperWisdom.Panel
```

启动参数：

| 参数 | 用途 |
| --- | --- |
| `-listen 127.0.0.1:32684` | 只监听回环地址 |
| `-services-dir` | 服务清单目录 |
| `-control` | 启用登录后的启停功能 |
| `-admin-user` / `-admin-password-file` | 管理员账号和密码文件 |
| `-audit` | JSONL 审计日志 |
| `-managed-roots D:\` | 允许卸载的本地根目录 |
| `-protected-services SuperWisdom.Panel,SuperWisdom.Nginx` | 永不允许卸载的服务 |
| `-uninstall-state-dir` / `-retired-dir` | 卸载状态和归档清单目录 |
| `-retired-delete-state-dir` | 隔离记录永久删除任务目录 |
| `-deploy-root D:\SuperWisdomApps` | 本地推送部署的安装根目录 |
| `-winsw-exe` | 部署时复制给新服务的固定 WinSW |
| `-deploy-state-dir` | 部署任务、令牌和待部署包目录 |
| `-package-max-bytes` | 发布包上限，默认 512 MiB |
| `-release-retention` | 保留的程序版本总数，默认 3 |
| `-ingress-domain` | SuperWisdom 入口域名，例如 `panel.example.com`；发布包声明的入口主机必须是 `*.<该域名>` 下的单层名称 |

日志：

```powershell
Get-Content C:\ProgramData\SuperWisdom\console\logs\superwisdom-panel.err.log -Tail 100
```

## 4. 服务清单

现有服务清单仍是 `schemaVersion: 1`。示例应用的示例在
[`examples/services/sample-app.json`](../examples/services/sample-app.json)，
包含：

```json
"management": {
  "directory": "D:\\sample-app",
  "logs": { "directory": "logs" },
  "uninstall": { "mode": "quarantine" }
}
```

校验和发布：

```powershell
.\swpctl.exe validate -file .\examples\services\sample-app.json
.\swpctl.exe publish -file .\examples\services\sample-app.json `
  -dir C:\ProgramData\SuperWisdom\services.d
.\swpctl.exe doctor -dir C:\ProgramData\SuperWisdom\services.d
```

公开的 `/api/services` 不返回项目路径，只有登录后的管理接口才会返回。

## 5. 本地推送部署

适用范围：你自己开发、运行在目标服务器上的 Windows 服务。GitHub 项目、第三方
开源项目、静态站点和 SuperWisdom 自身更新不在 v1 范围内。

项目根目录增加 `superwisdom.deploy.json`，契约是 `superwisdom-deploy/v1`。完整模板在
[`contract/v1/superwisdom.deploy.template.json`](../contract/v1/superwisdom.deploy.template.json)，
核心字段：

- `id`、`version`、`name`、`description`、`health`
- `build`：只在开发机执行，上传前会从 `release.json` 删除
- `package.include`：打包白名单
- `service`：`SuperWisdom.*` 服务名、包内入口、工作目录、可选的环境变量和参数。
  环境变量会写入固定 WinSW 配置；密码、令牌等秘密应放在管理的持久配置文件中，
  通过类似 `SWP_ENV_FILE` 的变量引用，不要把秘密直接写进发布描述。
- `data.directories`：升级时保留的数据目录
- `backup`：`none` 或 `copy`，`copy` 默认保留 2 份
- `ingress`：可选的 `*.panel.example.com` 主机名和 `127.0.0.1` 上游

SuperWisdom 自动生成的清单固定声明 `"logs": { "directory": "logs" }`，生成的服务配置
会注入保留变量 `SWP_LOG_DIR=<安装根>\logs`，`service.environment` 不能覆盖它。
项目应把 UTF-8 文本日志写入该目录，并避免记录密码、令牌、凭据或其他秘密。日志
查看仅对管理员开放，单次最多返回末尾 300 行和 512 KiB；不会下载、删除或搜索文件。

发布包是 zip，根目录只有净化后的 `release.json`，程序文件在 `payload/`。
`swpctl` 拒绝路径穿越、绝对路径、符号链接、重复文件和超过上限的包。

首次使用：

1. 登录面板，在“待部署”页创建部署令牌；
2. 令牌按服务 ID 绑定，只显示一次，默认 90 天有效；
3. 把令牌写入开发机上的一个受限文件，例如
   `C:\Users\<user>\.superwisdom\sample-app.token`；
4. 不要在命令行直接传令牌，也不要提交到仓库。

常用命令：

```powershell
# 只构建、校验和打包，不上传
.\swpctl.exe deploy -project D:\src\sample-app -dry-run

# 上传，等待管理员在面板中批准
.\swpctl.exe deploy -project D:\src\sample-app `
  -server https://panel.example.com `
  -token-file C:\Users\<user>\.superwisdom\sample-app.token

# 查询任务
.\swpctl.exe deployment -server https://panel.example.com `
  -token-file C:\Users\<user>\.superwisdom\sample-app.token `
  -service sample-app -job <jobId>
```

如果使用自签名证书，开发机需要信任该证书，或用 `-ca` 指定 PEM CA 文件。

管理员在面板中确认当前版本、目标版本、包哈希、服务名、是否首次安装和备份策略后
才会执行。上传本身不会改变现有服务。

部署目录固定为 `D:\SuperWisdomApps\<id>`，升级流程固定为：

1. 记录操作并写审计；
2. 停止现有服务，并结束仍从 `app` 目录运行的残留子进程；
3. 按声明备份数据；
4. 把旧 `app` 移入 `releases`；
5. 激活新 `app`；
6. 更新固定 WinSW 配置；
7. 启动服务；
8. 健康检查；
9. 发布新版服务清单。

WinSW 停止服务时只会结束它自己启动的进程；如果应用再派生子进程（例如 Core 进程），
该子进程可能继续以 `app` 为工作目录，导致切换目录时报 `Access is denied`。因此停止
服务后会先等待子进程自行退出，再结束所有映像位于 `app` 目录下的残留进程，确认目录
可重命名后才继续。

健康检查失败时自动停止新服务、恢复旧程序；有数据备份时同时恢复数据，再启动旧
版本并复验。没有备份时只恢复程序，失败则标记“需要人工处理”，不会删除数据。

控制台重启时：

- 尚未停止服务或切换目录的任务，会重新校验后继续；
- 已经改变服务或目录的任务，标记“需要人工处理”，界面展示已完成步骤。

保留策略：

- 程序版本保留最近 3 个（含当前版本）；
- 待部署包保留 7 天；
- 数据备份按项目声明保留，默认 2 份；
- 旧版本和备份只会移入 `_retained`，不会自动永久删除。

登录后，服务详情的“清理维护数据”提供一次性的手动清理：删除失败/需人工
处理的部署记录、把声明的日志文件截断为 0 字节、永久删除 `backups` 下的旧
备份和 `*-rollback-current` 回滚快照（默认保留最近 2 份普通备份，可选
1–10）。`_retained`、当前 `app`、`data` 和 `releases` 不会删除；有部署或
卸载正在执行时会拒绝。执行前需要输入服务 ID，并写入审计日志。

## 6. 卸载与隔离回收

管理抽屉底部有独立的危险区。卸载只对满足以下条件的服务开放：

- `control.type` 是 `windows-service`；
- 清单声明了 `management.directory` 和 `uninstall.mode = quarantine`；
- 目录位于 `-managed-roots` 内，是本地绝对路径，不是重解析点或磁盘根目录；
- 服务和目录在确认期间没有变化。

卸载步骤固定为：停止服务、移动目录、注销 Windows 服务、归档清单。目录移动到
同卷的 `_superwisdom-retired\<id>-<UTC时间>`，文件完整保留 7×24 小时后自动永久删除；
管理员也可以在隔离区确认后立即永久删除。自动任务使用 `system:retention` 身份，
并遵守与手工删除相同的路径、服务、活动清单和原始目录冲突校验。安全校验失败时不会
强制删除，记录会标记为受阻并在下一次扫描时重新检查。

隔离记录默认隐藏，登录后可切换“显示已隔离记录”；隐藏不会暂停 7 天回收。记录详情
底部的永久删除可提前回收空间：管理员必须再次输入服务 ID，服务端会校验隔离路径、
归档路径、活动服务、原项目目录和重解析点。执行成功后隔离目录、归档清单和卸载状态
会被永久删除，不进入回收站；删除任务记录保留 30 天。永久删除不可撤销，只应在确认
不需要恢复项目数据时使用。

## 7. nginx、DNS 和证书

启用入口管理时给 `SuperWisdom.Panel` 增加以下参数（缺一不可）：

```text
-nginx-exe "C:\nginx\nginx.exe"
-nginx-conf "C:\nginx\conf\nginx.conf"
-nginx-sites-dir "C:\nginx\conf\superwisdom.d"
-nginx-cert "C:\nginx\certs\wildcard.panel.example.com.pem"
-nginx-key "C:\nginx\certs\wildcard.panel.example.com-key.pem"
-ingress-domain panel.example.com
```

一次性前置条件，由管理员手工完成：

1. 创建站点目录 `C:\nginx\conf\superwisdom.d`；
2. 在 `nginx.conf` 的 `http {}` 内加入
   `include C:/nginx/conf/superwisdom.d/*.conf;`；
3. 执行 `nginx -t` 并 reload。

```powershell
& C:\nginx\nginx.exe -p C:\nginx -c conf/nginx.conf -t
& C:\nginx\nginx.exe -p C:\nginx -c conf/nginx.conf -s reload
```

之后健康检查通过的部署会写入 `superwisdom.d\<id>.conf`，先 `nginx -t` 再 reload；
失败时恢复旧站点并把部署标记为失败。卸载服务会删除对应站点并 reload。SuperWisdom
不会修改主配置，也不会覆盖没有 SuperWisdom 标记的站点文件。

DNS 记录和证书仍由管理员维护。证书至少覆盖 `panel.example.com` 和
`*.panel.example.com`；通配符证书不包含根域名，需要两条 SAN。SuperWisdom 在写入站点前
会校验证书是否覆盖目标主机名。

## 8. 验证

```powershell
Invoke-WebRequest https://panel.example.com/api/healthz -UseBasicParsing
Invoke-WebRequest https://sample.panel.example.com/api/health -UseBasicParsing
Get-Service SuperWisdom.Panel, SuperWisdom.Nginx, SuperWisdom.SampleApp
```

只读验证不应停止、移动或卸载 Sample App。端到端卸载和部署测试使用临时的
`SuperWisdom.*` 服务和临时目录。

登录面板后打开 Sample App 详情，应能看到只读日志区；文件列表应包含
`winsw\superwisdom-sample-app-service.err.log`、`.out.log` 和 `.wrapper.log`。
测试轮询时只需展开日志区，折叠或关闭抽屉后请求应立即停止。不要在本轮验证中
停止、重启或迁移 Sample App。
