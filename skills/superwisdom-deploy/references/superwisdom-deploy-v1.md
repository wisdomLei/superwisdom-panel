# SuperWisdom 部署速查

本文件用于离线准备和排错。实际字段、枚举和限制以线上
`/contract/v1/superwisdom.deploy.schema.json` 为准。最后核对：契约 `1.10.0`。

## 线上来源

```text
https://panel.example.com/contract/v1/version
https://panel.example.com/contract/v1/README.md
https://panel.example.com/contract/v1/superwisdom.deploy.schema.json
https://panel.example.com/contract/v1/superwisdom.deploy.template.json
https://panel.example.com/contract/v1/schema.json
```

部署使用独立的 `superwisdom-deploy/v1` 描述；服务目录清单仍是 `schemaVersion: 1`。

## 核心字段

| 字段 | 用途 | 关键约束 |
| --- | --- | --- |
| `contract` | 契约标识 | 固定为 `superwisdom-deploy/v1` |
| `id` | 稳定服务 ID | 小写字母、数字、连字符，最长 32；已部署服务不可随意更改 |
| `version` | 发布版本 | 部署前确定；相同包按哈希幂等处理 |
| `name` | 面板显示名称 | 长度 1–64 |
| `description` | 面板说明 | 最长 280 |
| `homepage` | 应用入口 | 无 ingress 时必填，使用 HTTPS 地址 |
| `health` | 健康检查 | 必须是 loopback HTTP(S)，无认证，返回 2xx |
| `build` | 开发机构建 | 仅开发机执行，上传包中会删除 |
| `package.include` | 打包白名单 | 相对 glob，禁止绝对路径和父目录穿越 |
| `service.name` | Windows 服务名 | `SuperWisdom.*`，唯一且不能是受保护服务 |
| `service.entrypoint` | 包内入口 | 相对路径，必须指向包内文件 |
| `service.environment` | 进程环境变量 | 不存放秘密，只保存配置文件的路径等值 |
| `data.directories` | 升级保留目录 | 相对路径；不能使用 SuperWisdom 保留目录 |
| `backup` | 升级备份 | `none` 或 `copy`；`copy` 默认保留 2 份 |
| `ingress` | HTTPS 入口 | 主机限于 `*.panel.example.com`，上游限于 `127.0.0.1:port` |

## 运行时约定

- 健康接口应在无需登录的情况下检查主功能，通常 1 秒内返回。
- 应用应绑定 `127.0.0.1`，由 nginx 暴露局域网地址。
- 程序包只放可替换产物；数据、日志、配置和备份使用 SuperWisdom 的稳定目录。
- 秘密放在 `config\` 下的受限文件，通过 `SWP_ENV_FILE` 一类变量引用。
- 日志使用 UTF-8 文本，优先写入 SuperWisdom 注入的 `SWP_LOG_DIR`；自动生成的清单会
  声明 `management.logs.directory = "logs"`。日志中不得出现密码、令牌或秘密。
- 首次安装和更新使用同一固定流程：停服务、备份、切换程序、启动、健康检查、发布清单。
- 停机窗口由 SuperWisdom 执行；不要在包内添加自定义安装、迁移或卸载命令。

## 命令

```powershell
# 只构建、校验和打包
swpctl deploy -project D:\src\my-service -dry-run

# 上传待批准版本
swpctl deploy -project D:\src\my-service `
  -server https://panel.example.com `
  -token-file C:\Users\<user>\.superwisdom\my-service.token

# 查询任务
swpctl deployment -server https://panel.example.com `
  -token-file C:\Users\<user>\.superwisdom\my-service.token `
  -service my-service -job <jobId>
```

包格式是 zip：根目录包含净化后的 `release.json`，程序文件位于 `payload/`。包大小上限
默认 512 MiB。拒绝路径穿越、绝对路径、符号链接和重复文件。

## 常见错误

| 现象 | 处理 |
| --- | --- |
| 健康地址不是 loopback | 改成 `http://127.0.0.1:<port>/...`，不要暴露健康接口到公网 |
| 入口不在包内 | 检查构建输出、`package.include` 和 `service.entrypoint` 的相对路径 |
| `SuperWisdom.*` 服务名不合法 | 使用唯一服务名；不要占用 `SuperWisdom.Panel`、`SuperWisdom.Nginx` 等受保护名称 |
| 数据会在升级时丢失 | 把持久目录加入 `data.directories`，不要在 `app\` 保存唯一副本 |
| 出现秘密泄露警告 | 从环境变量和打包范围删除秘密，改用受限配置文件 |
| TLS 校验失败 | 在开发机安装 SuperWisdom 自签名证书，或使用 `swpctl -ca <PEM>` |
| SuperWisdom 无法访问 | 恢复内网或 DNS；不要用跳过证书校验继续上传 |
| 上传后没有更新 | 上传仅是待部署任务，需要管理员在面板批准 |

## 审批与回滚

- 部署令牌按服务 ID 绑定，默认 90 天有效，只能上传和查询本服务。
- 管理员在面板核对版本、包哈希、服务名、备份策略和是否首次安装。
- 健康检查失败时 SuperWisdom 自动恢复旧程序；有数据备份时一并恢复。
- 程序版本、数据和待部署包的清理由 SuperWisdom 保留策略处理，不手工删除生产文件。
