# SuperWisdom Service Contract v1

This package defines how a project registers itself with SuperWisdom panel. The JSON
manifest is the source of truth. SuperWisdom does not scan ports or execute arbitrary
commands from a manifest.

## Publishing

1. Copy `template.json` and set a stable lowercase `id`.
2. Publish the file as `<id>.json` in `C:\ProgramData\SuperWisdom\services.d`.
3. Keep the filename and `id` identical. For example, `sample-app` must be
   stored as `sample-app.json`.
4. Use `swpctl validate` before publishing and `swpctl publish` to install
   the manifest.

Malformed manifests are ignored individually and shown as errors in the panel.
Unknown fields are rejected so typos cannot silently change behavior.

## Capability levels

### L1: catalogue only

```json
"control": { "type": "none" }
```

SuperWisdom displays the name, description, tags and homepage link. No health check or
service control is performed.

### L2: health check

Add a `health` URL that returns HTTP 2xx. Loopback targets such as
`http://127.0.0.1:32683/healthz` are allowed by default. Remote private-network
checks must be explicitly enabled on the SuperWisdom server.

Health checks do not follow redirects. Network proxies are disabled so a health
URL cannot escape the configured private/loopback boundary.

### L3: Windows service control

Wrap the application with WinSW. The Windows service **must** use an
`SuperWisdom.<Name>` service ID. Then declare only the actions that are safe:

```json
"control": {
  "type": "windows-service",
  "target": "SuperWisdom.SampleApp",
  "actions": ["start", "stop", "restart"]
}
```

Use `winsw-template.xml` as the starting point. The panel calls only Windows
Service Control Manager operations. It never runs a command supplied by the
manifest.

### L4: managed directory and uninstall

`management` is optional and is valid only when `control.type` is
`windows-service`:

```json
"management": {
  "directory": "D:\\sample-app",
  "uninstall": { "mode": "quarantine" }
}
```

- `directory` must be an absolute local path. UNC paths, device paths, volume
  roots, and reparse points are rejected by the runtime.
- The directory must be below one of the server's `-managed-roots`. An empty
  managed-root list makes uninstall unavailable.
- Declaring only `directory` allows an authenticated administrator to inspect
  its existence, recent modification time, and disk usage. It does not allow
  uninstall.
- `lastModified` is the project directory's own modification time; SuperWisdom does
  not recursively compute the newest file timestamp.
- Disk usage is scanned in the background. The first management response can
  return `size.status = "scanning"`, and the panel polls until the scan finishes.
  A scan is limited to five minutes and a successful result is cached for ten
  minutes. `GET /api/services/{id}/management?refreshSize=1` requests a rescan;
  an existing cached value may be returned first while the rescan runs.
- Optional `management.logs.directory` declares a read-only log directory
  relative to `management.directory`:

  ```json
  "management": {
    "directory": "D:\\sample-app",
    "logs": { "directory": "logs" }
  }
  ```

  The relative path is required when `logs` is present. SuperWisdom rejects absolute,
  drive-letter, UNC/device, empty, `.`/`..`, and reparse-point paths. Omitting
  `logs` means the service has no log viewer. An authenticated administrator
  can call `GET /api/services/{id}/logs?file=<relative-path>`; the endpoint
  defaults to the newest supported file, preserves an explicit selection, and
  falls back to the newest file after rotation. It lists at most 200 regular
  `.log`, `.txt`, `.jsonl`, `.err`, or `.out` files to depth 3 and returns at
  most the final 300 lines within the final 512 KiB. Invalid UTF-8 is replaced
  with U+FFFD. v1 does not download, delete, search, or change encoding.
- `uninstall.mode` currently accepts only `quarantine`. The declared Windows
  service must not be in `-protected-services`; `SuperWisdom.Panel` is always
  protected.

Uninstall performs four fixed steps: stop the Windows service, move the
project directory to `<volume>\_superwisdom-retired\<id>-<UTC>`, delete the Windows
service, and archive the manifest in `C:\ProgramData\SuperWisdom\retired.d`. The
operation record is persisted in
`C:\ProgramData\SuperWisdom\state\uninstall.d` so the panel can recover from a
restart or offer a safe retry.

Uninstall itself never permanently deletes project files. Quarantined files are
kept for a fixed seven days from uninstall completion, then a background
retention worker permanently removes them through the same preflight and audit
pipeline used for manual deletion. The worker scans immediately at startup and
then hourly; hiding records in the panel does not pause server-side retention.
An authenticated administrator can also delete immediately by re-entering the
service ID. Permanent deletion is irreversible, does not use the Recycle Bin,
and requires control to be enabled.

Automatic cleanup records `trigger: "retention"` and audits as
`system:retention`. If the original directory, manifest, or Windows service
reappears, a path becomes unsafe, or quarantine state conflicts, the record is
left on disk as `retentionState: "blocked"` and rechecked on a later scan.
SuperWisdom removes its own `<id>.conf` nginx site during uninstall. DNS records,
certificates, firewall rules, other nginx locations, and any service data stored
outside `management.directory` remain the administrator's manual cleanup
responsibility.

### L5: approved local deployment

Developers can package a Windows service project on their workstation and push
the finished artifact to SuperWisdom using a separate `superwisdom-deploy/v1` descriptor.
The service manifest remains `schemaVersion: 1`; deployment metadata is not
added to the public catalogue.

- `swpctl package` validates `superwisdom.deploy.json`, runs the declared build on
  the development machine, and creates a sanitized zip. The uploaded
  `release.json` never contains the `build` command.
- `swpctl deploy` uploads the zip with a token scoped to one service ID.
  SuperWisdom only validates and stages the artifact; it does not approve or execute
  it automatically.
- An authenticated administrator reviews the pending job and approves it with
  the service ID and package SHA-256. Only then does SuperWisdom stop the service,
  back up declared data, switch the fixed application directory, update a
  controlled WinSW configuration, start the service, health-check it, publish
  the manifest, and roll back on failure.
- SuperWisdom never executes scripts or commands contained in an uploaded package.
  `build` commands run only on the development machine.
- Program releases, data backups, and pending packages are moved to retention
  directories rather than permanently deleted. The defaults are three program
  versions, two data backups when `backup.mode` is `copy`, and seven days for
  pending packages.
- An authenticated administrator can preview and run maintenance cleanup for
  one deployed service: permanently delete its `failed` and `needs-attention`
  deployment records, truncate its declared log files to zero bytes, and
  permanently delete old data backups and `*-rollback-current` snapshots while
  keeping the newest 1–10 normal backups (default 2). `_retained`, the current
  application directory, and live data directories are never removed. The
  request requires control to be enabled, the CSRF header, the typed service
  ID, and is written to the audit log.
- Deployment tokens are stored as SHA-256 hashes, expire after 90 days by
  default, can be revoked, and only the creating response shows the secret once.
- `service.environment` can persist up to 64 named process variables in the
  generated WinSW configuration. Values are validated and sorted for stable XML.
  Do not put secrets in the descriptor; point the service at a protected,
  persistent configuration file instead.
- SuperWisdom deployments declare `"logs": { "directory": "logs" }` in the generated
  manifest and inject the reserved `SWP_LOG_DIR` environment variable as
  `<install-root>\logs`. Projects should write UTF-8 text logs there and must not
  log passwords, tokens, or other secrets. They must not override
  `SWP_LOG_DIR` in `service.environment`; generated WinSW files should not be
  hand-edited.

The v1 boundary intentionally excludes GitHub integration, third-party
automatic deployment, automatic approval, SuperWisdom self-update, static sites, and
automatic DNS or certificate changes. When deployments declare `ingress`, the
host must be a single-label name under the server's configured
`-ingress-domain` (for example `service.panel.example.com` when the domain is
`panel.example.com`). SuperWisdom writes its own `<id>.conf` under the configured
sites directory after the health check, runs `nginx -t`, and reloads nginx. The
nginx main configuration must include that directory in advance; SuperWisdom never
edits it. DNS records and TLS certificates remain administrator-managed.

## Health endpoint guidance

- Return quickly, normally under one second.
- Return HTTP 200 only when the process can serve its main function.
- Do not require an authenticated session.
- Expose the endpoint on loopback when nginx is the only public entry point.
- Include dependencies in the decision only when the service cannot work
  without them.

## Suggested nginx boundary

Public hostnames are resolved by the routers and proxied by nginx on the SuperWisdom
host. Applications listen on loopback only:

```nginx
location / {
    proxy_pass http://127.0.0.1:32683;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
```

SuperWisdom panel itself should use the same pattern on its own loopback port.

## Security rules

- Control is disabled by default and requires an admin password plus audit log.
- Sessions are in memory, HttpOnly and SameSite=Strict; state-changing requests
  require `X-SuperWisdom-CSRF: 1`.
- The target must match `SuperWisdom.*`; other Windows services are rejected.
- Only `start`, `stop`, and `restart` are supported.
- Directory inspection requires an authenticated session. Uninstall also
  requires control to be enabled, a valid CSRF header, and the service ID,
  directory, and Windows service name shown in the confirmation page.
- Quarantine accepts only managed local paths, keeps the quarantine directory on
  the same volume as the project, and archives the manifest only after the
  service and directory steps succeed.
- Quarantine state, archived manifests, and the project quarantine root are
  restricted to `SYSTEM` and administrators.
- Quarantined records are hidden in the panel by default and can be shown with
  an administrator-only display toggle. Manual permanent deletion requires a
  fresh administrator session, CSRF protection, the exact service ID, and
  unchanged quarantine/archive snapshots. Automatic deletion uses the same
  safety checks and is audited as `system:retention`. Neither path uses the
  Recycle Bin, and completed deletion-job records are retained for 30 days for
  audit and troubleshooting.
- Health and icon URLs are constrained to HTTP(S) and reject embedded
  credentials.
- The log endpoint requires an authenticated administrator session. It never
  returns the project's absolute directory, follows reparse points, or reads
  outside the declared relative log directory.
- SuperWisdom panel does not provide a shell, script runner, Docker API or arbitrary
  command endpoint. It never executes scripts or custom uninstall hooks from a
  manifest.

## Versioning

This is contract version `1.10.0`. The version is served at
`/contract/v1/version`. Incompatible changes will be introduced under a new URL
namespace instead of silently changing v1 semantics.
