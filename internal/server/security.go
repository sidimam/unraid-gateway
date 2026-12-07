package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sidimam/unraid-gateway/internal/auth"
	"github.com/sidimam/unraid-gateway/internal/posture"
)

// contentSecurityPolicy (0.18.3): scripts, styles and everything else only from the gateway, no framing, no plugins.
// The web UI has no inline script or style; media players and apps ignore it.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; media-src 'self'; " +
	"connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// transportSeen records, since start, whether requests arrived over HTTPS and whether a plain-HTTP request came from a
// public address (an API key would then have crossed the internet in clear). Used by the security level.
type transportSeen struct {
	https, publicPlain, any atomic.Bool
}

func (t *transportSeen) observe(r *http.Request, trustProxy bool) {
	if r.URL.Path == "/healthz" {
		return // Docker's probe comes over loopback plain HTTP every 30 s: not a client
	}
	t.any.Store(true)
	secure := r.TLS != nil || (trustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
	if secure {
		t.https.Store(true)
		return
	}
	if posture.PublicIP(auth.ClientIP(r, trustProxy)) {
		t.publicPlain.Store(true)
	}
}

// GET /api/v1/security (admin) — the security level: score, level, checks with their parameters (the web UI words them).
func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	if !isAdmin(principal(r)) {
		writeErr(w, http.StatusForbidden, "admin only")
		return
	}
	writeJSON(w, http.StatusOK, posture.Evaluate(s.securityFacts(), time.Now()))
}

// postureLevels words the level in Italian for the shared Homepage contract (RepoCasa docs/sicurezza/riepilogo-homepage.md).
var postureLevels = map[string]string{"high": "alto", "medium": "medio", "low": "basso"}

// GET /api/sicurezza/riepilogo — numbers-only summary of the security level for Homepage, opened by POSTURE_TOKEN as a
// bearer token. No token configured: 404. Wrong or missing token: 401, counted by the login lockout. Same evaluation as
// GET /api/v1/security; no check names, details or remedies.
func (s *Server) handlePostureSummary(w http.ResponseWriter, r *http.Request) {
	if s.cfg.PostureToken == "" {
		http.NotFound(w, r)
		return
	}
	ip := auth.ClientIP(r, s.cfg.TrustProxy)
	if s.sessions.Locked(ip) {
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a, b := sha256.Sum256([]byte(strings.TrimSpace(got))), sha256.Sum256([]byte(s.cfg.PostureToken))
	if !ok || subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		s.sessions.Fail(ip)
		w.Header().Set("WWW-Authenticate", `Bearer realm="unraid-gateway"`)
		writeErr(w, http.StatusUnauthorized, "invalid token")
		return
	}
	res := posture.Evaluate(s.securityFacts(), time.Now())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"app": "unraid-gateway", "versione": Version, "punteggio": res.Score, "livello": postureLevels[res.Level],
		"ok": res.Counts[posture.OK], "attenzione": res.Counts[posture.Warn], "problemi": res.Counts[posture.Risk],
		"quando": res.At.UTC().Format(time.RFC3339),
	})
}

func (s *Server) securityFacts() posture.Facts {
	c := s.cfg
	f := posture.Facts{
		DirectTLS:        c.TLSCert != "" && c.TLSKey != "",
		UserAuth:         c.UserAuth,
		MaxLoginAttempts: c.MaxLoginAttempts,
		LoginLockout:     c.LoginLockout,
		SessionTTL:       c.SessionTTL,
		DeviceRegistry:   c.DeviceRegistration,
		WebUIKeyFromEnv:  c.WebUIKey != "",
		ReadOnly:         c.ReadOnly,
		UnraidURL:        c.UnraidURL,
		UnraidNoTLS:      c.UnraidInsecureTLS,
		Proc:             posture.ReadProc("/proc/self/status"),
		MemoryLimit:      posture.ReadMemoryLimit("/sys/fs/cgroup"),
		Alpine:           posture.AlpineRelease(),
		GoVersion:        runtime.Version(),
	}
	if s.seen.any.Load() {
		h, pp := s.seen.https.Load(), s.seen.publicPlain.Load()
		f.SeenHTTPS, f.SeenPublicPlain = &h, &pp
	}
	if c.WebUIKeyFile != "" {
		f.WebUIKeyFileMode = posture.Mode(c.WebUIKeyFile)
	}
	if shares := posture.ReadShareMounts("/proc/self/mountinfo", c.DataRoot); shares != nil {
		f.Shares = shares
	}
	// Files of /config that hold device tokens, settings or the catalogue of file names.
	var files []string
	for _, p := range []string{c.DevicesFile, c.WebUIKeyFile, s.notifyFile(), c.IndexDB} {
		if p != "" && p != "off" && p != ":memory:" {
			files = append(files, p)
		}
	}
	if c.DevicesFile != "" {
		dir := filepath.Dir(c.DevicesFile)
		files = append(files, filepath.Join(dir, "syncs.json"), filepath.Join(dir, "metrics.json"))
	}
	f.OpenFiles = posture.OpenFiles(files)
	if exe, err := os.Executable(); err == nil && strings.HasPrefix(exe, "/usr/local/bin/") {
		f.Built = posture.BuiltAt() // only inside the image: a binary built on a laptop says nothing
	}
	// Replay a request for the web UI page through the gateway's own handler and read the security headers of the
	// answer (the page is where a Content-Security-Policy matters).
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	hd := rec.Header()
	csp := hd.Get("Content-Security-Policy")
	f.Headers = &posture.Headers{
		NoSniff:   strings.EqualFold(hd.Get("X-Content-Type-Options"), "nosniff"),
		FrameDeny: strings.EqualFold(hd.Get("X-Frame-Options"), "DENY") || strings.Contains(csp, "frame-ancestors 'none'"),
		Referrer:  hd.Get("Referrer-Policy") != "",
		CSP:       strings.Contains(csp, "script-src 'self'") && !strings.Contains(csp, "unsafe-inline"),
	}
	return f
}
