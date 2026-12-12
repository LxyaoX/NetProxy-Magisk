# Changelog

This page lists stable releases published on GitHub Releases, newest first. Nightly Pre-releases are not included.
Earlier releases are documented in the [Chinese changelog](/changelog).

## Version 8.8.3 (2026-12-12)

### Flashing & Packaging Fix

- Switched module ZIP compression from `XZ` (method 95) to universal standard `Deflate` (`-mm=Deflate -mx=9`) and added `unzip -tq` verification in CI, fixing `unzip: corrupted data / inflate error` when flashing on KernelSU, FinaSU, Magisk, and APatch BusyBox `unzip`.

### Full-Repo Security Hardening & Bug Fixes

- **Native Backend (Go)**: Eliminated the Worker PID lock TOCTOU window using atomic populated-directory rename; added missing `fsync` before atomic renames across config writes, rollbacks, and service/Wi-Fi state files; ensured direct subscription fetches (`update_via_proxy: "never"` and direct fallback) ignore environment proxy variables; preferred `/system/bin/cmd` on Android.
- **Android Manager & Platform Helper**: Fixed `IllegalAccessException` on Android 8–9 (API 26–28) when constructing `ContentProviderClient` via reflection; handled `null` `UserInfo.name` and per-package `getApplicationLabel` failures during multi-user app listing; fixed auto-start toggle lockup after a failed save and stale `AppIcon` cache keys; validated subscription/icon URL path segments; restored Brazilian Portuguese (`pt-rBR`) resource packaging.
- **Module Scripts**: Added POSIX single-quote escaping (`sh_quote`) for all `su -c` paths in `service.sh`, `action.sh`, and `customize.sh`; added `${TMPDIR:-/dev/tmp}` fallback, preserved caller `umask`, ran `api init` before `set_permissions` for proper SELinux labeling, and printed `api.log`/`check.log` on install failure.
- **CI & Cleanup**: Scoped workflow permissions, removed direct expression interpolation in `run:` blocks, fixed OkHttp release URL and subpath Actions regex, and removed dead code along with 88 unused localized string entries.

## Version 8.8.2 (2026-12-12)

### Core & Rules

- Updated sing-box to `v1.15.0-alpha.18-reF1nd` across the bundled Android `arm64` binary, editor schema, and Go daemon dependencies.
- Updated bundled rule-sets: `Ads_AWAvenue.json`, `geoip/cn.srs`, `geosite/category-ads-all.srs`, `geosite/category-ai-!cn.srs`, and `geosite/geolocation-!cn.srs`.
- Enabled proxy-side AAAA suppression in the default DNS config (`type: predefined` returning empty `NOERROR`), preventing stalls on dual-stack domains (such as `.org`) when proxy outbounds lack IPv6.

### UI & Performance

- Updated Miuix to `0.9.5-rc06` and aligned all screens with Miuix 0.9.5 / HyperOS 3 aesthetics: unified `24.dp` squircle cards, capsule status pills, rounder node cards, animated subscription usage bars, rounded Settings icon tiles, Android 13+ live glass blur tabs on Logs, and smooth selection transitions.
- Optimized dashboard chart drawing (Draw-phase interpolation with reused `Path`/`Brush`), stable list/grid keys & `contentType`, lazy raw log rendering, SSE byte accounting, and native CPU/event-stream hot paths; added `lmkd` protection and raised file descriptor limits for `sing-box`.

### Fixes & Security

- Hardened diagnostic export and log reading against symlinks, expanded redaction rules, and tightened subscription/proxy URL validation.
- Fixed automatic recovery from corrupted credentials, zombie process reaping, `int64` overflow in timeout/interval conversions, ColorOS BPF syscall pointer liveness, spaced outbound tag log parsing, and additional edge cases.

### Installer

- The installer now keeps a copy of the bundled config templates before user data is copied over: a cleared `config/module.json`, `config/inbound/inbound.json` or main config (0 bytes or whitespace only) is restored from them, so the config check no longer aborts the install and forces a reboot. Invalid but non-empty content is still kept and reported.
- Every hot-update failure point now writes a `module.update` entry to `logs/service.log`, so the reason is visible after the installer finishes instead of only "reboot to apply".

- Flashing the module now always installs or updates the manager without asking, and no longer offers a skip option, so unattended flashes never wait for a key press.
- Module authors are Fanju and Lxyao again.

### Updates

- Pre-release changelogs are published as a plain Markdown asset, so root managers no longer render the HTML of the `releases/tag` page.

### Performance

- The management API now starts before waiting for `sys.boot_completed`, so the manager connects immediately after boot instead of showing a disconnected state while the system is still starting.
- The built-in editor schema is cached per process and warmed on a background thread, removing the 544 KB JSON parse on every editor entry.
- The events hub now resynchronizes state files every 5 seconds instead of every second, while file events still drive updates immediately.
- Dashboard uptime is rendered per second inside the card, so the whole page state is no longer copied and every list item recomposed each second.
- The log screen loads 200 lines first and appends on demand up to 800, instead of parsing the whole tail at once.
- The About page animated background only runs while the page is resumed and stops when the app goes to the background.

### Manager

- Module connectivity is probed once when the app comes to the foreground: a failing probe is retried briefly, then backed off for a bounded window of about 29 seconds, and nothing is polled once the module is reachable. A backend restart, config apply or credential redelivery still recovers automatically instead of requiring a manual reconnect.
- When stored credentials no longer match the backend, the manager silently obtains a fresh delivery, so the dashboard no longer sits on the connection-failure card.

### Inbound

- The default local data plane is now `cgroup`; shared networks keep `socket_assign`. An omitted `data_plane` is projected per path and written explicitly to the runtime config.
- Data plane option labels drop the "recommended"/"compatibility" suffixes, so all three values show their native names.
- Removed the TUN inbound backend together with its manager form, backend switching flow, `inbound/tun` config partition, CLI target, tests and documentation. The managed inbound is now eBPF only.
- A cleared or deleted `inbound.json` is rebuilt from the bundled factory config instead of leaving the manager stuck on the "inbound must be a JSON object" error. Content that is invalid but non-empty is kept as-is and still reported, so it can be repaired by hand.
- `backend` in `inbound.json` accepts only `ebpf`. A `tun` partition written by an older version is dropped on read, so no manual cleanup is needed after upgrading.

## Version 8.8.0 (2026-12-08)

### Core

- Updated to sing-box `v1.15.0-alpha.17-reF1nd`, following the upstream fork commits of quic-go, sing-anytls, sing-snell and sing-tun.
- Removed `auto_redirect_tproxy_mark`, which upstream no longer accepts. Delete the field from custom configurations that still carry it.
- Synced the December geosite and geolocation rule updates.

### Routing

- Custom routing rules can specify where they are inserted. The editor derives a default priority from the rule purpose; on conflict it keeps the conditions and policy group and asks for a new position without reordering existing rules.
- App matching entries moved to the end of the rule list, matching the order actually written to the configuration.

### Manager

- The manager is now signed with a fixed test key, so later builds can be installed over the previous one. Devices still running the old signature must uninstall the manager first; module data is unaffected.
- Build toolchain and Miuix moved to 0.9.5-rc05, with the official symbol icon set. Layout and workflows are unchanged.

### Updates and docs

- The in-module update check now points to this repository's nightly channel. Version names include the build number, for example `v8.8.0-1180`.
- The documentation site moved to GitHub Pages (https://lxyaox.github.io/NetProxy-Magisk/). Repository, docs and About page now credit LxyaoX.
- Go and docs dependencies updated; Android dependencies and the build toolchain are current.

### Upgrade notes

- Upgrading from 8.7.x can keep existing data.
- The manager signature changed. If an in-place install is rejected, uninstall the old manager and install the package shipped with the module.
- Remove `auto_redirect_tproxy_mark` from custom configurations before saving.

* * *

