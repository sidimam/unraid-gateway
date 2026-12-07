# Registro delle modifiche — unraid-gateway

Una voce per ogni modifica, la più recente in alto, raggruppate per giorno. Serve a ricostruire lo stato del progetto
senza rileggere le conversazioni: ogni commit aggiunge qui la sua voce (cosa, perché, dove, come è stato provato).
Le voci fino al 06/12/2026 sono ricostruite dalla storia git (messaggio del commit e hash).

## 2026-12-07
- **v0.18.5, memoria in uso corretta** (Simone, con la schermata della Salute accanto a quella di Unraid: «memoria in uso sbagliata»: 61 GB / 98 % contro il 25 % della dashboard di Unraid). Causa: `metrics.memory.used` dell'API Unraid è totale − libera (64,9 GB), quindi conta la cache dei file (buff/cache 51,5 GB) e l'ARC di ZFS. Cosa: `memoryInUse` = totale − `available` (ripiego su `used` se manca) in `server.go` (`systemQuery` chiede anche `available`, `fixMemoryUsed` riscrive `metrics.memory.used` nella risposta di `GET /api/v1/system`, quindi anche per le app che leggono quell'endpoint) e in `syshistory.go` (campioni del grafico). Prove: `go test ./...` con il nuovo `TestFixMemoryUsed` (valori veri del NAS); gateway locale contro l'Unraid vero: 15,9 GB su 62,2, 25 %, come la dashboard. Nota: l'app Unraid Drive interroga GraphQL da sé (`SystemInfo.swift`, `Dashboard.swift`) e ha lo stesso difetto: va corretta nella prossima build.
- **v0.18.4, riepilogo per Homepage** (richiesta di Simone passata dalla sessione Smart Home: «fai una sezione che raccoglie le security posture di vari servizi … in basso per rendermi conto della situazione»; contratto in `RepoCasa/docs/sicurezza/riepilogo-homepage.md`). `GET /api/sicurezza/riepilogo` in `internal/server/security.go` (rotta pubblica, fuori dalle sessioni): `POSTURE_TOKEN` vuoto → 404; `Authorization: Bearer` sbagliato o assente → 401 con confronto a tempo costante sugli SHA-256 e `Fail(ip)` del limitatore dei login (429 da bloccato); 200 `no-store` con `{app, versione, punteggio, livello alto/medio/basso, ok, attenzione, problemi, quando}` dallo stesso `posture.Evaluate(securityFacts())` di `/api/v1/security`. `config.go`: `PostureToken` da `POSTURE_TOKEN`. Wiki: Configuration, API-Reference, Security-Model, Changelog. Prove: `go vet`, `go test ./...` con il nuovo `security_test.go` (404 senza token, solo gli 8 campi, 401 e poi 429); gateway locale: 200 col token, 401 col token sbagliato, il token non apre `/api/v1/info` (401).

## 2026-12-06
- **v0.18.3, livello di sicurezza nelle Impostazioni** (Simone: «non è stato integrato il security posture in impostazioni nel gateway»). Nuovo pacchetto `internal/posture` sul modello di Spaggiari Gateway (pesi 1–3, alto ≥ 90, medio ≥ 65, rischio grave → basso; un fatto non leggibile toglie il controllo invece di inventarlo) con 14 controlli in 3 aree (accessi, dati e segreti, container); `internal/server/security.go`: `GET /api/v1/security` (solo admin), fatti veri (config, HTTPS visto dall'avvio con `transportSeen` nel middleware degli header, intestazioni della pagina web UI rilette con una richiesta interna, mountinfo delle share, permessi di `/config`, `/proc/self/status`, `memory.max`, data del binario nell'immagine). Web UI: scheda «Livello di sicurezza» in cima alle Impostazioni con punteggio, aree, controlli, rimedi e (i); testi in 7 lingue (`Object.assign(I18N…)` in `app.js`). CSP rigida su tutte le risposte e sulla pagina (`script-src 'self'; style-src 'self'`; tolto l'unico `style=` inline della barra di avanzamento), `index.db*` a 0600 all'avvio. Prove: `go test ./...` (nuovi `posture_test.go`), gateway locale con `scripts/localtest.sh` + browser: scheda in italiano, (i), schede Salute e File senza errori di CSP in console.
- **Template Unraid indurito e deploy sul NAS** (6/12, v0.18.2): `ExtraParams` con `--security-opt no-new-privileges:true --cap-drop ALL --cap-add SETUID --cap-add SETGID --memory=3g` in `templates/unraid-gateway.xml`, nel template del NAS (copia `.bak-20261206`) e nelle copie del kit di Unraid Drive. Il container è stato ricreato con `update_container`: v0.18.2, healthy, processo come uid 99, capability solo SETUID/SETGID, 1,2 GB usati su 3. Prove sul NAS: scrittura e lettura in `/data/programs` come 99:100, spool notifiche `drwxrwxrwt`, `fs/list` e `health` 200 con la chiave della web UI; dal Mac l'app Unraid Drive continua a elencare e leggere (richieste `fs/list`, `fs/changes`, `fs/item` 200 nel log). Il primo push su `main` (15e4c6e) è passato da Trivy senza HIGH/CRITICAL correggibili; il tag v0.18.2 ha pubblicato `0.18.2` e `latest`. Wiki: Security model (sezione nuova sul container e sulle immagini) e Changelog.
- **v0.18.2, manutenzione di sicurezza** (audit del 5/12, `RepoCasa/docs/sicurezza/sessioni/unraid-drive-gateway.md`). Perché: Trivy segnalava 1 CRITICAL e 42 HIGH (Go 1.23 fuori supporto, `x/crypto` del 2020, musl di Alpine 3.20). Cosa: `go.mod` con `go 1.26.0`, `golang.org/x/crypto` v0.60.0 e `x/sys` v0.50.0 (`go get` + `go mod tidy`); Dockerfile con `golang:1.27-alpine` e `alpine:3.24` fissata per digest più `apk upgrade`; workflow `.github/workflows/docker.yml` rifatto come quello di wellness-gateway (Trivy blocca le HIGH/CRITICAL correggibili, pubblicazione solo dai tag, ricostruzione domenicale dell'ultimo tag con `X.Y.Z-rAAAAMMGG`, action fissate per SHA); `.github/dependabot.yml` (gomod, docker, github-actions, cooldown 14 giorni; le PR non si uniscono, si riportano a mano). `latest` non si muove più a ogni push su `main`: il container del NAS si aggiorna solo con le release. Wiki: Changelog e Home (Go 1.27). Prove: `gofmt`, `go vet`, `go test ./...` verdi con Go 1.27.4; gateway locale (`scripts/localtest.sh`) contro l'Unraid vero: healthz, `fs/list`, health e web UI rispondono 200. Da qui il gateway lo gestisce la sessione avviata da `UnraidDrive`.
- Nuovo `changelog.md`, ricostruito dalla storia git con `tools/changelog_da_git.sh`.

## 2026-11-12
- v0.18.1: index subtree queries use a path range instead of a full-table LIKE, non-ASCII directory moves keep ids, hourly batched journal prune, warning when /config is on FUSE (template defaults to /mnt/cache) (`7b2ae6f`)

## 2026-11-11
- Docs: Homebrew service reads UNRAID_URL from etc/unraid-gateway/env (tap formula 0.18.0_1) (`101cf9a`)

## 2026-10-22
- v0.18.0: notification channels configurable from the web UI (notify.json, GET/PUT/DELETE /notify/settings), Send a test back in the Notifications card (`cead784`)
- v0.17.0: Health page with donuts, load and traffic charts (system/history, metrics endpoints), flat Notifications, info popovers, user devices popup, touch column resizing, header dot on one line (`7db427f`)
- v0.16.0: fs/hash content fingerprint, conflict policy and hashCheck on sync pairs, Logins counter coalesced (`892abda`)
- Roadmap: Files column resize must work on touch (pointer events, visible wider handles, remembered widths) (`ed56a40`)
- Roadmap: Logins counter vs sign-in loop; sync conflict rules for two devices on the same folder (`2e58ea3`)
- Roadmap: click on a user name opens a popup with the user's devices (`36f0cdd`)
- Roadmap: dedicated Health section (dot click) with System information, charts and donut charts (`54ce44f`)
- Roadmap: HTTPS note of For the apps as an info icon with tooltip (`346fb98`)
- Roadmap: Notifications card flat (no disclosure, no Send a test), API keys card height, header pill wrap on iPad (`ee5fa58`)
- v0.15.0: web UI review (health dot, collapsible cards, filters, grouped devices, focused detail views, log search/pagination), Latin-1 device names repaired, sign-in events coalesced (`d38d20d`)
- Roadmap: user detail view shows only the user's data (`7aa2ee7`)
- Roadmap: user log collapsible/filter/search/pagination; investigate sign-in loop of the iPhone File Provider (`614d149`)
- Roadmap: hide Appearance in the user detail view (`59c0fb3`)
- Roadmap: Settings order — API keys, Notifications, For the apps on top as collapsible sections (`192fbb2`)
- Roadmap: Settings — filters on Users, Devices grouped per user (`eb97dae`)
- Roadmap: Files tab (resizable columns, header filter, Unraid mount point column) (`e861a7c`)
- Roadmap: Health panel to Settings, status dot in header (`2782800`)
- Roadmap: Connect screen, Account name field not editable (`4bd0880`)
- Roadmap: web UI (System information in Settings, Activity collapsible with header filters, device separator encoding) (`34a80f7`)

## 2026-10-21
- v0.14.0: syncs registry (PUT/PATCH/DELETE /api/v1/syncs, run reports with files, pause on the gateway → sync_disabled), per-user view (GET /api/v1/users, /users/{name}, /metrics, /log) with devices, syncs and file/activity monitoring in the web UI, gw syncs / gw profile, scripts/localtest.sh (`9ec2e9c`)

## 2026-10-14
- v0.13.0: health about the gateway only; devices redesigned (cards, detail with data-moved charts and per-device log); per-device metrics in /config/metrics.json; GET devices/{id}/metrics and /log, POST devices/prune; gw devices prune (`48ae063`)

## 2026-10-08
- v0.12.2: health ignores Unraid's own notifications (NAS matter, not the apps') (`00c0eff`)
- v0.12.1: loopback clients with credentials authenticate normally; console principal uses the stored web UI key (`ef51e7f`)
- v0.12.0: web UI reorganised like the apps (Status / Files / Settings, one health dot, System information), GET /api/v1/health and /api/v1/system, loopback console routes dispatch by path (gw devices/notify-test got the activity payload), gw health, empty device registry serialised as [] (`2cdc39d`)

## 2026-09-15
- Dockerfile: OCI source label so GHCR links the package to the repository (`1c3d994`)

## 2026-09-12
- 0.11.0 docs: notification spool mount in Configuration, Installation examples and README, for any Unraid install (`4f22032`)
- v0.11.0: Unraid notifications out of the box — the gateway writes into Unraid's notification spool (/tmp/notifications mapped to /unraid-notifications, new template Path) with any key role; GraphQL mutation as fallback with an explicit message; entrypoint (su-exec) opens the spool for user 99 then drops to nobody:users; channels report unraid vs unraid (api); test (`4fac851`)
- v0.10.1: explicit message when the Unraid notification key lacks permission (VIEWER) instead of 'Forbidden resource' (`f653763`)
- 0.10.0: template notes, Web UI wiki page rewritten, README (`951434e`)
- v0.10.0: web UI redesigned — dashboard counters and tabs (Files, Activity, Devices, Notifications, API keys, Advanced), tables that scroll instead of wrapping one letter per line, theme system/light/dark, seven languages (system/en/it/es/fr/de/zh-Hans/ar) with RTL for Arabic, login form that password managers (iCloud Keychain, Chrome, Firefox) save and fill (username + current-password, Credential Management API), optional separate Unraid-user form; wiki Web-UI rewritten (`853da52`)

## 2026-09-11
- v0.9.1: superseded devices — a new id with the same name and user marks the older entry as old (supersededBy/At, web UI, gw devices); tests; wiki (`1687805`)
- v0.9.0: device registry with revocation, notifications (Unraid, SMTP, Telegram), Unraid API key management and rotation from the web UI, console walkthrough rewritten with gw devices / gw notify-test (`2ce2197`)
- v0.8.0: web UI stored API key (WEBUI_API_KEY or remembered in /config/webui.key) with one-click login and forget; gw activity console command; activity text format and loopback access (`bdc17eb`)
- v0.7.0: activity panel — connected devices, streams and transfers in progress with real byte counts, recent transfers; GET /api/v1/activity with per-user scope (`509ad77`)
- wiki: media tickets in the security model (`84d9d61`)
- v0.6.0: media tickets (POST /api/v1/fs/ticket → GET /media/<ticket>) for header-less players, download handler refactored into serveFile (`a1a80f5`)
- v0.5.5: Unraid file modes (umask 0, 0777/0666), self-explaining permission-denied errors, start-up warning for unwritable shares (`ad1731e`)

## 2026-09-09
- v0.5.4: final gateway icon from the author's clean artwork (light + dark, web UI) (`a0216d0`)
- Icon source: remove the black selection marks from the artwork and restore the connector (`8c5dc36`)
- v0.5.2: gateway icon from the author's artwork (light + dark), web UI uses the dark PNG (`feeb25f`)
- Icon: rounded connector fading from the bar's orange into the arch's slate (`ad01dfc`)
- Icon coherent with Unraid Drive: shared Unraid bars artwork (Design/bars-source.png) feeding a slate gateway arch; scripts/make_icon.py builds assets/icon.png (`14ccf1e`)
- Operations: measured index size; scripts/fake_unraid.py for local testing (`b8b6edf`)
- Operations: item index sizing and scan timings observed on Unraid (`7f695a1`)
- v0.5.1: no journal rows during the first catalogue scan (bootstrap marker instead) (`c342829`)
- Gateway icon: artwork supplied by the author (bars, arrow, gateway arch with folder and network port); drop the generated SVG (`ee364bc`)
- gofmt (`a39436d`)
- index: scan newly discovered directories recursively (`ac9824f`)
- index: directory scan re-lists changed share roots too; test for external changes (`5838efc`)
- v0.5.0: persistent item index and change journal (`54cf3a0`)
- Community Applications submission notes, template Changes/Date, install section (CA, Homebrew), Appdata Backup note (`0a98540`)

## 2026-09-08
- wiki: document Docker log rotation and log growth (`15f73a9`)
- Readable logs (banner, aligned access lines with file/user/IP, explicit login messages, hidden health checks) and console walkthrough (gw helper) (`2ec4cef`)
- Treat only real mount points under the data root as shares (`215e7c3`)
- Wiki sources: v0.3.1 docs (`fec25b8`)
- Per-user access: read Unraid's generated Samba share config, detect guest-mapped logins with a share probe, reject users without any share (`5877052`)
- Per-user access: Unraid username/password verified over SMB, share permissions from /boot/config/shares enforced on every endpoint (`e930d74`)
- Web UI: hide write actions at the shares level and explain roles vs mounts; add wiki sources (`62c68a3`)
- CI: report a descriptive version for main builds instead of the branch name (`c5f208f`)
- README: link the Unraid Drive app and its wiki (`6c840e0`)
- Refuse writes into shares that do not exist; scope tests to share paths (`5442da3`)
- Protect share roots: refuse rename, move, replace, delete and mkdir at root level (`c5c9528`)
- Template: preconfigure documents, media and downloads shares read-write (`7b79800`)
- Add embedded web UI and CLI walkthrough (`af1fe19`)
- Paginate the change feed and report read-only shares clearly (`5855cde`)
- Initial release: Unraid API-key authenticated file API and GraphQL proxy (`f89076d`)
