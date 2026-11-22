# Atlas Console

Atlas Console（中文界面称“Atlas 服务台”）是内网 Windows 服务器上的服务目录、服务控制、
部署与卸载面板。它只监听 loopback，由同一台机器上的 `Atlas.Nginx` 提供 HTTPS 入口。

## 目录

- `cmd/atlas-console`：控制台服务端与内嵌前端。
- `cmd/atlasctl`：开发机上的打包/上传工具。
- `internal/`：registry、control、deploy、management、ingress、server 等模块。
- `contract/v1`：服务清单 Schema、部署契约、OpenAPI 与模板（通过 `/contract` 提供下载）。
- `deploy/`：目标服务器的 nginx、WinSW 模板与上线手册。
- `skills/atlas-deploy`：部署技能源。`skills/` 下的副本需要同步到实际安装技能的目录
  （例如 `.claude/skills` 或 `.codex/skills`），不能只改本仓库副本。

## 构建与测试

```powershell
go test ./...
go vet ./...
node --check internal\server\web\app.js
go build -o bin\atlas-console.exe .\cmd\atlas-console
go build -o bin\atlasctl.exe .\cmd\atlasctl
```

Windows 二进制：

```powershell
$env:GOOS='windows'; $env:GOARCH='amd64'
go build -trimpath -o bin\atlas-console.exe .\cmd\atlas-console
```

## 参考部署环境（示例地址 192.0.2.10）

- 服务：`Atlas.Console`、`Atlas.Nginx`、`Atlas.SampleApp`、`Atlas.SampleBot`。
- 控制台安装目录：`C:\ProgramData\Atlas\console`，服务 XML 同目录。
- 清单：`C:\ProgramData\Atlas\services.d`；部署根：`D:\AtlasApps`。
- nginx：`C:\nginx\nginx.exe`，主配置 `C:\nginx\conf\nginx.conf`，Atlas 站点目录
  `C:\nginx\conf\atlas.d`，证书 `C:\nginx\certs\wildcard.atlas.example.com.pem`。
- 控制台启动参数必须包含：
  `-nginx-exe`、`-nginx-conf`、`-nginx-sites-dir`、`-nginx-cert`、`-nginx-key`、
  `-ingress-domain`（入口域名，例如 `atlas.example.com`）。

## 上线规则

- 只重启 `Atlas.Console`，不要重启服务器，也不要重启 `Atlas.SampleApp`。
- 修改 `nginx.conf` 前先备份；任何 reload 前先 `nginx -t`。
- nginx 主配置是一次性人工前置条件，Atlas 只校验 include，不自动修改。
- 从普通 SSH 管理员会话执行 `nginx -s reload` 会因 LocalSystem 的全局事件 ACL 失败；
  Atlas 自身以 LocalSystem 运行，reload 正常。手工上线时用
  `Restart-Service Atlas.Nginx -Force`，或 `deploy/rollout.ps1`。
- 部署失败时恢复旧程序、服务与 nginx 站点；不要删除业务数据。
- 契约版本变更时同步：`contract/embed.go`、`contract/v1/version`、
  `contract/v1/openapi.json`、`contract/v1/README.md`、`README.md`、
  `internal/server/web/contract.html` 与技能中的版本说明。

## 安全边界

- 不提交密码、部署令牌或证书私钥；它们只放在服务器或
  `C:\Users\<user>\.atlas\<id>.token`。
- 不操作路由/DNS 设备（示例中为 `192.0.2.15`）。
- 仓库中的 IP、域名、用户名和路径均为示例占位值，部署时替换为你的环境。
- 未经要求不要 `git push`，也不要改写已上线服务的数据目录。
