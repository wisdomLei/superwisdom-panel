# SuperWisdom Service Contract v2

This package defines the v2 registration contract between a project and
SuperWisdom panel. The JSON manifest is still the source of truth: SuperWisdom
does not scan ports and never runs a command supplied by a manifest.

v1 (`/contract/v1`) remains frozen and is still accepted. New manifests should
use v2. The only incompatible change in v2 is the `control` block: it can now
declare a Windows service, a Linux systemd unit, or both in one file.

## Publishing

1. Copy `template.json` and set a stable lowercase `id`.
2. Publish the file as `<id>.json` in the services directory
   (`C:\ProgramData\SuperWisdom\services.d` on Windows,
   `/etc/superwisdom/services.d` on Linux).
3. Keep the filename and `id` identical.
4. Use `swpctl validate` before publishing and `swpctl publish` to install it.

Unknown fields are rejected so typos cannot silently change behavior.

## Capability levels

L1 (catalogue only) and L2 (health check) are unchanged from v1.

### L3: platform service control

```json
"control": {
  "type": "service",
  "actions": ["start", "stop", "restart"],
  "windows": { "service": "SuperWisdom.SampleApp" },
  "linux":   { "unit": "superwisdom-sample-app.service" }
}
```

Rules:

- `type` is `none` or `service`. v1's `windows-service` is not valid in v2.
- `actions` is required when `type` is `service` and may only contain `start`,
  `stop`, and `restart`.
- `windows` and `linux` are optional individually, but at least one is required
  for `type: service`.
- `windows` accepts only `service` and must match
  `^SuperWisdom\.[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`.
- `linux` accepts only `unit` and must match
  `^superwisdom-[a-z0-9][a-z0-9._-]{0,63}\.service$`.
- The panel resolves the control target for the platform it runs on: Windows
  uses `windows.service`, Linux uses `linux.unit`. If the manifest does not
  declare the running platform (or a v1 manifest is loaded on Linux), control
  is shown as unavailable instead of failing the catalogue.

SuperWisdom calls only fixed platform operations: Windows Service Control
Manager, or `systemctl start|stop|restart` on Linux. It never executes a
manifest-provided script.

### L4: managed directory and uninstall

`management` keeps the v1 shape and remains valid only when `control.type` is
`service` (v2) or `windows-service` (v1). It describes a project directory for
inspection and quarantine uninstall.

`management.directory` must be an absolute local path for the target platform:

- Windows: a drive-qualified path such as `D:\\apps\\service`. UNC/device
  paths, drive-relative paths, and volume roots are rejected.
- Linux: an absolute POSIX path such as `/opt/service`. `/` itself, `//`
  network-style paths, empty segments, and `.` or `..` segments are rejected.

The same manifest may be published on both platforms only when the directory is
valid on the platform where the panel runs; replace the example path
accordingly.

### L5: approved local deployment

The deployment descriptor `superwisdom-deploy/v1` is unchanged in this release.
Platform-specific deployment fields are planned for a later contract revision;
`superwisdom.deploy.schema.json` and `superwisdom.deploy.template.json` are
currently identical to v1.

## Security rules

- Control is disabled by default and requires an admin password plus an audit
  log.
- Only `start`, `stop`, and `restart` are supported.
- Windows targets must match `SuperWisdom.*`; Linux units must match
  `superwisdom-*.service`.
- SuperWisdom never provides a shell, script runner, or arbitrary command
  endpoint.

## Versioning

This is contract version `2.0.0`, served at `/contract/v2/version`. v1 stays
available at `/contract/v1` with version `1.10.0`.
