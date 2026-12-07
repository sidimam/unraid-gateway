# Security model

## Surface

Only the gateway port is exposed (through Cloudflare or a proxy). The Unraid WebGUI, SSH and SMB stay on the LAN. Everything the gateway can do is bounded by the **volume mounts** and by a **valid Unraid API key**.

## Controls

| Control | Detail |
|---|---|
| Authentication | Every endpoint except `/healthz` and `/auth/login` requires a session token or `x-api-key`. Keys are validated by Unraid itself; the gateway stores neither keys nor passwords. |
| Brute force | `MAX_LOGIN_ATTEMPTS` failures per client IP → `LOGIN_LOCKOUT`. Enable `TRUST_PROXY` behind a proxy so the right IP is locked. |
| Sessions | 32 random bytes, in memory, `SESSION_TTL`. A restart invalidates all. |
| Path confinement | Client paths are cleaned (`..` clamped at root), joined under `DATA_ROOT`, and symlinks are resolved; anything escaping the root is rejected. |
| Share roots | Mount points cannot be renamed, moved, replaced or deleted; nothing can be created at root; writes into a non-existent share return 404 instead of creating a directory. |
| Privilege | Runs as `nobody:users` (99:100), no capabilities, no privileged mode, only `/data` mounted. |
| Atomic writes | Temp sibling + rename; no partial files under real names. |
| Web UI | Same-origin, strict Content-Security-Policy, session token in `sessionStorage` only; no cookies, no CORS headers. |
| Dependencies | None outside the Go standard library. Image based on Alpine with `ca-certificates`, `tzdata`, `curl` (for the health check). |

## Per-user access

When a login carries an Unraid username and password (`USER_AUTH` optional or required), the gateway opens an SMB2 session to Unraid with those credentials: Samba is the only authority on passwords and the gateway stores nothing but the outcome. Because Samba maps unknown users to guest, the gateway additionally opens a share that only the real user may open (a private share the user is listed on); a guest gets access denied and the login fails. It then reads the share definitions Unraid generates for Samba (`/etc/samba/smb-shares.conf`) and applies the SMB security model per share: **public** everyone rw; **secure** everyone ro, write list rw; **private** write list rw, read list ro, others hidden; shares with `shareExport` not containing `e` hidden. The rules are enforced on every request (list, stat, download, upload, mkdir, move, copy, delete, change feed, resumable uploads). Requests into hidden shares answer 404, exactly like SMB.

## What the key's role does and does not do

Roles (`VIEWER`, `ADMIN`, …) are enforced by Unraid on the **GraphQL proxy** only. A `VIEWER` key can read the dashboard but cannot start containers; an `ADMIN` key can. **File access is identical for every valid key**: whatever the mounts allow. Use `VIEWER` unless you need the proxy to change things, and mount only what you need.

## Media tickets (0.6+)

`POST /api/v1/fs/ticket` is only reachable with normal credentials and checks read access to the file. It returns an HMAC-SHA256 token bound to that one path and an expiry (default 8 h, max 24 h) signed with a secret generated at start-up, so **a restart invalidates every ticket**. `GET /media/<ticket>` needs no header: it is meant for players that cannot send one (libmpv on Apple TV, VLC, a browser). Threat model: a leaked ticket grants **read-only access to that single file until it expires**, nothing else — no key, token or password is ever in the URL. Keep TTLs short when the gateway is exposed to the Internet; behind Cloudflare Access the `/media/*` path has to be excluded from the Access policy for such players to work, which is why LAN use is the safer default.

## Stored API key (0.8+)

`WEBUI_API_KEY` / `/config/webui.key` let the web UI log in without pasting the key. The key is stored in clear (0600, inside the container's /config); whoever can open the web UI can use it, with the key's role and, without USER_AUTH, the full mounts. Only enable it on a gateway that is not reachable from the Internet without Cloudflare Access.

## Devices (0.9+)

Every app installation is registered; revoking it closes its sessions and forces a new sign-in. This is the tool to cut off a lost phone: remove the device, then rotate the API key if the key itself may have leaked. See [Devices, notifications and API keys](Devices-Notifications-and-API-Keys).

## Activity panel (0.7+)

The web UI shows who is connected and what is being streamed. A session opened with an Unraid username sees only its own devices and transfers; API-key-only sessions and ADMIN keys see every user. The data lives in memory only (no history beyond the last 50 transfers, idle clients dropped after 30 minutes). If family members should not see each other's activity, give them Unraid users and keep the API key with the ADMIN/VIEWER role for yourself.

## Recommendations

1. One API key per device, named after it; revoke on loss.
2. `Read Only` mounts for libraries and backups.
3. Never mount `appdata`, `system`, `domains`, `isos` or Time Machine shares.
4. Keep `latest` and let Unraid update the container.
5. Cloudflare Access (service token) if you want requests filtered before they reach your home.
6. Watch the logs: every request is one JSON line with client IP and status; `login failed` and `login locked` lines are worth alerting on.

## Security level (0.18.3+)

Settings › **Security level** (and `GET /api/v1/security`, admin) scores the gateway from 0 to 100 on what it can verify at that moment: transport (HTTPS seen since start, a plain-HTTP request from a public address is a serious risk), Unraid user sign-in, lockout and session lifetime, device registry, where the web UI key is stored, the security headers of the web UI page (a strict Content-Security-Policy since 0.18.3: scripts and styles only from the gateway), writable shares, permissions of the files in `/config` (the item index is set to 0600 at start since 0.18.3), the link to Unraid, the process user, capabilities, no-new-privileges, the memory limit and the image age. Each check weighs 1–3; a warning counts half, a risk nothing; high from 90, medium from 65, and a serious risk always means low.

A dashboard can read the same evaluation, as numbers only, from `GET /api/sicurezza/riepilogo` (0.18.4) with a dedicated read-only token (`POSTURE_TOKEN`): it shows score, level and how many checks are ok, warning or risk, never which ones or why. No token configured, no endpoint; a wrong token counts as a failed sign-in for the lockout.

## Container hardening and image updates (0.18.2+)

- **Least privilege.** The template runs the container with `--security-opt no-new-privileges:true --cap-drop ALL --cap-add SETUID --cap-add SETGID --memory=3g`. The entrypoint needs root only to make Unraid's notification spool writable and then drops to `nobody:users` (99:100) with `su-exec`, which is what SETUID and SETGID are for; the gateway process itself holds no capabilities. 3 GB leaves room for the item index of a large array (about 1.2 GB in use with 1.5 million items).
- **Scanned images.** Every image is built for amd64 and arm64 and scanned by Trivy; it is published only without fixable HIGH or CRITICAL findings. A weekly rebuild (Sunday 04:00 UTC) republishes the latest release with fresh Alpine packages as `X.Y.Z`, `latest` and `X.Y.Z-rYYYYMMDD` (to roll back). Pushes to `main` and pull requests are built and scanned but never published; Dependabot proposes Go module, base image and Actions updates.
- **Shares.** Mount read-only (`:ro` in the template, or `READ_ONLY=true` for the whole gateway) the shares you only need to browse.

## Reporting

Please report security issues privately via GitHub (*Security → Report a vulnerability*) rather than in a public issue.
