# 清单示例

- [`services/sample-app.json`](services/sample-app.json) 是 L4 示例：展示主页、
  执行健康探测，通过 `SuperWisdom.SampleApp` Windows 服务管理后端启停，并声明
  `D:\sample-app` 为可查看、可卸载的项目目录。

发布前先校验：

```powershell
swpctl validate -file .\examples\services\sample-app.json
swpctl publish -file .\examples\services\sample-app.json `
  -dir C:\ProgramData\SuperWisdom\services.d
```

发布前必须先按 [`deploy/README.md`](../deploy/README.md) 的说明安装并验证
`SuperWisdom.SampleApp`；如果服务不存在，面板会显示控制不可用，而不会直接执行脚本。

卸载还要求 SuperWisdom panel 以 `-managed-roots` 明确允许 `D:\`，并把
`SuperWisdom.Panel`、`SuperWisdom.Nginx` 保留在 `-protected-services` 中。不要为了验证
卸载而卸载示例应用；应使用临时服务和临时目录做端到端测试。

