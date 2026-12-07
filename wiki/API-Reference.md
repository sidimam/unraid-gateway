# API reference

Base path: `/api/v1`. All responses are JSON unless noted; errors are `{"error":"message"}` with a meaningful status. Paths are absolute, `/`-separated, relative to the data root: `/documents/Invoices/2026-01.pdf`. The first component is a share.

## Authentication

```http
POST /api/v1/auth/login
Content-Type: application/json
{"apiKey":"<unraid api key>","username":"sdimambro","password":"…"}
```
`username`/`password` are optional unless the gateway runs with `USER_AUTH=required`; with `USER_AUTH=off` they are ignored.
```json
{"token":"…","expiresAt":"2026-09-09T02:00:00Z","identity":{"name":"unraid gateway","roles":["VIEWER"]},
 "readOnly":false,"version":"v0.3.0","userAuth":"optional",
 "user":"sdimambro","shares":{"documents":"rw","media":"ro"}}
```
`user` and `shares` are present only when a username was given. `shares` maps every share the user may see to `rw` or `ro`, derived from Unraid's share security. Shares the user may not read are hidden: listing them returns `404`; writing into `ro` shares returns `403 this share is read-only for your user`. Failed user logins count towards the per-IP lockout.

Then send `Authorization: Bearer <token>`. Alternatively send `x-api-key: <unraid api key>` on each request; validations are cached for five minutes. `401` means the token expired (log in again), `429` means the client IP is locked out.

| Method | Path | |
|---|---|---|
| `POST` | `/auth/logout` | invalidates the token |
| `GET` | `/auth/session` | identity and `readOnly` |
| `GET` | `/info` | version, `readOnly`, identity, feature list |
| `GET` | `/healthz` (no auth) | `{"status":"ok","version":"…"}` |

## Entries

Since 0.5 every entry also carries `id` (stable across renames, moves and restarts) and `parentId` (`root` for shares). `GET /fs/item?id=<id>` returns the current entry for an id; `GET /fs/changes?seq=<n>` is the id-based journal (see Change Feed).

```json
{"name":"IMG_0001.HEIC","path":"/media/Photos/IMG_0001.HEIC","type":"file","size":2345678,
 "mtime":"2026-09-08T14:03:11.120Z","etag":"\"23cace-1856f2c0a3b1c2d0\"","mode":"-rw-rw-r--"}
```

`type` is `file` or `dir`. `etag` is derived from size and mtime; it is also sent as the `ETag` header on `stat`, `content` and `PUT`.

## Files

| Method | Path | Notes |
|---|---|---|
| `GET` | `/fs/list?path=&hidden=1` | Directory listing, directories first, case-insensitive order. Dot-files hidden unless `hidden=1`. Response has the directory `etag`/`mtime` and `entries`. |
| `GET` | `/fs/stat?path=` | One entry. |
| `GET` / `HEAD` | `/fs/content?path=&download=1` | Streams the file. Supports `Range`, `If-None-Match`, `If-Range`, `If-Modified-Since`. `download=1` adds `Content-Disposition: attachment`. |
| `PUT` | `/fs/content?path=&overwrite=false` | Whole-file upload; body is the content. Written to a temp sibling then renamed atomically. `201` created / `200` replaced. Headers: `If-Match: <etag>` for optimistic locking (`412` on mismatch), `X-Mtime: <RFC 3339>` to preserve the client's modification time. `409` if the target is a directory or exists with `overwrite=false`. |
| `POST` | `/fs/mkdir` | `{"path":"/share/a/b","parents":true}` → `201` entry. |
| `POST` | `/fs/move` | `{"from":"/a/x","to":"/b/x","overwrite":false}` → `200` entry. Falls back to copy+delete across devices. |
| `POST` | `/fs/copy` | same body → `201` entry. Recursive. |
| `POST` | `/fs/delete` | `{"path":"/a/x","recursive":false}` → `204`. Non-empty directory without `recursive` → `409`. |
| `GET` | `/fs/changes?path=&since=&after=&cursor=&limit=` | Change feed, see [Change feed and sync](Change-Feed). |

### Status codes

| Code | Meaning |
|---|---|
| `400` | invalid path, destination inside source, bad parameters |
| `403` | read-only gateway or share, share root mutation (shares cannot be renamed/moved/deleted, nothing can be created at root), permission denied |
| `404` | not found; also *share not found* when the first path component is not a mounted share |
| `409` | exists / not empty / directory conflicts / upload offset mismatch |
| `412` | `If-Match` mismatch |
| `507` | no space left on the share |

## Content fingerprint (0.16+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/fs/hash?path=…&algo=md5\|sha256&quick=1` | `{path, size, mtime, etag, algo, quick, hash}`. `quick=1` (default): hash of the first 1 MiB + last 1 MiB + decimal size, files ≤ 2 MiB whole; `quick=0`: whole file. Read access required. Used by the apps' sync engine to tell "same content, different dates" from a real conflict. |

## Resumable uploads

For large files and unreliable links. The temp file lives next to the destination, so commit is an atomic rename.

```http
POST   /fs/uploads                       {"path":"/media/clip.mov","size":734003200,"overwrite":false}
       → 201 {"id":"…","path":"…","offset":0,"expiresAt":"…"}      (header Upload-Offset: 0)
PATCH  /fs/uploads/{id}                  Upload-Offset: <current offset>   body: bytes
       → 204, Upload-Offset: <new offset>
HEAD   /fs/uploads/{id}                  → Upload-Offset: <current offset>   (resume after a drop)
POST   /fs/uploads/{id}/commit           X-Mtime: <RFC 3339, optional>       → 201 entry
DELETE /fs/uploads/{id}                  → 204 (abort)
```

A `PATCH` with the wrong `Upload-Offset` returns `409` and the correct offset in the header. Two concurrent `PATCH`es on the same upload return `409 upload busy`. If `size` was given, commit refuses (`400`) until all bytes arrived. Sessions expire after `UPLOAD_TTL`.

## GraphQL proxy

```http
POST /api/v1/graphql
Authorization: Bearer <token>
{"query":"{ array { state } shares { name free used } }"}
```

Forwarded verbatim to `UNRAID_URL/graphql` with the session's `x-api-key`; the response is returned unchanged. What you can query depends on the key's Unraid role. Introspection is disabled by Unraid; the fields below were validated on Unraid 7.3 / unraid-api 4.37 with a `VIEWER` key:

```graphql
{ array { state capacity { kilobytes { free used total } } disks { name status temp fsSize fsFree } parityCheckStatus { status progress running } }
  shares { name free used comment }
  docker { containers { id names state image autoStart isUpdateAvailable webUiUrl iconUrl } }
  info { os { hostname uptime release } cpu { brand cores threads } }
  notifications { overview { unread { total warning alert } } }
  metrics { cpu { percentTotal } memory { percentTotal used total } } }
```

## curl cheat sheet

```bash
GW=https://gw.example.com
TOKEN=$(curl -s -X POST $GW/api/v1/auth/login -H 'Content-Type: application/json' \
          -d '{"apiKey":"'"$KEY"'"}' | jq -r .token)
H="Authorization: Bearer $TOKEN"
curl -s "$GW/api/v1/fs/list?path=/documents" -H "$H" | jq .
curl -s -T ./file.pdf "$GW/api/v1/fs/content?path=/documents/file.pdf" -H "$H"
curl -s "$GW/api/v1/fs/content?path=/documents/file.pdf" -H "$H" -o file.pdf
curl -s -X POST $GW/api/v1/fs/mkdir -H "$H" -d '{"path":"/documents/New"}'
curl -s "$GW/api/v1/fs/changes?path=/documents&since=0" -H "$H" | jq '{cursor,truncated,next,dirs:(.dirs|length),files:(.files|length)}'
```

## Media tickets (0.6+)

| Method | Path | Notes |
|---|---|---|
| `POST` | `/api/v1/fs/ticket` | Body `{"path": "/share/file", "ttl": "8h"}` (ttl optional, max 24h). Needs read access. Returns `{"ticket", "url": "/media/<ticket>", "path", "expiresAt"}`. |
| `GET`/`HEAD` | `/media/<ticket>` | Public: the ticket is the credential. Streams the file with `Accept-Ranges`, `ETag`, `Content-Type` by extension. 403 for a bad or expired ticket. |

Tickets are HMAC-SHA256 signed tokens (`base64url(payload).base64url(signature)`) bound to one path and an expiry, with a random per-process secret: a gateway restart invalidates them. Use them for players that cannot set headers (libmpv, VLC, `<video>`).

## Activity (0.7+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/activity` | `{now, scope: "all"|"user", clients: [{clientId, user, key, ip, agent, firstSeen, lastSeen, requests, lastPath, lastPathAt, active}], active: [{id, kind: download|stream|upload, path, size, bytes, started, range, user, key, ip, agent}], recent: [… + ended], idleAfter}`. Sessions opened with an Unraid user only see their own rows unless the API key has the ADMIN role. |

`?format=text` renders the same as plain text (used by `gw activity`); requests from the container's loopback address need no token. Clients identify themselves with `X-Unraid-Drive-Client` (free text, shown as the device); without it the User-Agent is shown.

## Health and system (0.12+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/health` | One-glance state, the same the apps' dot shows: `{status, version, level: "ok"|"warning"|"error", reasons: [...], checks: [{name, level, detail}]}`. Only what concerns the gateway (0.13): shares mounted (none → error), read/write shares the container cannot write to (warning), `/config` writable, user auth prerequisites, notification channels, registered devices; with the caller's key, the Unraid API answering (unreachable → error) and the unraid-gateway container running (not running → warning). Unraid's own state (array, disks, parity, load, notifications) is never part of it. Authenticated; `/healthz` stays the public liveness probe with `status` and `version` only. |
| `GET` | `/api/v1/system` | Unraid's hardware and OS facts as returned by its API (`info { os cpu memory.layout baseboard system versions devices.gpu networkInterfaces }` plus `metrics.memory`): drives the web UI's *System information* card; the apps query the same fields through the GraphQL proxy. 502 with Unraid's message when the API cannot be reached. |

## Syncs and users (0.14+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/syncs` | The pairs the caller may see: its own device's by default; `?all=1`, `?device=ID`, `?user=NAME`; `?format=text`. |
| `PUT` | `/api/v1/syncs/{id}` | Creates/updates a pair of the calling device: `{kind: folder\|photos\|downloads, localLabel, remotePath, mode: up\|down\|both, enabled, conflicts: newest\|keepBoth\|keepExisting\|overwrite\|ask, hashCheck: bool}` (the last two since 0.16, shown in the web UI). |
| `PATCH` | `/api/v1/syncs/{id}` | `{"enabled": true\|false}` — pause/resume on the gateway (web UI / console / owning app). |
| `DELETE` | `/api/v1/syncs/{id}` | Removes the pair. |
| `POST` | `/api/v1/syncs/{id}/runs` | The owning device reports a run: `{run: {...}, files: [...]}` → stored pair; `409 sync_disabled` when the pair is paused on the gateway. |
| `GET` | `/api/v1/users` | Users (or API keys) with registered devices: devices, syncs, pausedSyncs, lastSeen, today totals, warnings. Admins see all, a user itself. `?format=text`. |
| `GET` | `/api/v1/users/{name}` | Devices, syncs (with recent files) and today/week/month totals of one user. `?format=text`. |
| `GET` | `/api/v1/users/{name}/metrics?range=` | The user's devices summed over time (same shape as the device metrics). |
| `GET` | `/api/v1/users/{name}/log?limit=` | Merged events of the user's devices with `deviceId`/`deviceName`. |

See [Devices, notifications and API keys › Users and syncs](Devices-Notifications-and-API-Keys#users-and-syncs-014).

## Devices: metrics, log, prune (0.13+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/devices/{id}/metrics?range=24h\|7d\|30d\|90d` | What the device moved over time: `{series: [{t, requests, up, down, streams, uploads, downloads}], step ("1h0m0s" for 24h, "24h0m0s" otherwise), today, week, month (totals), lastActivity}`. Hourly buckets, 90 days kept. A user session sees only its own devices; API-key-only and ADMIN sessions see all. |
| `GET` | `/api/v1/devices/{id}/log?limit=N` | The device's last events, newest first (≤ 200 kept): `{events: [{time, kind: login\|register\|revoked\|transfer\|admin, detail, level: info\|warning\|error}]}`. Same visibility rule. |
| `POST` | `/api/v1/devices/prune` | `{"days": N}` → `{"removed": [names]}`: removes the devices not seen for N days (never the caller's), closes their sessions, drops their metrics and sends a notification. API-key-only or ADMIN sessions. |

The registry itself (`GET /api/v1/devices`, `DELETE /api/v1/devices/{id}`, `DELETE /api/v1/devices`) is described in [Devices, notifications and API keys](Devices-Notifications-and-API-Keys).

## Notification settings (0.18+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/notify/settings` | Admin. Current channels with secrets masked (`has*` flags), `source`: env or file. |
| `PUT` | `/api/v1/notify/settings` | Admin. `{unraidEnabled, unraidApiKey, smtpHost, smtpPort, smtpTls, smtpUser, smtpPassword, smtpFrom, smtpTo, telegramToken, telegramChatId}` → saved in `/config/notify.json`, applied immediately; an empty or masked secret keeps the stored one. |
| `DELETE` | `/api/v1/notify/settings` | Admin. Removes the file and returns to the container variables. |

## Security level (0.18.3+)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/security` | Admin. `{score, level: high/medium/low, areas: [{area, score}], counts: {ok, warn, risk}, checks: [{area, id, state: ok/warn/risk, weight, params}], at}`. Checks carry an id and parameters, not text (the web UI words them in its seven languages). Ids: `https`, `userauth`, `lockout`, `session`, `devices`, `webuikey`, `headers` (access); `shares`, `config`, `unraid` (data); `user`, `privileges`, `memory`, `image` (container). A fact that cannot be read leaves its check out. |
| `GET` | `/api/sicurezza/riepilogo` | 0.18.4. Not a session API: `Authorization: Bearer <POSTURE_TOKEN>` only, and that token opens nothing else. `POSTURE_TOKEN` unset → 404; wrong or missing token → 401, counted by the login lockout (429 while locked). `200` with `Cache-Control: no-store`: `{app, versione, punteggio, livello: alto/medio/basso, ok, attenzione, problemi, quando}` — the same evaluation as `/api/v1/security`, numbers only (no check ids, details or remedies). Italian field names: shared contract of the home dashboards. |

