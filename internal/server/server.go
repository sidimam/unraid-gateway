// Package server wires configuration, authentication, the file API and the
// GraphQL proxy into one http.Handler.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/sidimam/unraid-gateway/internal/index"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sidimam/unraid-gateway/internal/access"
	"github.com/sidimam/unraid-gateway/internal/activity"
	"github.com/sidimam/unraid-gateway/internal/auth"
	"github.com/sidimam/unraid-gateway/internal/config"
	"github.com/sidimam/unraid-gateway/internal/devices"
	"github.com/sidimam/unraid-gateway/internal/fsapi"
	"github.com/sidimam/unraid-gateway/internal/health"
	"github.com/sidimam/unraid-gateway/internal/metrics"
	"github.com/sidimam/unraid-gateway/internal/notify"
	"github.com/sidimam/unraid-gateway/internal/proxy"
	"github.com/sidimam/unraid-gateway/internal/smbauth"
	"github.com/sidimam/unraid-gateway/internal/syncs"
	"github.com/sidimam/unraid-gateway/internal/unraidshares"
	"github.com/sidimam/unraid-gateway/internal/webui"
)

// Version is set at build time via -ldflags.
var Version = "dev"

type ctxKey struct{}

// Server is the composed HTTP handler.
type Server struct {
	cfg      config.Config
	log      *slog.Logger
	sessions *auth.Store
	files    *fsapi.API
	gql      *proxy.GraphQL
	smb      *smbauth.Authenticator
	shares   *unraidshares.Loader
	handler  http.Handler
	index    *index.Index
	scanner  *index.Scanner
	activity *activity.Tracker
	devices  *devices.Store
	notifier *notify.Notifier
	metrics  *metrics.Store
	syncs    *syncs.Store
	logins   loginCoalescer
	sys      sysHistory
	seen     transportSeen // 0.18.3: HTTPS vs plain HTTP since start, for the security level
	stop     chan struct{}
}

// StartIndexer runs the background scanner until ctx is cancelled (no-op without index).
func (s *Server) StartIndexer(ctx context.Context) {
	if s.scanner == nil {
		return
	}
	go s.scanner.Run(ctx)
}

// Close flushes the metrics and releases the index database.
func (s *Server) Close() error {
	if s.stop != nil {
		close(s.stop)
		s.stop = nil
		_ = s.metrics.Flush()
	}
	if s.index != nil {
		return s.index.Close()
	}
	return nil
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".gw-write-test-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// New builds the server.
func New(cfg config.Config, log *slog.Logger) (*Server, error) {
	validator := auth.NewUnraidValidator(cfg.UnraidURL, cfg.ValidateQuery, cfg.UnraidInsecureTLS)
	tracker := activity.New()
	metricsPath := ""
	if cfg.DevicesFile != "" {
		metricsPath = filepath.Join(filepath.Dir(cfg.DevicesFile), "metrics.json")
	}
	metricsStore := metrics.Open(metricsPath)
	stop := make(chan struct{})
	go metricsStore.Run(stop, time.Minute)
	files, err := fsapi.New(cfg.DataRoot, fsapi.Options{
		Activity:         &activityHook{t: tracker, trustProxy: cfg.TrustProxy, metrics: metricsStore},
		ReadOnly:         cfg.ReadOnly,
		MaxJSONBody:      cfg.MaxJSONBody,
		ChangesWalkLimit: cfg.ChangesWalkLimit,
		ChangesDeadline:  cfg.ChangesDeadline,
		UploadTTL:        cfg.UploadTTL,
	}, log)
	if err != nil {
		return nil, err
	}
	files.WarnUnwritableShares()
	var ix *index.Index
	var scanner *index.Scanner
	if cfg.IndexDB != "" && strings.ToLower(cfg.IndexDB) != "off" {
		dbPath := cfg.IndexDB
		if dbPath != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(dbPath), fsapi.DirMode); err != nil || !writable(filepath.Dir(dbPath)) {
				fallback := filepath.Join(os.TempDir(), "unraid-gateway-index.db")
				log.Warn("index: INDEX_DB location not writable, using a temporary database (mount /config to keep it across restarts)", "wanted", dbPath, "using", fallback)
				dbPath = fallback
			}
		}
		ix, err = index.Open(dbPath)
		if err != nil {
			log.Warn("index: disabled, cannot open database", "path", dbPath, "err", err)
			ix = nil
		} else {
			sc := &index.Scanner{Index: ix, Root: cfg.DataRoot, Shares: files.MountedShares,
				Skip:        func(name string) bool { return strings.HasPrefix(name, ".") || strings.Contains(name, ".gwpart") },
				DirInterval: cfg.IndexDirScan, FullInterval: cfg.IndexFullScan, Log: log}
			files.UseIndex(ix, sc)
			scanner = sc
			log.Info("index: enabled", "db", dbPath, "dirScan", cfg.IndexDirScan, "fullScan", cfg.IndexFullScan)
			if fs := fuseType(dbPath); fs != "" {
				// On Unraid /mnt/user is shfs (FUSE): every SQLite page read crosses it.
				log.Warn("index: database on a FUSE file system, map /config to the pool directly (e.g. /mnt/cache/appdata/unraid-gateway) for speed", "db", dbPath, "fs", fs)
			}
		}
	}
	devStore, err := devices.Open(cfg.DevicesFile)
	if err != nil {
		log.Warn("devices: registry unreadable, starting empty", "file", cfg.DevicesFile, "err", err)
		devStore, _ = devices.Open("")
	}
	gqlProxy := proxy.New(cfg.UnraidURL, cfg.UnraidInsecureTLS)
	syncsPath := ""
	if cfg.DevicesFile != "" {
		syncsPath = filepath.Join(filepath.Dir(cfg.DevicesFile), "syncs.json")
	}
	syncStore, err := syncs.Open(syncsPath)
	if err != nil {
		log.Warn("syncs: registry unreadable, starting empty", "file", syncsPath, "err", err)
		syncStore, _ = syncs.Open("")
	}
	s := &Server{
		cfg:     cfg,
		devices: devStore,
		metrics: metricsStore,
		syncs:   syncStore,
		stop:    stop,
		notifier: notify.New(notify.Config{
			UnraidEnabled: cfg.NotifyUnraid, UnraidAPIKey: cfg.NotifyUnraidAPIKey, UnraidDir: cfg.NotifyUnraidDir,
			SMTPHost: cfg.SMTPHost, SMTPPort: cfg.SMTPPort, SMTPUser: cfg.SMTPUser, SMTPPassword: cfg.SMTPPassword, SMTPFrom: cfg.SMTPFrom, SMTPTo: cfg.SMTPTo, SMTPTLS: cfg.SMTPTLS,
			TelegramToken: cfg.TelegramToken, TelegramChatID: cfg.TelegramChatID,
		}, gqlProxy, log),
		index:    ix,
		scanner:  scanner,
		log:      log,
		sessions: auth.NewStore(validator, cfg.SessionTTL, cfg.MaxLoginAttempts, cfg.LoginLockout),
		files:    files,
		gql:      gqlProxy,
		smb:      &smbauth.Authenticator{Addr: cfg.SMBAddr, Timeout: 10 * time.Second},
		shares:   &unraidshares.Loader{Path: cfg.SharesConfig},
		activity: tracker,
	}
	if cfg.UserAuth != "off" {
		if _, err := s.shares.Shares(); err != nil {
			log.Warn("USER_AUTH is enabled but the Unraid share configuration is not readable: user logins will fail until /etc/samba/smb-shares.conf is mounted", "path", cfg.SharesConfig, "err", err)
		}
	}
	s.handler = s.routes()
	s.loadNotifySettings()
	go s.runSystemSampler(stop, time.Minute)
	return s, nil
}

// SharesSummary lists the mounted shares for the startup banner.
func (s *Server) SharesSummary() string {
	shares := s.files.MountedShares()
	if len(shares) == 0 {
		return "none mounted!"
	}
	return strings.Join(shares, ", ")
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) routes() http.Handler {
	public := http.NewServeMux()
	public.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": Version})
	})
	public.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	public.HandleFunc("GET /api/v1/auth/stored-key", s.handleStoredKeyInfo)
	public.HandleFunc("GET /api/sicurezza/riepilogo", s.handlePostureSummary)

	private := http.NewServeMux()
	private.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	private.HandleFunc("POST /api/v1/auth/remember", s.handleRemember)
	private.HandleFunc("DELETE /api/v1/auth/remember", s.handleForget)
	private.HandleFunc("GET /api/v1/auth/session", s.handleSession)
	private.HandleFunc("GET /api/v1/info", s.handleInfo)
	private.HandleFunc("GET /api/v1/health", s.handleHealth)
	private.HandleFunc("GET /api/v1/system", s.handleSystem)
	private.HandleFunc("GET /api/v1/system/history", s.handleSystemHistory)
	private.HandleFunc("GET /api/v1/metrics", s.handleMetrics)
	private.HandleFunc("GET /api/v1/activity", s.handleActivity)
	private.HandleFunc("GET /api/v1/devices", s.handleDevicesList)
	private.HandleFunc("DELETE /api/v1/devices/{id}", s.handleDeviceRemove)
	private.HandleFunc("DELETE /api/v1/devices", s.handleDevicesRemoveAll)
	private.HandleFunc("GET /api/v1/devices/{id}/metrics", s.handleDeviceMetrics)
	private.HandleFunc("GET /api/v1/devices/{id}/log", s.handleDeviceLog)
	private.HandleFunc("POST /api/v1/devices/prune", s.handleDevicesPrune)
	// 0.14: folder syncs / backups registry and the per-user view.
	private.HandleFunc("GET /api/v1/syncs", s.handleSyncsList)
	private.HandleFunc("PUT /api/v1/syncs/{id}", s.handleSyncPut)
	private.HandleFunc("PATCH /api/v1/syncs/{id}", s.handleSyncPatch)
	private.HandleFunc("DELETE /api/v1/syncs/{id}", s.handleSyncDelete)
	private.HandleFunc("POST /api/v1/syncs/{id}/runs", s.handleSyncReport)
	private.HandleFunc("GET /api/v1/users", s.handleUsersList)
	private.HandleFunc("GET /api/v1/users/{name}", s.handleUserGet)
	private.HandleFunc("GET /api/v1/users/{name}/metrics", s.handleUserMetrics)
	private.HandleFunc("GET /api/v1/users/{name}/log", s.handleUserLog)
	private.HandleFunc("POST /api/v1/notify/test", s.handleNotifyTest)
	private.HandleFunc("GET /api/v1/notify/channels", s.handleNotifyChannels)
	private.HandleFunc("GET /api/v1/notify/settings", s.handleNotifySettingsGet)
	private.HandleFunc("PUT /api/v1/notify/settings", s.handleNotifySettingsPut)
	private.HandleFunc("DELETE /api/v1/notify/settings", s.handleNotifySettingsDelete)
	private.HandleFunc("GET /api/v1/keys", s.handleKeysList)
	private.HandleFunc("POST /api/v1/keys", s.handleKeyCreate)
	private.HandleFunc("DELETE /api/v1/keys/{id}", s.handleKeyDelete)
	private.HandleFunc("POST /api/v1/keys/rotate", s.handleKeyRotate)
	// 0.18.3: security level for Settings (admin).
	private.HandleFunc("GET /api/v1/security", s.handleSecurity)
	// The container console (`gw activity`) reads it on loopback without a token; everyone else
	// goes through the normal authentication. More specific pattern, so it wins over /api/v1/.
	for _, pattern := range []string{"GET /api/v1/activity", "GET /api/v1/devices", "DELETE /api/v1/devices", "DELETE /api/v1/devices/{id}",
		"POST /api/v1/notify/test", "GET /api/v1/notify/channels", "GET /api/v1/health", "GET /api/v1/system",
		"GET /api/v1/devices/{id}/metrics", "GET /api/v1/devices/{id}/log", "POST /api/v1/devices/prune",
		"GET /api/v1/syncs", "PATCH /api/v1/syncs/{id}", "DELETE /api/v1/syncs/{id}",
		"GET /api/v1/users", "GET /api/v1/users/{name}", "GET /api/v1/users/{name}/metrics", "GET /api/v1/users/{name}/log"} {
		public.Handle(pattern, s.loopbackOr(private, s.authenticate(private)))
	}
	private.HandleFunc("POST /api/v1/graphql", s.handleGraphQL)
	s.files.Register(private, "/api/v1/fs")

	// Media tickets carry their own signature: no bearer token, players can stream by URL.
	s.files.RegisterPublic(public)
	public.Handle("/api/v1/", s.authenticate(private))
	webui.Register(public)
	return s.recoverer(s.securityHeaders(s.accessLog(public)))
}

// ---- auth ------------------------------------------------------------------

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		APIKey         string `json:"apiKey"`
		Username       string `json:"username"`
		Password       string `json:"password"`
		UseStoredKey   bool   `json:"useStoredKey"`
		DeviceID       string `json:"deviceId"`
		DeviceName     string `json:"deviceName"`
		RegisterDevice bool   `json:"registerDevice"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "expected JSON {\"apiKey\": \"...\", \"username\": \"...\", \"password\": \"...\"}")
		return
	}
	ip := auth.ClientIP(r, s.cfg.TrustProxy)
	if req.UseStoredKey {
		key, _ := s.storedKey()
		if key == "" {
			writeErr(w, http.StatusBadRequest, "no API key is stored on this gateway (set WEBUI_API_KEY or tick \"Remember this key\" once)")
			return
		}
		req.APIKey = key
	}
	req.Username = strings.TrimSpace(req.Username)
	if s.cfg.UserAuth == "required" && req.Username == "" {
		writeErr(w, http.StatusUnauthorized, "this gateway requires an Unraid username and password in addition to the API key")
		return
	}
	if s.cfg.UserAuth == "off" {
		req.Username, req.Password = "", ""
	}
	// 1. The API key, validated by Unraid (also enforces the per-IP lockout).
	sess, err := s.sessions.Login(r.Context(), ip, req.APIKey)
	if err != nil {
		if req.DeviceID != "" && s.devices.Known(req.DeviceID) {
			s.metrics.Log(req.DeviceID, "login", "warning", "sign-in refused from "+ip+": "+err.Error())
		}
		s.authError(w, ip, err)
		return
	}
	// 2. Optional Unraid user, validated by Samba; the session then carries the
	//    user's share permissions read from Unraid's share configuration.
	if req.Username != "" {
		mounted := s.files.MountedShares()
		policy, err := s.shares.PolicyFor(req.Username, mounted)
		if err != nil {
			s.sessions.Logout(sess.Token)
			s.log.Error("shares config unreadable", "err", err, "path", s.cfg.SharesConfig)
			writeErr(w, http.StatusBadGateway, "the Unraid share configuration is not readable by the gateway (SHARES_CONFIG)")
			return
		}
		// Samba maps unknown users to guest, so also open a share only the real user may open.
		probe := s.shares.ProbeShare(req.Username, mounted)
		if err := s.smb.Check(r.Context(), req.Username, req.Password, probe); err != nil {
			s.sessions.Logout(sess.Token)
			if errors.Is(err, smbauth.ErrInvalidCredentials) || errors.Is(err, smbauth.ErrGuest) {
				s.sessions.Fail(ip)
				s.log.Warn("login failed: Unraid rejected the username/password", "user", req.Username, "ip", ip, "guest", errors.Is(err, smbauth.ErrGuest))
				writeErr(w, http.StatusUnauthorized, "invalid unraid username or password")
				return
			}
			s.log.Error("smb auth error", "err", err, "addr", s.cfg.SMBAddr)
			writeErr(w, http.StatusBadGateway, "cannot reach the Unraid SMB service to verify the user")
			return
		}
		visible := 0
		for _, m := range mounted {
			if policy.Level(m) != access.None {
				visible++
			}
		}
		if visible == 0 {
			s.sessions.Logout(sess.Token)
			s.sessions.Fail(ip)
			s.log.Warn("login refused: user has no access to any mounted share", "user", req.Username, "ip", ip)
			writeErr(w, http.StatusUnauthorized, "this Unraid user has no access to any share mounted in the gateway")
			return
		}
		sess.User, sess.Policy = req.Username, policy
	}
	// 3. Device registration: apps identify their installation; a device the admin removed must be
	//    registered again explicitly (the app asks the user), which also raises a notification.
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	if s.cfg.DeviceRegistration != "off" && req.DeviceID != "" {
		name := strings.TrimSpace(req.DeviceName)
		if name == "" {
			name = utf8Header(strings.TrimSpace(r.Header.Get("X-Unraid-Drive-Client")))
		}
		if name == "" {
			name = r.UserAgent()
		}
		if !s.devices.Known(req.DeviceID) && !req.RegisterDevice {
			s.sessions.Logout(sess.Token)
			s.log.Warn("login refused: device not registered", "device", req.DeviceID, "name", name, "user", sess.User, "ip", ip)
			s.metrics.Log(req.DeviceID, "login", "warning", "sign-in refused: device not registered (from "+ip+")")
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "this device is not registered on the gateway: sign in again to register it", "code": "device_not_registered"})
			return
		}
		// One "signed in" event (and one Logins tick) per device every 10 minutes: the iOS File Provider
		// extension signs in at almost every request and used to fill the log with identical lines (0.15/0.16).
		count := s.logins.Allow(req.DeviceID, 10*time.Minute)
		isNew, err := s.devices.Register(req.DeviceID, name, sess.User, sess.Identity.Name, ip, count)
		if err != nil {
			s.log.Warn("devices: cannot save the registry", "err", err, "file", s.cfg.DevicesFile)
		}
		sess.DeviceID = req.DeviceID
		if isNew || count {
			s.metrics.Log(req.DeviceID, "login", "info", fmt.Sprintf("signed in as %s from %s", whoOf(sess.User, sess.Identity.Name), ip))
		}
		if isNew {
			s.log.Info("device registered", "device", req.DeviceID, "name", name, "user", sess.User, "key", sess.Identity.Name, "ip", ip)
			s.metrics.Log(req.DeviceID, "register", "info", fmt.Sprintf("registered as %q by %s from %s", name, whoOf(sess.User, sess.Identity.Name), ip))
			who := sess.User
			if who == "" {
				who = "key " + sess.Identity.Name
			}
			body := fmt.Sprintf("%s\nUser: %s\nFrom: %s\nWhen: %s\n\nNot you? Remove it in the gateway web UI (port 8484) → Devices, or with `gw devices rm`.", name, who, ip, time.Now().Format("2006-01-02 15:04"))
			go s.notifier.Send(context.Background(), sess.APIKey, "New device registered on unraid-gateway", body, notify.Warning)
		}
	}
	if sess.User != "" {
		s.log.Info("login ok (user)", "user", sess.User, "key", sess.Identity.Name, "ip", ip, "shares", sharesLine(sess, s.files.MountedShares()))
	} else {
		s.log.Info("login ok (api key only)", "key", sess.Identity.Name, "ip", ip)
	}
	writeJSON(w, http.StatusOK, s.sessionResponse(sess))
}

// sharesLine renders "documents=rw media=ro" for the log.
func sharesLine(sess *auth.Session, mounted []string) string {
	parts := []string{}
	for _, m := range mounted {
		if l := sess.Policy.Level(m); l != access.None {
			parts = append(parts, m+"="+l.String())
		}
	}
	return strings.Join(parts, " ")
}

// sessionResponse describes a session to the client, including the effective share access.
func (s *Server) sessionResponse(sess *auth.Session) map[string]any {
	out := map[string]any{
		"token":     sess.Token,
		"expiresAt": sess.ExpiresAt.UTC(),
		"identity":  sess.Identity,
		"readOnly":  s.cfg.ReadOnly,
		"version":   Version,
		"userAuth":  s.cfg.UserAuth,
	}
	if sess.DeviceID != "" {
		out["deviceId"] = sess.DeviceID
	}
	if sess.User != "" {
		out["user"] = sess.User
		shares := map[string]string{}
		for _, name := range s.files.MountedShares() {
			if l := sess.Policy.Level(name); l != access.None {
				shares[name] = l.String()
			}
		}
		out["shares"] = shares
	}
	return out
}

func (s *Server) authError(w http.ResponseWriter, ip string, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidKey):
		s.log.Warn("login failed: Unraid rejected the API key", "ip", ip)
		writeErr(w, http.StatusUnauthorized, "invalid api key")
	case errors.Is(err, auth.ErrLocked):
		s.log.Warn("login refused: too many failed attempts from this IP", "ip", ip)
		w.Header().Set("Retry-After", "900")
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts")
	default:
		s.log.Error("unraid validation error", "err", err)
		writeErr(w, http.StatusBadGateway, "cannot reach unraid api")
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if tok := bearer(r); tok != "" {
		s.sessions.Logout(tok)
		s.activity.Forget("s:" + shortHash(tok))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	out := map[string]any{"identity": p.Identity, "readOnly": s.cfg.ReadOnly, "userAuth": s.cfg.UserAuth}
	if p.User != "" {
		out["user"] = p.User
		shares := map[string]string{}
		for _, name := range s.files.MountedShares() {
			if l := p.Policy.Level(name); l != access.None {
				shares[name] = l.String()
			}
		}
		out["shares"] = shares
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  Version,
		"readOnly": s.cfg.ReadOnly,
		"userAuth": s.cfg.UserAuth,
		"identity": principal(r).Identity,
		"user":     principal(r).User,
		"features": []string{"fs.list", "fs.content", "fs.range", "fs.uploads", "fs.changes", "graphql", "users"},
	})
}

// handleHealth is the one-glance state (0.12): gateway facts + a live look at Unraid with the caller's
// key — the same green / yellow / red the Unraid Drive apps and the web UI show.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	_, sharesErr := s.shares.Shares()
	gw := health.Gateway{
		Version:              Version,
		MountedShares:        s.files.MountedShares(),
		UnwritableShares:     s.files.UnwritableShares(),
		ConfigWritable:       writable(filepath.Dir(s.cfg.DevicesFile)),
		UserAuth:             s.cfg.UserAuth,
		SharesConfigReadable: sharesErr == nil,
		NotifyChannels:       s.notifier.Channels(),
		IndexEnabled:         s.index != nil,
		Devices:              len(s.devices.List()),
	}
	writeJSON(w, http.StatusOK, health.Assess(ctx, gw, s.gql, principal(r).APIKey))
}

// systemQuery mirrors the apps' "System information" sheet (validated on Unraid 7.3 / unraid-api 4.37).
const systemQuery = `{ info { os { hostname fqdn distro release kernel arch uptime uefi }
  cpu { manufacturer brand cores threads processors speed speedmax socket }
  memory { layout { size type clockSpeed manufacturer } }
  baseboard { manufacturer model version memMax memSlots }
  system { manufacturer model version virtual }
  versions { core { unraid kernel api } }
  devices { gpu { id type vendorname productid class } }
  networkInterfaces { name macAddress mtu speed operstate type ipAddress } }
  metrics { memory { used total available } } }`

// handleSystem returns Unraid's hardware and OS facts (the GraphQL "data" object) for the web UI.
func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	data, err := s.gql.Query(ctx, principal(r).APIKey, systemQuery, nil)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(fixMemoryUsed(data))
}

// memoryInUse is the memory really taken (0.18.5): Unraid's metrics.memory.used is total minus free, so it counts the
// page cache and the ZFS ARC too (61 of 62 GB on a NAS whose dashboard says 25 %). total − available matches Unraid's
// own dashboard and percentTotal; used is the fallback when available is missing.
func memoryInUse(used, total, available int64) int64 {
	if available > 0 && available <= total {
		return total - available
	}
	return used
}

// fixMemoryUsed rewrites metrics.memory.used in a GraphQL "data" object with memoryInUse; anything else is unchanged.
func fixMemoryUsed(data []byte) []byte {
	var doc map[string]any
	if json.Unmarshal(data, &doc) != nil {
		return data
	}
	metrics, _ := doc["metrics"].(map[string]any)
	mem, _ := metrics["memory"].(map[string]any)
	num := func(k string) int64 { f, _ := mem[k].(float64); return int64(f) }
	if mem == nil || num("total") == 0 {
		return data
	}
	mem["used"] = memoryInUse(num("used"), num("total"), num("available"))
	out, err := json.Marshal(doc)
	if err != nil {
		return data
	}
	return out
}

func (s *Server) handleGraphQL(w http.ResponseWriter, r *http.Request) {
	s.gql.Forward(w, r, principal(r).APIKey, s.cfg.MaxJSONBody)
}

// authenticate accepts either a session bearer token or a raw x-api-key.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := auth.ClientIP(r, s.cfg.TrustProxy)
		var p auth.Principal
		if tok := bearer(r); tok != "" {
			sess, ok := s.sessions.Lookup(tok)
			if !ok {
				writeErr(w, http.StatusUnauthorized, "invalid or expired session")
				return
			}
			if sess.DeviceID != "" && s.cfg.DeviceRegistration != "off" && !s.devices.Known(sess.DeviceID) {
				s.sessions.Logout(tok)
				s.metrics.Log(sess.DeviceID, "revoked", "warning", "session closed: the device was removed from the gateway")
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "this device was removed from the gateway: sign in again to register it", "code": "device_revoked"})
				return
			}
			if sess.DeviceID != "" {
				_ = s.devices.Touch(sess.DeviceID, ip)
			}
			p = auth.Principal{APIKey: sess.APIKey, Identity: sess.Identity, User: sess.User, Policy: sess.Policy, DeviceID: sess.DeviceID}
		} else if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
			if s.cfg.UserAuth == "required" {
				writeErr(w, http.StatusUnauthorized, "this gateway requires a login with Unraid username and password")
				return
			}
			id, err := s.sessions.AuthenticateKey(r.Context(), ip, key)
			if err != nil {
				s.authError(w, ip, err)
				return
			}
			p = auth.Principal{APIKey: key, Identity: id}
		} else {
			w.Header().Set("WWW-Authenticate", `Bearer realm="unraid-gateway"`)
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if rec, ok := w.(principalRecorder); ok {
			rec.setPrincipal(p)
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, p)
		if p.Policy != nil {
			ctx = access.WithPolicy(ctx, p.Policy)
		}
		s.activity.Touch(whoFor(r, p, ip), r.URL.Query().Get("path"))
		s.metrics.Request(p.DeviceID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func principal(r *http.Request) auth.Principal {
	p, _ := r.Context().Value(ctxKey{}).(auth.Principal)
	return p
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// ---- middleware ------------------------------------------------------------

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.seen.observe(r, s.cfg.TrustProxy)
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status    int
	principal *auth.Principal
}

// principalRecorder lets the authenticate middleware report who made the request to the access log.
type principalRecorder interface{ setPrincipal(auth.Principal) }

func (w *statusWriter) setPrincipal(p auth.Principal) { w.principal = &p }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	if !s.cfg.LogRequests {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if r.URL.Path == "/healthz" && !s.cfg.LogHealthchecks {
			return
		}
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"ms", time.Since(start).Milliseconds(),
			"ip", auth.ClientIP(r, s.cfg.TrustProxy),
		}
		// Which file/folder a file-API call touched, and as which user.
		if p := r.URL.Query().Get("path"); p != "" {
			attrs = append(attrs, "file", p)
		}
		if pr := sw.principal; pr != nil {
			if pr.User != "" {
				attrs = append(attrs, "user", pr.User)
			} else if pr.Identity.Name != "" {
				attrs = append(attrs, "user", "key:"+pr.Identity.Name)
			}
		}
		s.log.Info("request", attrs...)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "err", rec, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// whoOf names a session's principal for the device log: the Unraid user, or the API key.
func whoOf(user, key string) string {
	if user != "" {
		return user
	}
	return "key " + key
}
