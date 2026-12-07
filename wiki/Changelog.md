# Changelog

## v0.18.5 (2026-12-07)
- **Memory in use is right again.** Unraid's API calls *used* the total minus the free memory, so it counted the file cache and the ZFS ARC too: Health showed 61 of 62 GB (98 %) on a NAS whose dashboard says 25 %. The gateway now uses total − available, in `GET /api/v1/system` (Health › Memory) and in the Unraid load history; the result matches Unraid's own dashboard.

## v0.18.4 (2026-12-07)
- **Security summary for dashboards:** `GET /api/sicurezza/riepilogo` returns score, level and the number of checks ok / warning / risk — the same evaluation as Settings › Security level, numbers only. It opens with a dedicated bearer token (`POSTURE_TOKEN`, best passed with `--env-file`): unset → 404, wrong token → 401 and a failed attempt for the lockout. Used by the Security section of the home Homepage.

## v0.18.3 (2026-12-06)
- **Security level in Settings** (admin): a score from 0 to 100 with high/medium/low, per-area scores and one row per check — what was found and what to do — computed from the real state of the gateway (configuration, HTTPS seen since start, security headers of the web UI page, mount table, `/config` permissions, process user, capabilities, no-new-privileges, cgroup memory limit, image age). Same method as the other home services. API: `GET /api/v1/security`. Texts in the seven languages of the web UI.
- **Strict Content-Security-Policy** on every response and on the web UI (`script-src 'self'; style-src 'self'`, no inline style: the transfer progress bar now sets its width through CSSOM).
- **Item index private**: `index.db` and its `-wal`/`-shm` files are set to 0600 at start (SQLite created them 0644).

## v0.18.2 (2026-12-06)
Security maintenance (audit of 5 Dec 2026); no functional changes.
- **Go 1.27 toolchain** (module `go 1.26.0`) instead of the unsupported 1.23: fixes the standard-library CVEs reported by Trivy, including CVE-2025-68121 (`crypto/tls`, critical).
- **`golang.org/x/crypto` v0.60.0** (was a 2020 snapshot pulled in by the SMB client, with 15 `ssh` CVEs) and `golang.org/x/sys` v0.50.0.
- **Image on Alpine 3.24**, pinned by digest, with `apk upgrade` at build time (musl `regcomp` fix).
- **Build pipeline**: every image is scanned by Trivy and published only without fixable HIGH/CRITICAL findings; a weekly rebuild (Sunday 04:00 UTC) republishes the latest tag with fresh base packages (`X.Y.Z`, `latest`, `X.Y.Z-rYYYYMMDD`); `main` and pull requests only build and scan. `latest` now moves only with a release, no longer on every push to `main`. Actions pinned by SHA, Dependabot for Go modules, Docker and Actions.
- **Unraid template hardened**: `--security-opt no-new-privileges:true --cap-drop ALL --cap-add SETUID --cap-add SETGID --memory=3g` (see [Security model](Security-Model)).

## v0.18.1 (2026-11-12)
Item index: requests no longer queue behind the background scan.
- **Subtree queries use the index.** Deleting or moving a directory (and overwriting or deleting a file through the API, which removes the old entry) looked up the descendants with `LIKE`, which SQLite cannot serve from the unique index on `items.path`: every call read the whole table. On a catalogue of 1.5 million items that is 3–4 s per call (12 Nov 2026), and since the index has a single connection, every listing and upload of every client waited behind it — for hours while the full scan removed thousands of thumbnails Immich had deleted. The queries now use a path range (`path >= 'p/' AND path < 'p0'`): 2–3 ms on the same database.
- **Moving a directory with non-ASCII characters** (e.g. `Città`) kept the wrong part of the descendants' paths (SQLite's `substr` counts characters, the code passed bytes): their ids were lost and clients re-downloaded them. Fixed.
- **Journal pruned every hour** (in batches of 5,000 rows, with a new index on `changes(ts)`), not only at the end of a full scan: a full scan that outlives its interval never reached the prune, and the journal grew to 4.8 million rows (2 GB database).
- **Warning when `/config` is on FUSE**: `index: database on a FUSE file system` is logged at start when the database sits on Unraid's `/mnt/user` (shfs), where every SQLite page read crosses FUSE. Map `/config` to the pool directly, e.g. `/mnt/cache/appdata/unraid-gateway`; the template now defaults to that.

## v0.18.0 (2026-10-22)
- **Notification channels configurable from the web UI** (Settings › Notifications, ADMIN key or administrator): Unraid notifications on/off with an optional ADMIN API key, e-mail (server, port, STARTTLS/TLS/none, user, password, from, to) and Telegram (bot token, chat id). Saved in `/config/notify.json` (mode 0600) and applied at once; the container variables (`NOTIFY_UNRAID`, `SMTP_*`, `TELEGRAM_*`) remain the defaults and are used again with *Back to the container variables*. Secrets never come back to the browser (a placeholder says they are set; leaving a field empty keeps the stored value). Every change is logged as an *Administration* event of the device that made it.
- **Send a test** is back, in the header of the Notifications card; the result (channels reached, errors) is shown under it.
- API: `GET`/`PUT`/`DELETE /api/v1/notify/settings`.
- The Notifications card spans the full width while open.

## v0.17.0 (2026-10-22)
Web UI, second review of 22 Oct (all nine items), plus the data they need.
- **Health page**: a fourth tab, opened also by the header dot. It holds the health level and reasons, four **donut charts** (checks ok/warning/error, devices by state, memory in use, shares mounted or read/write vs read-only), **Unraid load over time** (CPU % and memory %, sampled by the gateway every minute with the key remembered for the web UI, 24 h at 5-minute or 7 days at hourly resolution, in memory only), **traffic through the gateway** (bytes up/down and requests over 24 h / 7 / 30 / 90 days, every device summed, with today / week / month totals) and **System information**. Health and System information left *Settings*.
- New endpoints: `GET /api/v1/system/history?range=24h|7d` (CPU/memory samples; `sampling:false` when no key is remembered) and `GET /api/v1/metrics?range=…` (the per-device series summed for the devices the caller may see).
- **Settings**: *Notifications* is a flat card (title and configured channels, no disclosure, no *Send a test*); the long explanations of API keys, Notifications, Users and Devices moved behind **ⓘ info buttons** (click or hover); the HTTPS note of *For the apps* is an ⓘ next to the URL; the compact cards no longer stretch to the tallest neighbour.
- **Users**: clicking a **user name** opens a popup with that user's devices (cards, each opening the device detail); *Open* still leads to the full user page.
- **Files**: columns resize with **touch, pencil or mouse** (Pointer Events), the dividers are wider and drawn, widths are remembered per browser, a double tap on a divider resets the column; the table keeps its natural layout until the first resize, so *Modified* is not clipped any more.
- **Header**: the health dot stays top-right on one line also at iPad width (identity pill truncated with an ellipsis).
- Device detail: *Logins* renamed *Sign-ins* with a note that, since 0.16, one sign-in per device every 10 minutes is counted.

## v0.16.0 (2026-10-22)
Sync conflicts between two devices of the same user, and a sane Logins counter.
- **`GET /api/v1/fs/hash?path=…&algo=md5|sha256&quick=1`**: a content fingerprint of a file. *Quick* (default) hashes the first and last MiB plus the decimal size (files up to 2 MiB whole): cheap on a 4 GB video, enough to recognise the same file uploaded by two devices. `quick=0` hashes the whole file. Read access is checked like a download. Unraid Drive 1.5.1 computes the same fingerprint locally: when iPhone and iPad sync into the same Unraid folder, a file that exists on both sides with a different date but the same content is simply recorded as in sync, nothing is transferred and no conflict is raised.
- **Sync pairs carry their conflict policy** (`conflicts`: `newest`, `keepBoth`, `keepExisting`, `overwrite`, `ask`) and the **`hashCheck`** flag, sent by the app on `PUT /api/v1/syncs/{id}` and shown in the sync cards of the web UI (user and device detail) — so you can see from the gateway how each device of a user resolves a clash on the same folder.
- **Logins counter coalesced**: `Logins` on a device now advances at most once per 10 minutes (and on registration), in step with the *Sign-in* events of 0.15. The 515 "logins" of an iPhone File Provider that re-authenticated at every request are history, not sessions; the counter is not rewritten, it just stops inflating.

## v0.15.0 (2026-10-22)
Web UI reorganised after a review of the 0.14 screens (all twelve requests of 22 Oct), plus two gateway-side fixes.
- **Header**: the health pill is now a single **dot top-right** (green / yellow / red) with a short label; click it to open *Settings › Health*. Hovering still lists the reasons.
- **Status** keeps the four counters and the **Activity** panel only. Activity is a **collapsible card** with a **text filter** (device, user, IP, file) and the *live* switch in its header; the filter is reapplied at every 3-second refresh.
- **Health** and **System information** moved to *Settings* as collapsible cards (Health shows the dot and level in its header, the reasons and *All checks* inside).
- **Files**: **filter box** in the toolbar, **resizable columns** (drag the header dividers) and a new **Unraid path** column showing where each entry lives on the server (`/mnt/user/<share>/…`, the user-share path of the container's `/data/<share>`).
- **Settings** order: **Unraid API keys**, **Notifications** and **For the apps** at the top as three compact collapsible cards (closed by default; the apps' URL is visible in the header), then Health, System information, Appearance, Users, Devices.
- **Users** table has a filter box; **Devices** are **grouped per Unraid user** (devices registered with a bare API key form a last group) with a filter that hides empty groups.
- **User detail** and **device detail** now hide every other card (Appearance, API keys, Notifications, For the apps, Health, System, Users, Devices): only that user's or device's data is on screen; *Back* restores the page.
- **User log**: collapsible, with a **device filter**, an **event filter**, an **in-log search** and **pagination** (50 rows at a time, *Show more*; up to 500 events fetched once).
- **Connect** screen: the *Account name* field is clearly editable (hint and placeholder; it is only a label for the password manager).
- Device names sent as Latin-1 by older clients (the `·` separators arrived as `�`) are repaired on the gateway (`X-Unraid-Drive-Client` header), both for the activity table and for registrations.
- **Sign-in events coalesced**: the iPhone File Provider extension of Unraid Drive 1.5 build 45 re-authenticates at almost every request and filled the device log with one *Sign-in* every 3–6 seconds. The gateway now logs one sign-in per device every 10 minutes (the first after a registration is always logged); every sign-in still counts in the device's metrics and in the gateway log at info level. The app-side fix (reusing the session token in the extension) is tracked in the Unraid Drive backlog.
- Tests: `permissionDetail` resolves symlinks before comparing with the data root (the fsapi test failed on macOS, where the temp dir is `/var/folders → /private/var`).
- New translations (en, it; other languages fall back to English): filter and search placeholders, *Show more*, *All devices*, *All events*, *Unraid path*.

## v0.14.0 (2026-10-21)
- **Syncs registry** for Unraid Drive 1.5: the apps register every folder sync and backup they run (`PUT /api/v1/syncs/{id}`: kind folder / photos / downloads, local label, Unraid folder, direction, enabled) and report each run with the files that moved (`POST /api/v1/syncs/{id}/runs`); the gateway keeps the last run, counters and the last 100 files per pair in `/config/syncs.json`. A pair can be **paused on the gateway** (`PATCH /api/v1/syncs/{id} {"enabled": false}`, web UI switch, `gw syncs pause <id>`): the app's next report is refused with `sync_disabled` and the app shows the pair as paused until it is resumed here; the app cannot override a pause made on the gateway. Removing a device drops its syncs.
- **Users view** (web UI › Settings › Users, `GET /api/v1/users`, `gw profile`): one row per Unraid user (or API key) with registered devices — devices, syncs (and how many paused), last seen, data moved today, warnings. Open a user for its **devices** (cards with Remove), the **syncs of each device** with the pause/resume switch, last run and the list of files each pair moved (direction, bytes, outcome, conflicts), the **data moved over time** (totals and chart, all devices summed: `GET /api/v1/users/{name}/metrics`) and the **log** of every device merged (`GET /api/v1/users/{name}/log`). An admin (API-key-only or ADMIN session) sees every user; a user session sees itself.
- Device detail: the device's syncs with the same switch and file lists.
- Console: `gw syncs` (list, `pause|resume|rm <id>`), `gw profile [user]`; the API answers `?format=text` on `/syncs` and `/users` for them.
- Sync events (added, paused, resumed, removed, each run with its outcome) go into the device log shown in the web UI.
- `scripts/localtest.sh <dir>`: a throw-away local gateway on 127.0.0.1:8585 for web UI and API tests (copies the stored web UI key from the NAS).

## v0.13.0 (2026-10-14)
- **Health is about the gateway only.** `GET /api/v1/health` (and `gw health`) now reports the gateway's own checks — shares mounted (none → error) and writable, `/config` writable, user-auth prerequisites, notification channels, devices — plus two things the gateway depends on: the Unraid API answering (error) and the unraid-gateway container running (warning). Array state, disks and temperatures, parity, CPU/memory load and notifications are Unraid's business: they stay visible as information in the apps' dashboard and never colour the dot (rule shared with Unraid Drive 1.4.2).
- **Devices, redesigned** (web UI › Settings › Devices). One card per installation with an icon by kind (iPhone, iPad, Mac, Apple TV, Vision Pro, browser), the device name, OS and app build, the Unraid user, the last sync and a state dot (green: active today; grey: older or *old*; yellow: not seen for more than 30 days). Open a card for the **detail page**: facts (user, key, registered, last sync, IP, logins, state, id), **Data moved** — totals for today, the last 7 and 30 days (bytes down/up, requests, downloads/streams, uploads) and a bar chart per hour (24 h) or per day (7/30/90 days) — and the **Log** of the device: sign-ins (also refused ones), registration, revocation, removals it performed, interrupted uploads. **Remove** is on the detail page.
- **Per-device metrics**: the gateway counts, per registered device, requests and bytes uploaded/downloaded/streamed in hourly buckets kept for 90 days, plus the last 200 events, in `/config/metrics.json` (flushed every minute and at shutdown). New endpoints `GET /api/v1/devices/{id}/metrics?range=24h|7d|30d|90d` and `GET /api/v1/devices/{id}/log?limit=N` (a user sees its own devices; API-key-only and ADMIN sessions see all).
- **Remove stale devices**: `POST /api/v1/devices/prune {"days": N}` removes the devices not seen for N days (never the caller's own), closes their sessions and sends a notification listing them; in the web UI *Remove the devices not seen for 30/90/180/365 days*, in the console `gw devices prune <days>`. Removing a device also drops its metrics.
- Metrics are recorded by the authentication middleware (requests) and by the transfer tracker (bytes at the end of each stream, download or upload), with no extra work for the apps.

## v0.12.2 (2026-10-08)
- Health: Unraid's own notifications (unread warnings and alerts) no longer count — they concern the NAS, not the gateway or the apps. The dot stays green when only notifications are pending.

## v0.12.1 (2026-10-08)
- Loopback requests that carry credentials (a browser on the gateway host, curl with a key) are authenticated normally instead of being treated as the container console; the console principal now uses the key remembered for the web UI (`WEBUI_API_KEY` / `/config/webui.key`) when present, so `gw health` includes the Unraid checks and `/api/v1/system` works from the console too.

## v0.12.0 (2026-10-08)
- **Web UI reorganised like the apps** (Unraid Drive 1.4): three tabs — **Status**, **Files**, **Settings**. Status opens first with the **health** card (one dot, green / yellow / red, with the reasons and the full list of checks), the counters, **System information** (host, Unraid, kernel, boot time, processor, memory modules, mainboard, API version, GPU, network) and the activity tables. Settings gathers everything configurable in one place: appearance (language, theme — moved out of the header), devices, Unraid API keys, notifications, the URL for the apps and the GraphQL box. The last tab is remembered.
- **`GET /api/v1/health`**: the one-glance state shared with the apps' status dot — gateway checks (shares mounted and writable, `/config` writable, user-auth prerequisites, notification channels, devices) plus a live look at Unraid with the caller's key (array, disks and temperatures, parity, load, the gateway container, API reachability). `/healthz` is unchanged.
- **`GET /api/v1/system`**: Unraid's hardware and OS facts for the System information card (same fields the apps show in *System information*).
- Proxy: the server-side GraphQL helper is reused by the new endpoints; `fsapi` exposes the list of read/write shares the container cannot write to (it only logged a warning before).

## v0.11.0 (2026-09-12)
- **Unraid notifications out of the box.** The template maps the host folder `/tmp/notifications` (Unraid's notification spool) to `/unraid-notifications`; when that folder is present the gateway writes the notification file itself — exactly what Unraid's own `notify` script does — so a new or removed device shows up in the Unraid bell with **any** API key role. No ADMIN key, nothing to configure. The GraphQL `createNotification` mutation stays as fallback when the folder is not mapped (there it still needs an ADMIN key, and the error says so). `UNRAID_NOTIFY_DIR` overrides the folder. Unraid's external agents (e-mail, Pushover…) are not triggered by a spool file: use the gateway's SMTP/Telegram channels for that.
- The container entrypoint starts as root only to make the spool folder writable for user 99 (`chmod 1777 unread`), then drops to `nobody:users` with `su-exec` — file ownership on the shares is unchanged.
- Web UI › Notifications and `gw notify-test` show `unraid` when the spool is available and `unraid (api)` when only the API path is.

## v0.10.1 (2026-09-12)
- Notifications: when Unraid refuses to create a notification because the key is VIEWER, the test and the log now say so and what to do — *create an ADMIN key in Unraid (Settings › Management Access › API Keys) and set it as `NOTIFY_UNRAID_API_KEY` in the container settings (Show more settings…)* — instead of the bare "Forbidden resource".

## v0.10.0 (2026-09-12)
- **Web UI redesigned.** A dashboard with four counters (connected now, streams/transfers, registered devices, gateway version) and tabs — *Files*, *Activity*, *Devices*, *Notifications*, *API keys*, *Advanced* — instead of one long page. Tables scroll horizontally inside their card and the Device column keeps a sensible width (no more one-letter-per-line wrapping).
- **Theme**: system / light / dark switch in the header (remembered in the browser; follows `prefers-color-scheme` by default).
- **Languages**: system / English / Italiano / Español / Français / Deutsch / 简体中文 / العربية — the same seven as Unraid Drive — switch in the header, dates in the chosen locale, right-to-left layout for Arabic.
- **Password managers**: the login is a real form with an account-name field (default `unraid-gateway`, editable) and the API key as the password field (`autocomplete="current-password"`), so Safari/iCloud Keychain, Chrome and Firefox offer to save it and fill it next time; Chromium also gets it through the Credential Management API. Signing in as an Unraid user is a second, optional form (user + password, saved separately). The *Remember this key on the gateway* option is unchanged.

## v0.9.1 (2026-09-11)
- **Devices: reinstalled apps no longer pile up.** When a *new* device id registers with the same name and Unraid user as an existing entry (the same phone/TV/Mac after a reinstall, or the same person's new device), the older entry is marked **superseded** (`supersededBy`, `supersededAt` in `/config/devices.json` and in `GET /api/v1/devices`). The web UI shows it greyed as *old* with its last seen date, `gw devices` prints `OLD`; it can be removed safely. An old installation that signs in or talks to the gateway again is not old any more. The app version/build prefix of the name is ignored, so an update never counts as a new device. Unraid Drive 1.3 build 30 also remembers its device id in iCloud per hardware, so most reinstalls come back as the *same* device.
- Console `gw devices` explains the *old* flag.

## v0.9.0 (2026-09-11)
- **Device registry.** Unraid Drive (1.3 build 29+) registers each installation when the server is added or the user signs in again; the registry lives in `/config/devices.json`. The web UI card **Devices** and `gw devices` list them (name from `X-Unraid-Drive-Client`, Unraid user, key name, registered, last seen, IP, logins). **Remove** / **Remove all** (`gw devices rm <id>|all`) revoke: sessions are closed at once, the app gets `401 device_revoked`, drops its token and asks the user to sign in again — which registers the device anew. Login from an unregistered device without the explicit registration flag is refused (`403 device_not_registered`). Sessions opened with an Unraid user only see and remove their own devices; API-key-only and ADMIN sessions manage all. `DEVICE_REGISTRATION=off` disables the registry. Older app builds keep working (no device id, listed nowhere).
- **Notifications** for a new or removed device (and "all devices removed"): Unraid's own notifications (`NOTIFY_UNRAID`, default on, through the GraphQL `createNotification` mutation with the signing-in key or `NOTIFY_UNRAID_API_KEY`), e-mail (`SMTP_HOST/PORT/USER/PASSWORD/FROM/TO`, `SMTP_TLS` starttls|tls|none) and Telegram (`TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`). **Send a test** in the web UI or `gw notify-test`; `GET /api/v1/notify/channels`.
- **Unraid API keys from the web UI** (the session's key must have the ADMIN role — Unraid enforces it): list, create (name + role), delete, **Rotate** (creates a replacement, optionally remembers it for the web UI and deletes the old one; the new key is shown once). `GET/POST /api/v1/keys`, `DELETE /api/v1/keys/{id}`, `POST /api/v1/keys/rotate`.
- Console walkthrough rewritten (`gw`): what the gateway is, how access works, all commands, where files live, common log lines, updates.

## v0.8.0 (2026-09-11)
- **Stored API key for the web UI.** Two ways: the `WEBUI_API_KEY` container variable (masked in the template), or tick **Remember this key on the gateway** when you log in — the key goes to `WEBUI_API_KEY_FILE` (default `/config/webui.key`, mode 0600, so it survives container updates as long as /config is mapped). The login card then offers **Connect with the key stored on this gateway**; the Unraid user and password, when you use them, are still typed. **Forget stored key** in the header deletes the file. `GET /api/v1/auth/stored-key` tells the UI what is available; `POST /api/v1/auth/login {"useStoredKey": true}` uses it; `POST/DELETE /api/v1/auth/remember` store/forget it. Security: anyone who can open the web UI can use the stored key, so this is for a LAN-only or Cloudflare-Access-protected gateway.
- Console: **`gw activity`** prints who is connected (device, user, IP, since/last seen, requests, last file), what is streaming or uploading (with bytes, percent and elapsed time) and the recent transfers; `gw activity -w` refreshes every 3 s. Behind it, `GET /api/v1/activity?format=text` renders plain text, and requests from the container's own loopback address are served without a token (the raw socket address is checked, never proxy headers). The web UI login card now says what you get after connecting.

## v0.7.0 (2026-09-11)
- **Activity panel** in the web UI (after login): *Connected devices* — one row per session or API key + IP with device (the apps send `X-Unraid-Drive-Client: Unraid Drive 1.3 (28) · iPhone 17 Pro · iOS 26 · App/File Provider`; browsers and older builds show their User-Agent), Unraid user, IP, since / last seen, request count, last file touched; *Streams and transfers in progress* — downloads, streams (Range requests, media tickets) and uploads with file, who, progress bar, bytes, speed and elapsed time; *Recent transfers* (last 50). Refreshes every 3 s (toggle "live").
- `GET /api/v1/activity` returns the same data as JSON. Scope: a session opened with an Unraid user sees only that user's rows; API-key-only sessions and keys with the ADMIN role see everyone. Nothing is persisted: idle clients disappear 30 minutes after their last request, and a restart clears the lists.
- Transfers are counted at the byte level (response writer / request body wrappers), so progress is real, not estimated.

## v0.6.0 (2026-09-11)
- **Media tickets.** `POST /api/v1/fs/ticket {"path": "/media/movie.mkv", "ttl": "2h"}` (normal authentication, read access checked) answers `{"ticket", "url": "/media/<ticket>", "expiresAt"}`. `GET|HEAD /media/<ticket>` streams that one file with ETag and Range support and needs no header: it is how Unraid Drive on Apple TV feeds libmpv, and it works for VLC or a browser too. Tickets are HMAC-SHA256 signed with a per-process random secret (they expire on restart), bound to the file, default TTL 8 h, maximum 24 h. Nothing secret is in the URL; a leaked ticket gives read access to that single file until it expires. Behind Cloudflare Access the `/media/*` path must be excluded from the Access policy for header-less players (or use the gateway on the LAN).

## v0.5.5 (2026-09-11)
- Files and folders created through the gateway get Unraid's standard permissions: owner `nobody:users`, mode `0777` for folders and `0666` for files (what Tools › New Permissions sets). The process now runs with umask 0; before, the container umask reduced them to `0755`/`0644`, which locked other Unraid users (over SMB) and other containers out of files created from the app.
- A `403 permission denied` now explains itself: the folder the gateway could not write, its owner and mode, and the fix (`Tools › New Permissions` on the share, or `chmod -R ugo+rwX`). Typical cause: folders created over SSH, rsync or by another container as a different user with a 755 mode. The same message is logged at `WARN`.
- Start-up warns for every read-write share the gateway account cannot write to.

## v0.5.2 (2026-09-09)
- New icon (artwork by the author, light and dark versions in `assets/`); the web UI uses the dark one.

## v0.5.1 (2026-09-09)
- First catalogue scan no longer writes a journal row per file (the database stays small; a 420,000-entry tree took 330 MB before, a few tens of MB now). Delete `/config/index.db` once after upgrading from 0.5.0 to rebuild it lean.

## v0.5.0 (2026-09-09)
- Persistent item index (SQLite, `INDEX_DB`, mount `/config`): stable ids on every entry (`id`, `parentId`), change journal served by `GET /fs/changes?seq=`, `GET /fs/item?id=`, background scanner (`INDEX_DIR_SCAN` 5m, `INDEX_FULL_SCAN` 6h), write-through from every API write, on-demand reconcile on listings. The legacy mtime feed stays for older clients.
- Template: new `/config` path and index settings; `<Changes>`/`<Date>` for Community Applications.

## 2026-09-09
- Homebrew formula `sidimam/tap/unraid-gateway` (builds v0.4.0 from source, `brew services` unit).
- Community Applications listing prepared: template `<Changes>`/`<Date>`, submission notes in `docs/community-applications.md`.
- Documented that Appdata Backup restarts the container nightly unless the container is skipped in the plugin.

## v0.4.0 — 2026-09-08
- Readable logs by default: startup banner with the effective configuration, one aligned line per event with method, endpoint, status, duration, file touched, user and IP; explicit login messages; health checks hidden. `LOG_FORMAT`, `LOG_LEVEL`, `LOG_HEALTHCHECKS`.
- Console walkthrough: the container's Console opens with a guided status check; `gw status|shares|users|login|key|env|help`.

## v0.3.2 — 2026-09-08
- Shares are the real mount points under the data root (from `/proc/self/mountinfo`): directories left behind in the root volume after a mapping was removed no longer show up as shares, and paths into them return 404.

## v0.3.0 — 2026-09-08
- Per-user access: optional (or required) Unraid username + password on login, verified against Unraid's SMB service; per-share permissions derived from Unraid's generated Samba configuration (public/secure/private, read/write lists) and enforced on every endpoint; guest-mapped logins rejected via a share probe. Login/session responses report `user` and `shares`.
- New settings `USER_AUTH`, `UNRAID_SMB_ADDR`, `SHARES_CONFIG`; template mounts `/etc/samba/smb-shares.conf` read-only.
- Web UI: optional user/password fields, read-only badge on shares.
- First external dependency: `github.com/hirochachacha/go-smb2` (pure Go SMB2 client).

## v0.2.1 — 2026-09-08
- Share roots are immutable: rename/move/replace/delete of `/data/<share>` and creation at root level return 403.
- Writes into a share that does not exist return 404 instead of creating a top-level directory.
- Web UI hides rename/delete at root level.

## v0.2.0 — 2026-09-08
- Embedded web UI: login, browse, upload with progress, download, rename, delete, GraphQL playground.
- README walkthrough (API key creation, curl examples).

## v0.1.0 — 2026-09-08
- Paginated change feed (`after` / `next` / `cursor`), `CHANGES_DEADLINE`.
- `EROFS` → 403 *share is mounted read-only*, `ENOSPC` → 507.

## Initial release — 2026-09-08
- Unraid API-key login with session tokens and per-IP lockout.
- File API: list, stat, streaming download with Range, atomic PUT, resumable uploads, mkdir/move/copy/delete, change feed.
- GraphQL proxy. Dockerfile (alpine, `nobody:users`), Unraid template, GitHub Actions multi-arch build to GHCR.
