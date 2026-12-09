# SuperWisdom panel

SuperWisdom panel 是运行在内网 Windows 或 Linux 服务器上的轻量服务面板。它把项目提供的
JSON 清单汇总成一个目录，展示描述、主页、健康状态，并可选地通过 Windows Service
Control Manager（SCM）或 Linux systemd 启动、停止或重启服务。

> 文档中的 `192.0.2.10`、`panel.example.com`、`C:\Users\<user>` 和服务名均为示例
> 占位值，部署时替换为你的环境；入口域名通过 `-ingress-domain` 传入。

目标入口：

- 面板：`https://panel.example.com`
- 示例应用：`https://sample.panel.example.com`
- 面板本机监听：`127.0.0.1:32684`

SuperWisdom 不扫描端口、不猜测进程、不执行清单里的命令，也不需要 Docker、WSL 或数据库。
项目注册的唯一方式是发布一份严格校验的 `<id>.json` 清单。

面板界面默认跟随系统的亮暗主题，也可以在右上角手动选择自动、浅色或深色；
偏好保存在当前浏览器中。

服务卡片使用一个聚合状态灯区分正常、异常、未运行、切换中和未探测；筛选计数
与卡片状态使用同一判定。点击卡片可打开详情，未登录时仍可查看基础信息，目录、
部署、日志和卸载管理信息只在管理员登录后加载。登录后，声明了日志目录的服务
可以在详情里查看日志末尾内容，打开日志区时每 2 秒自动刷新，折叠或关闭抽屉后停止。

> 服务器使用单个 `SuperWisdom.Nginx` Windows 服务统一管理 nginx。本仓库保存程序、
> 契约、部署模板和合并后的 nginx 入口配置；路由和 DNS 仍由独立设备负责。

## 网络边界

```text
浏览器
  │
  ├─ https://panel.example.com
  │     └─ SuperWisdom.Nginx :443 ──> 127.0.0.1:32684  SuperWisdom panel
  │
  └─ https://sample.panel.example.com
        └─ SuperWisdom.Nginx :443 ──> 127.0.0.1:32683  同一实例内的示例站点
                                  └─ 127.0.0.1:8001  SuperWisdom.SampleApp
```

- 路由设备只负责路由和 DNS，不运行 SuperWisdom，也不接受本项目的配置修改。
- 应用主机上的 SuperWisdom 只监听 loopback，由 `SuperWisdom.Nginx` 提供 HTTPS 入口。
- `80`、`443` 和 `32683` 由同一个 `SuperWisdom.Nginx` 服务及同一份 nginx 配置管理。
- SuperWisdom 本身不进入 `services.d`，避免面板把自己停掉。

Linux 上没有 WinSW：面板和 nginx 分别由 systemd unit 管理，网络边界与上图相同。

## 能力分级

| 级别 | 清单能力 | 面板行为 |
|---|---|---|
| L1 | `control.type = "none"` | 展示名称、描述、标签和主页 |
| L2 | 增加 `health` URL | 定期请求健康端点并显示状态 |
| L3 | 增加服务控制（v1 `windows-service`；v2 `service` + `windows`/`linux`） | 登录后按清单授权启停 `SuperWisdom.*` Windows 服务或 `superwisdom-*.service` systemd unit |
| L4 | 增加 `management.directory`、可选日志和卸载策略 | 登录后查看项目目录与日志；Windows 上还可执行可回滚的隔离卸载 |

Linux 当前支持 L1–L3 和 L5；L4 的目录与日志只读可用，隔离卸载仍只在 Windows 上开放。

示例：

```json
{
  "$schema": "https://panel.example.com/contract/v1/schema.json",
  "schemaVersion": 1,
  "id": "sample-app",
  "name": "Sample App",
  "description": "示例服务的清单描述。",
  "homepage": "https://sample.panel.example.com",
  "tags": ["photos", "family"],
  "version": "1.0.0",
  "health": "http://127.0.0.1:32683/api/health",
  "control": {
    "type": "windows-service",
    "target": "SuperWisdom.SampleApp",
    "actions": ["start", "stop", "restart"]
  },
  "management": {
    "directory": "D:\\sample-app",
    "logs": { "directory": "logs" },
    "uninstall": { "mode": "quarantine" }
  },
  "runtime": {
    "port": 32683,
    "startTimeoutSeconds": 90
  }
}
```

v2 清单可在一份文件里同时声明两个平台（v1 继续可用）：

```json
{
  "schemaVersion": 2,
  "control": {
    "type": "service",
    "actions": ["start", "stop", "restart"],
    "windows": { "service": "SuperWisdom.SampleApp" },
    "linux": { "unit": "superwisdom-sample-app.service" }
  }
}
```

面板按自身平台解析控制目标：Windows 使用 `windows.service`，Linux 使用
`linux.unit`；未声明当前平台时只显示为不可控制，不影响清单加载。

示例应用后端现在由 WinSW 包装为 `SuperWisdom.SampleApp` Windows 服务，并由
`SuperWisdom.Nginx` 继续提供 `32683` 的静态文件和反向代理入口。清单因此使用 L3，
面板可按授权启动、停止或重启后端；管理员还可以查看项目目录并执行卸载。

## 契约

面板启动后可访问：

- `/contract`：接入说明和下载入口
- `/contract/v1/schema.json`：JSON Schema
- `/contract/v1/template.json`：清单模板
- `/contract/v1/superwisdom.deploy.schema.json`：本地推送部署描述
- `/contract/v1/superwisdom.deploy.template.json`：部署描述模板
- `/contract/v1/winsw-template.xml`：Windows 服务包装模板
- `/contract/v1/openapi.json`：面板 API
- `/contract/v1/template.zip`：以上 v1 文件的压缩包

v2 提供同样路径下的 `/contract/v2/schema.json`、`/contract/v2/template.json`、
`/contract/v2/superwisdom.deploy.schema.json`、`/contract/v2/superwisdom.deploy.template.json`、
`/contract/v2/openapi.json`、`/contract/v2/version` 和 `/contract/v2/template.zip`。

契约版本：v1 冻结在 `1.10.0`，v2 是 `2.0.0`。服务清单接受 `schemaVersion: 1` 和
`2`；本地推送部署使用独立的 `superwisdom-deploy/v2` 契约（v2 命名空间），并继续接受
旧的 `superwisdom-deploy/v1`。不兼容的变更会使用新的 URL 命名空间，不会静默改变已有
版本的含义。

## 本地开发

需要 Go 1.25 或更新的工具链。

```powershell
go test ./...
go vet ./...

$env:SWP_SERVICES_DIR = "$PWD\data\services.d"
go run .\cmd\superwisdom-panel -listen 127.0.0.1:32684
```

浏览器打开 `http://127.0.0.1:32684`。默认控制功能关闭，只能查看和健康探测。

构建带版本信息的二进制：

```powershell
$version = "1.0.0"
$commit = (git rev-parse --short HEAD).Trim()
$buildDate = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$ldflags = "-s -w -X github.com/wisdomLei/superwisdom-panel/internal/version.Version=$version " +
  "-X github.com/wisdomLei/superwisdom-panel/internal/version.Commit=$commit " +
  "-X github.com/wisdomLei/superwisdom-panel/internal/version.BuildDate=$buildDate"

go build -trimpath -ldflags $ldflags -o bin\superwisdom-panel.exe .\cmd\superwisdom-panel
go build -trimpath -ldflags $ldflags -o bin\swpctl.exe .\cmd\swpctl
```

## 清单工具

`swpctl` 用于生成、校验和发布清单。也可以直接手写 JSON，面板只认最终文件。

```powershell
.\bin\swpctl.exe init -id my-service `
  -name "My Service" `
  -description "内网项目说明" `
  -health http://127.0.0.1:8080/healthz `
  -tag internal

.\bin\swpctl.exe validate -file .\my-service.json
.\bin\swpctl.exe publish -file .\my-service.json `
  -dir C:\ProgramData\SuperWisdom\services.d

.\bin\swpctl.exe doctor -dir C:\ProgramData\SuperWisdom\services.d
```

发布后最多几秒即可在面板看到，无需重启 SuperWisdom。删除对应的
`C:\ProgramData\SuperWisdom\services.d\<id>.json` 即撤销注册。

## 面板配置

只读模式：

```powershell
.\superwisdom-panel.exe `
  -listen 127.0.0.1:32684 `
  -services-dir C:\ProgramData\SuperWisdom\services.d
```

启用服务控制时必须同时提供管理员密码和审计日志：

```powershell
.\superwisdom-panel.exe `
  -listen 127.0.0.1:32684 `
  -services-dir C:\ProgramData\SuperWisdom\services.d `
  -control `
  -admin-user admin `
  -admin-password-file C:\ProgramData\SuperWisdom\secrets\admin-password.txt `
  -audit C:\ProgramData\SuperWisdom\audit\actions.jsonl
```

如果还要启用卸载，必须明确指定允许操作的项目根目录。不要配置整个系统盘；
只列出确实由 SuperWisdom 管理且允许移动的目录：

```powershell
.\superwisdom-panel.exe `
  -listen 127.0.0.1:32684 `
  -services-dir C:\ProgramData\SuperWisdom\services.d `
  -control `
  -admin-user admin `
  -admin-password-file C:\ProgramData\SuperWisdom\secrets\admin-password.txt `
  -audit C:\ProgramData\SuperWisdom\audit\actions.jsonl `
  -managed-roots "D:\" `
  -protected-services "SuperWisdom.Panel,SuperWisdom.Nginx"
```

密码也可以通过 `SWP_ADMIN_PASSWORD` 传入，但生产环境优先使用只允许
`SYSTEM` 和管理员读取的密码文件。

### 登录凭据

- 用户名来自 `-admin-user`，当前部署使用 `admin`。
- 密码来自 `-admin-password-file`，当前路径是
  `C:\ProgramData\SuperWisdom\secrets\admin-password.txt`。
- 没有内置密码或默认密码。密码文件不存在、为空或无法读取时，控制模式会拒绝启动。
- 如果未指定密码文件，程序才会回退读取 `SWP_ADMIN_PASSWORD` 环境变量。

常用参数：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-listen` | `127.0.0.1:32684` | 不要直接暴露到局域网 |
| `-services-dir` | Windows `C:\ProgramData\SuperWisdom\services.d`；Linux `/etc/superwisdom/services.d` | 清单目录 |
| `-control` | `false` | 开启服务启停（Windows SCM 或 systemd） |
| `-audit` | 控制开启时使用默认审计路径 | JSONL 追加日志 |
| `-health-timeout` | `3s` | 单个健康探测超时 |
| `-allow-remote-health` | `false` | 允许探测私网地址 |
| `-session-ttl` | `8h` | 管理员会话时长 |
| `-managed-roots` | 空 | 允许卸载和部署的本地根目录，Windows 用分号分隔（如 `D:\`），Linux 用冒号分隔（如 `/opt:/srv`） |
| `-protected-services` | Windows `SuperWisdom.Panel,SuperWisdom.Nginx`；Linux `superwisdom-panel.service,superwisdom-nginx.service` | 永远禁止卸载或部署覆盖的服务 |
| `-uninstall-state-dir` | `C:\ProgramData\SuperWisdom\state\uninstall.d` | 持久化卸载操作记录 |
| `-retired-dir` | `C:\ProgramData\SuperWisdom\retired.d` | 归档已卸载服务的清单 |
| `-retired-delete-state-dir` | `C:\ProgramData\SuperWisdom\state\retired-delete.d` | 持久化隔离记录永久删除任务 |
| `-deploy-root` | Windows 空；Linux `/opt/superwisdom/apps` | 本地推送部署根目录，必须位于 `-managed-roots` 内，例如 `D:\SuperWisdomApps` 或 `/opt/superwisdom/apps` |
| `-winsw-exe` | 空 | Windows 专用：生成受控服务配置的固定 WinSW 可执行文件；Linux 忽略 |
| `-service-user` | 空 | Linux 专用：写入 systemd unit 的 `User=`；空表示 root |
| `-service-group` | 空 | Linux 专用：写入 systemd unit 的 `Group=` |
| `-deploy-state-dir` | `C:\ProgramData\SuperWisdom\state\deploy.d` | 部署任务、令牌和待部署包状态目录 |
| `-package-max-bytes` | `536870912` | 单个发布包上限，默认 512 MiB |
| `-release-retention` | `3` | 每个服务保留的程序版本数量 |

## Linux 安装与升级

Linux 目标使用 systemd，面板自身作为 `superwisdom-panel.service` 运行，只监听
loopback，由同机 nginx 提供 HTTPS。前置条件是 root、systemd、nginx，以及 `curl` 或
`wget`（健康检查用）。

在开发机构建并安装：

```bash
GOOS=linux GOARCH=amd64 go build -trimpath -o bin/superwisdom-panel ./cmd/superwisdom-panel
sudo ./deploy/install-linux.sh --binary ./bin/superwisdom-panel
```

脚本可重复执行；`SWP_USER`、`SWP_INSTALL_ROOT`、`SWP_CONFIG_DIR`、`SWP_DATA_DIR`、
`SWP_LISTEN`、`SWP_SERVICE_NAME`、`SWP_MANAGED_ROOTS` 等环境变量可覆盖默认值。
管理员密码文件只在不存在时生成，内容不会打印。

默认目录布局：

```text
/opt/superwisdom/
  bin/superwisdom-panel
  backups/rollout-<UTC时间>/
  apps/<id>/                     # 通过面板部署的服务
/etc/superwisdom/
  panel.env
  services.d/<id>.json
  secrets/admin-password
/var/lib/superwisdom/
  audit/actions.jsonl
  state/deploy.d/
  state/uninstall.d/
  state/retired-delete.d/
  retired.d/
/etc/systemd/system/superwisdom-panel.service
```

`panel.env` 由 unit 的 `EnvironmentFile=-/etc/superwisdom/panel.env` 读取，默认写入
`SWP_SERVICES_DIR`、`SWP_DEPLOY_ROOT`、`SWP_MANAGED_ROOTS`、`SWP_SERVICE_USER`、
`SWP_SERVICE_PREFIX` 和 `SWP_PROTECTED_SERVICES`。nginx 入口参数保持注释，按需填写后
执行 `systemctl daemon-reload && systemctl restart superwisdom-panel`。systemd 不展开
变量，值必须是字面路径。

nginx 主配置只需在 `http {}` 内 include `/etc/nginx/superwisdom.d/*.conf`，站点可参考
[`deploy/nginx/linux-superwisdom.conf.example`](deploy/nginx/linux-superwisdom.conf.example)，
完整示例见 [`deploy/nginx/linux-nginx.conf.example`](deploy/nginx/linux-nginx.conf.example)。
证书需覆盖 `panel.example.com`；防火墙只开放 80/443，`32684` 保持 loopback。安装脚本
只检查 include 是否存在，不会修改 nginx 主配置。

升级：

```bash
sudo ./deploy/rollout.sh --binary ./bin/superwisdom-panel
```

`rollout.sh` 把当前二进制和 unit 备份到 `/opt/superwisdom/backups/rollout-<UTC时间>`，
停止服务、原子替换二进制、`daemon-reload`、启动，并重试
`http://127.0.0.1:32684/api/healthz`。失败时恢复备份并重启旧版本，退出非零；备份
保留最近 5 份。

卸载面板：

```bash
sudo systemctl disable --now superwisdom-panel.service
sudo rm -f /etc/systemd/system/superwisdom-panel.service
sudo systemctl daemon-reload
# 确认不再需要后，再删除 /opt/superwisdom、/etc/superwisdom 和 /var/lib/superwisdom
```

Linux 上的部署（L5）与 Windows 共用 `swpctl` 和 `superwisdom-deploy/v2`：
`service.linux.unit` 必须是 `superwisdom-*.service`，unit 写入 `/etc/systemd/system`，
入口文件的可执行权限由面板在解包后设置。完整步骤见
[`deploy/README.md`](deploy/README.md)。

## 卸载与隔离回收

卸载入口只在登录后的服务详情抽屉中出现，并且只对同时满足以下条件的服务开放：

- `control.type = "windows-service"`；
- 清单声明了 `management.uninstall.mode = "quarantine"`；
- 项目目录位于 `-managed-roots` 内，且不是 UNC、设备路径、磁盘根目录或重解析点；
- 服务不在 `-protected-services` 中，也不是 SuperWisdom panel 自身。

管理员必须输入服务 ID 才能提交。服务端会重新读取清单并核对页面看到的目录、
Windows 服务名和当前快照，防止确认期间清单变化。实际步骤固定为：

1. 停止 Windows 服务；
2. 将项目目录原子移动到同卷
   `<盘符>:\_superwisdom-retired\<id>-<UTC时间>`；
3. 注销 `SuperWisdom.*` Windows 服务；
4. 将清单归档到 `C:\ProgramData\SuperWisdom\retired.d`。

卸载成功时，项目文件只被移动到隔离区，不会在卸载步骤中直接删除。若移动或注销失败，
面板会回滚目录并保留操作记录；控制台重启后仍可查看状态并继续处理。DNS、nginx、
证书和项目目录之外的数据不会自动清理，需要管理员按清单说明手工处理。

隔离文件从卸载完成时刻起固定保留 7×24 小时，无需额外配置。控制台启动时会立即扫描
一次，此后每小时处理已到期记录；自动回收复用与手工删除相同的路径校验、预检和审计
流水线，审计主体为 `system:retention`。隔离记录在界面中隐藏不会暂停服务端回收。

管理员也可以在到期前从隔离区详情执行“立即永久删除”，必须再次输入服务 ID 才会
执行。永久删除不可撤销，不进入回收站；它会删除隔离目录、归档清单和卸载状态，但
删除任务记录会在 `-retired-delete-state-dir` 中保留 30 天，便于审计和排查。

如果原项目目录重新出现、活动清单或 Windows 服务重现、路径变成重解析点、隔离目标
冲突，自动回收会保留文件并把记录标记为“自动回收受阻”，而不是强制删除；后续扫描
仍会继续复核。

## 本地推送部署

自研 Windows 服务或 Linux 常驻进程项目可以在开发机上使用 `superwisdom.deploy.json`
和 `swpctl` 推送发布包。构建只在开发机执行；SuperWisdom 只接收经过校验的成品包，
不会执行包里的构建命令或任意脚本。首次安装和后续更新共用同一条固定流程。

发布描述使用 `superwisdom-deploy/v2`，在 `service` 中按平台声明目标：

```json
"service": {
  "entrypoint": "dist/sample-service",
  "workingDirectory": ".",
  "environment": { "APP_ENV": "/opt/superwisdom/sample/config/app.env" },
  "arguments": ["--port", "1234"],
  "startTimeoutSeconds": 30,
  "windows": { "name": "SuperWisdom.SampleApp" },
  "linux":   { "unit": "superwisdom-sample-app.service" }
}
```

v2 的 `service.windows.name` 必须是 `SuperWisdom.*`，`service.linux.unit` 必须是
`superwisdom-*.service`，两者至少声明一个；v1 的 `service.name` 仍被接受但只能在
Windows 上部署。面板启动时按自身平台解析目标，没有声明当前平台的发布包会在上传时
被拒绝。Windows 继续由 WinSW 注册服务；Linux 在
`/etc/systemd/system/<unit>` 写入 unit，执行 `systemctl daemon-reload`，首次安装时
`systemctl enable`，随后仍由部署流程的启动步骤调用 `systemctl start`。unit 使用
`Restart=on-failure`、`RestartSec=2`，`TimeoutStopSec` 取
`max(5, service.startTimeoutSeconds)`；配置了 `-service-user` / `-service-group`
时写入 `User=` / `Group=`，并把部署目录的属主改为该账号。

Linux 上的部署需要 `-control=true`，且 `-deploy-root`（默认 `/opt/superwisdom/apps`）
必须位于 `-managed-roots` 内。典型启动参数：

```bash
superwisdom-panel -control -listen 127.0.0.1:32684 \
  -deploy-root /opt/superwisdom/apps -managed-roots /opt \
  -service-user superwisdom -service-group superwisdom \
  -nginx-exe /usr/sbin/nginx -nginx-conf /etc/nginx/nginx.conf \
  -nginx-sites-dir /etc/nginx/superwisdom.d \
  -nginx-cert /etc/nginx/certs/panel.example.com.pem \
  -nginx-key /etc/nginx/certs/panel.example.com.key \
  -ingress-domain panel.example.com
```

上传的 zip 可能由 Windows 打包，Linux 部署会在解压后对
`service.entrypoint` 执行 `chmod 0755`。部署前扫描部署根下残留进程，先发
`SIGTERM`，等待超时后再发 `SIGKILL`，并跳过 panel 自身与 systemd。

开发机上的基本用法：

```powershell
swpctl package -project D:\src\my-service
swpctl deploy -project D:\src\my-service `
  -server https://panel.example.com `
  -token-file .\superwisdom-deploy-token.txt
swpctl deployment -server https://panel.example.com `
  -token-file .\superwisdom-deploy-token.txt `
  -service my-service -job dep-20261120-120000-ABCDEFG
```

`swpctl deploy --dry-run` 只在本机构建和校验，不上传。上传成功后任务处于
`uploaded`；管理员必须在面板中核对服务 ID、版本、包哈希和备份策略，批准后才会
执行。部署令牌按服务 ID 限定，默认有效 90 天，只能上传和查询本服务，不能批准、
启停或卸载。令牌明文只在创建响应中出现一次，后续只能撤销。

部署根目录在 Windows 推荐 `D:\SuperWisdomApps`，在 Linux 默认为
`/opt/superwisdom/apps`；每个服务使用 `<deploy-root>/<id>`，其中固定包含
`app`、`releases`、`data`、`config`、`logs`、`service` 和 `backups`。Linux 上
`service/` 只保留清单/历史用途，unit 文件写入 `/etc/systemd/system`；旧的 unit 内容
（或“原本不存在”）会备份到 `config/service-backup-<job>.unit.json`，回滚时恢复并
`daemon-reload`。SuperWisdom 默认保留最近 3 个程序
版本、7 天待部署包；项目声明 `backup.mode: copy` 时默认保留最近 2 份数据备份。
发布包和旧版本只会移入保留区，不会自动永久删除。

登录后，服务详情的“清理维护数据”可以预览并执行三类清理：永久删除
`failed` / `needs-attention` 部署记录；把声明日志目录中的日志文件截断为 0
字节并保留文件；永久删除旧数据备份和 `*-rollback-current` 回滚快照（默认保留
最近 2 份普通备份，可在面板选择 1–10）。`_retained`、当前程序目录、`data`
和 `releases` 不会被删除。操作需要输入服务 ID 确认，写入审计日志；有未完成
卸载或正在执行的部署时会被拒绝。

自动部署会在生成的清单中声明 `management.logs.directory = "logs"`，并在服务配置
（Windows WinSW XML 或 Linux systemd unit）中注入
`SWP_LOG_DIR=<安装根>/logs`，环境变量不能覆盖。项目应把
UTF-8 文本日志写入该目录；日志中不得记录密码、令牌或其他秘密。面板只提供管理员
只读查看，每次读取末尾最多 300 行和 512 KiB，不提供下载、删除、搜索或编码切换。

管理员批准后的步骤固定为：记录操作、校验包和当前服务、停止服务、按声明备份
数据、激活新程序目录、写入并注册服务配置（WinSW XML 或 systemd unit）、启动服务、
健康检查、配置 HTTPS 入口、发布清单；任一步失败都会按记录回滚，包括恢复旧的服务
配置与 nginx 站点。Linux 首次安装失败时会 `disable --now` 并删除本次写入的 unit。控制台重启
后，尚未进入停止或目录切换阶段的任务可以重新校验后继续，已经改动服务或目录的
任务会标记为“需要人工处理”。

入口管理由启动参数 `-nginx-exe`、`-nginx-conf`、`-nginx-sites-dir`、`-nginx-cert`、
`-nginx-key` 和 `-ingress-domain` 开启；`-ingress-domain` 指定入口域名（例如
`panel.example.com`），发布包的入口主机必须是该域名下的单层名称。nginx 主配置必须
预先 include 站点目录。SuperWisdom 只写该目录下属于自己的 `<id>.conf`，写入后执行
`nginx -t` 和 reload，不修改主配置。DNS 记录和证书仍由管理员维护。发布包未声明 `ingress` 时，部署会移除该服务遗留的 SuperWisdom
站点；卸载服务时也会移除对应站点。

v1 **不包含** GitHub/第三方项目自动部署、自动批准、SuperWisdom 自更新和静态站点，
也不会自动修改 DNS 或证书。令牌管理、待部署审批、进度与版本历史都在登录后的
面板中。

## Codex 部署技能

仓库中的 [`skills/superwisdom-deploy`](skills/superwisdom-deploy) 是配套的 Codex 部署技能源。用户用
中文说“把本项目部署到服务器”“部署到 SuperWisdom/SWP”或“发布到服务台”
时，技能会读取 SuperWisdom 的线上契约、检查项目、生成或更新 `superwisdom.deploy.json`，并运行
`swpctl deploy -dry-run`。上传前必须再次询问；面板批准仍由管理员手动完成。

安装或更新本机技能：

```powershell
$target = Join-Path $env:USERPROFILE '.codex\skills\superwisdom-deploy'
New-Item -ItemType Directory -Force $target | Out-Null
Copy-Item -Recurse -Force .\skills\superwisdom-deploy\* $target
```

技能只引用线上 Schema 和模板，不保存部署令牌或管理员密码。部署令牌按项目 ID 放在
`C:\Users\<user>\.superwisdom\<id>.token`，不得提交到项目仓库。

## 部署到目标服务器

完整命令、目录权限、WinSW、nginx 和回滚步骤见
[`deploy/README.md`](deploy/README.md)。直接可用的模板：

- [`deploy/nginx/superwisdom.conf.example`](deploy/nginx/superwisdom.conf.example)
- [`deploy/nginx/nginx.conf.current`](deploy/nginx/nginx.conf.current)
- [`deploy/winsw/superwisdom-panel.xml.example`](deploy/winsw/superwisdom-panel.xml.example)
- [`deploy/winsw/superwisdom-nginx-service.xml`](deploy/winsw/superwisdom-nginx-service.xml)
- [`deploy/winsw/superwisdom-sample-app.xml`](deploy/winsw/superwisdom-sample-app.xml)
- [`deploy/install-linux.sh`](deploy/install-linux.sh)
- [`deploy/rollout.sh`](deploy/rollout.sh)
- [`deploy/nginx/linux-nginx.conf.example`](deploy/nginx/linux-nginx.conf.example)
- [`deploy/nginx/linux-superwisdom.conf.example`](deploy/nginx/linux-superwisdom.conf.example)
- [`examples/services/sample-app.json`](examples/services/sample-app.json)

部署前提：

1. DNS 已将 `panel.example.com` 和 `sample.panel.example.com` 解析到
   `192.0.2.10`；如果路由器不支持通配符，需要逐条添加。
2. 服务器上的证书至少覆盖 `panel.example.com` 和 `*.panel.example.com` 两个名称。
3. 服务器上的 nginx 由 `SuperWisdom.Nginx` 单实例承载，`superwisdom.conf` 与
   `sample-app.conf` 均由主配置 include。

## 安全模型

- 控制默认关闭；开启后必须同时有管理员密码和可写审计日志。
- 会话保存在内存中，Cookie 为 `HttpOnly`、`SameSite=Strict`；写操作还要求
  `X-SuperWisdom-CSRF: 1`。
- 清单拒绝未知字段。控制目标必须匹配 `SuperWisdom.*` 或
  `superwisdom-*.service`，只支持 `start`、`stop`、`restart`。
- 健康探测默认只允许 loopback，不跟随重定向，不读取系统代理。私网探测需要显式
  参数。
- 面板不提供 shell、脚本执行、Docker API 或任意命令接口。
- 日志接口要求管理员会话，只读取清单声明目录内的受限文本文件，不返回项目绝对路径，
  也不跟随重解析点。
- nginx 必须设置可信的 `X-Forwarded-For` 和 `X-Forwarded-Proto`；模板已经处理。

## 已知限制

- 会话是进程内内存状态，SuperWisdom 重启后需要重新登录。
- 健康探测只判断 HTTP 状态码，不解析响应正文。
- L3 只管理 Windows 服务（`SuperWisdom.*`）和 Linux systemd unit
  （`superwisdom-*.service`）；计划任务、普通控制台进程和容器不在管理范围内。
- Linux 的隔离卸载尚未开放；Linux 清单可以查看目录和日志，但不能从面板执行卸载。
  面板自身由 systemd 管理，卸载步骤见上文。
- 面板只写 `-nginx-sites-dir` 下由自己生成的站点文件，并执行 `nginx -t` 和
  reload；不修改 nginx 主配置，也不修改 DNS 记录或证书。
- 面板只应作为一个可重启的入口节点；不要把它自己的服务写进可控制清单。
- 隔离文件固定保留 7 天后自动永久删除；安全校验失败时保持 `blocked` 并保留文件，
  v1 不提供绕过安全检查的强制删除、项目自定义卸载钩子或外部配置清理。
