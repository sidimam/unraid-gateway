// Package posture computes the gateway's security level shown in Settings (0.18.3, Simone's request of 6 Dec 2026:
// the same "security posture" indicator as iCloud Control, the Raccoglitore and Spaggiari Gateway).
//
// Same method as those: every check weighs 1 to 3; "ok" counts in full, "warn" half, "risk" nothing. Level high from
// 90, medium from 65; a serious risk (weight 3) always means low, and any risk caps the level at medium.
// The facts come from the real state (the configuration, /proc, cgroup, mount table, file permissions, a request
// replayed through the gateway's own handler): a fact that cannot be read is nil and its check is left out — better a
// check less than an invented one. Checks carry an id and parameters, not text: the web UI words them in its seven
// languages.
package posture

import (
	"math"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// States of a check.
const (
	OK   = "ok"
	Warn = "warn"
	Risk = "risk"
)

// Areas, in page order.
var Areas = []string{"access", "data", "container"}

// Check is one check with its outcome. Params fill the placeholders of the texts in the web UI.
type Check struct {
	Area   string            `json:"area"`
	ID     string            `json:"id"`
	State  string            `json:"state"`
	Weight int               `json:"weight"`
	Params map[string]string `json:"params,omitempty"`
}

// AreaScore is the score of one area.
type AreaScore struct {
	Name  string `json:"area"`
	Score int    `json:"score"`
}

// Result is the security level.
type Result struct {
	Score  int            `json:"score"`
	Level  string         `json:"level"` // high, medium, low
	Checks []Check        `json:"checks"`
	Areas  []AreaScore    `json:"areas"`
	Counts map[string]int `json:"counts"`
	At     time.Time      `json:"at"`
}

// Proc is the process user, capability bounding set and no-new-privileges flag (from /proc/self/status).
type Proc struct {
	UID        int
	CapBnd     uint64
	NoNewPrivs bool
}

// Headers are the security headers read from a real response of the gateway.
type Headers struct {
	NoSniff, FrameDeny, Referrer, CSP bool
}

// Facts are the real facts the checks come from. nil = not read: the check is left out.
type Facts struct {
	// Access
	DirectTLS        bool  // TLS_CERT/TLS_KEY set: HTTPS on the gateway itself
	SeenHTTPS        *bool // since start: a request arrived over HTTPS (directly or X-Forwarded-Proto behind TRUST_PROXY)
	SeenPublicPlain  *bool // since start: a plain-HTTP request arrived from a public address
	UserAuth         string
	MaxLoginAttempts int
	LoginLockout     time.Duration
	SessionTTL       time.Duration
	DeviceRegistry   string // on / off
	WebUIKeyFromEnv  bool
	WebUIKeyFileMode *os.FileMode
	Headers          *Headers
	// Data and secrets
	Shares      map[string]bool // share mount points under DATA_ROOT → read-only?
	ReadOnly    bool            // READ_ONLY=true: the whole gateway refuses writes
	OpenFiles   []string        // files in /config readable by other users
	UnraidURL   string
	UnraidNoTLS bool // UNRAID_INSECURE_TLS=true
	// Container
	Proc        *Proc
	MemoryLimit *int64 // cgroup memory.max in bytes, 0 = no limit
	Built       time.Time
	Alpine      string
	GoVersion   string
}

// Capabilities the entrypoint needs (su-exec to 99:100): CHOWN (0), SETGID (6), SETUID (7).
const allowedCaps = 1<<0 | 1<<6 | 1<<7

var capNames = []string{"CHOWN", "DAC_OVERRIDE", "DAC_READ_SEARCH", "FOWNER", "FSETID", "KILL", "SETGID", "SETUID", "SETPCAP",
	"LINUX_IMMUTABLE", "NET_BIND_SERVICE", "NET_BROADCAST", "NET_ADMIN", "NET_RAW", "IPC_LOCK", "IPC_OWNER", "SYS_MODULE",
	"SYS_RAWIO", "SYS_CHROOT", "SYS_PTRACE", "SYS_PACCT", "SYS_ADMIN", "SYS_BOOT", "SYS_NICE", "SYS_RESOURCE", "SYS_TIME",
	"SYS_TTY_CONFIG", "MKNOD", "LEASE", "AUDIT_WRITE", "AUDIT_CONTROL", "SETFCAP", "MAC_OVERRIDE", "MAC_ADMIN", "SYSLOG",
	"WAKE_ALARM", "BLOCK_SUSPEND", "AUDIT_READ", "PERFMON", "BPF", "CHECKPOINT_RESTORE"}

// ImageMaxAge beyond which the image counts as not rebuilt (the rebuild is weekly).
const ImageMaxAge = 10 * 24 * time.Hour

func ck(area, id, state string, weight int, kv ...string) Check {
	c := Check{Area: area, ID: id, State: state, Weight: weight}
	if len(kv) > 1 {
		c.Params = map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			c.Params[kv[i]] = kv[i+1]
		}
	}
	return c
}

func access(f Facts) []Check {
	const A = "access"
	var out []Check
	switch {
	case f.SeenPublicPlain != nil && *f.SeenPublicPlain:
		out = append(out, ck(A, "https", Risk, 3))
	case f.DirectTLS || (f.SeenHTTPS != nil && *f.SeenHTTPS):
		out = append(out, ck(A, "https", OK, 3))
	case f.SeenHTTPS != nil:
		out = append(out, ck(A, "https", Warn, 3))
	}
	switch f.UserAuth {
	case "required":
		out = append(out, ck(A, "userauth", OK, 2, "mode", f.UserAuth))
	case "optional":
		out = append(out, ck(A, "userauth", OK, 2, "mode", f.UserAuth))
	default:
		out = append(out, ck(A, "userauth", Warn, 2, "mode", f.UserAuth))
	}
	lock := ck(A, "lockout", OK, 2, "attempts", strconv.Itoa(f.MaxLoginAttempts), "minutes", strconv.Itoa(int(f.LoginLockout.Minutes())))
	if f.MaxLoginAttempts <= 0 || f.MaxLoginAttempts > 10 || f.LoginLockout < 5*time.Minute {
		lock.State = Warn
	}
	out = append(out, lock)
	sess := ck(A, "session", OK, 1, "hours", strconv.Itoa(int(math.Round(f.SessionTTL.Hours()))))
	if f.SessionTTL > 24*time.Hour {
		sess.State = Warn
	}
	out = append(out, sess)
	if f.DeviceRegistry == "off" {
		out = append(out, ck(A, "devices", Warn, 2))
	} else {
		out = append(out, ck(A, "devices", OK, 2))
	}
	switch {
	case f.WebUIKeyFromEnv:
		out = append(out, ck(A, "webuikey", Warn, 1, "source", "env"))
	case f.WebUIKeyFileMode != nil && *f.WebUIKeyFileMode&0o077 != 0:
		out = append(out, ck(A, "webuikey", Warn, 1, "source", "file", "mode", "0"+strconv.FormatUint(uint64(*f.WebUIKeyFileMode), 8)))
	case f.WebUIKeyFileMode != nil:
		out = append(out, ck(A, "webuikey", OK, 1, "source", "file"))
	default:
		out = append(out, ck(A, "webuikey", OK, 1, "source", "none"))
	}
	if h := f.Headers; h != nil {
		var miss []string
		for _, m := range []struct {
			ok   bool
			name string
		}{{h.CSP, "Content-Security-Policy"}, {h.FrameDeny, "X-Frame-Options"}, {h.NoSniff, "nosniff"}, {h.Referrer, "Referrer-Policy"}} {
			if !m.ok {
				miss = append(miss, m.name)
			}
		}
		if len(miss) > 0 {
			out = append(out, ck(A, "headers", Warn, 2, "missing", strings.Join(miss, ", ")))
		} else {
			out = append(out, ck(A, "headers", OK, 2))
		}
	}
	return out
}

func data(f Facts) []Check {
	const A = "data"
	var out []Check
	if f.ReadOnly {
		out = append(out, ck(A, "shares", OK, 1, "mode", "readonly"))
	} else if len(f.Shares) > 0 {
		var ro, rw []string
		for name, isRO := range f.Shares {
			if isRO {
				ro = append(ro, name)
			} else {
				rw = append(rw, name)
			}
		}
		sort.Strings(ro)
		sort.Strings(rw)
		st := OK
		if len(ro) == 0 {
			st = Warn // every share writable: the audit suggests read-only where browsing is enough
		}
		out = append(out, ck(A, "shares", st, 1, "rw", strings.Join(rw, ", "), "ro", strings.Join(ro, ", "),
			"rwCount", strconv.Itoa(len(rw)), "roCount", strconv.Itoa(len(ro))))
	}
	if f.OpenFiles != nil {
		if len(f.OpenFiles) == 0 {
			out = append(out, ck(A, "config", OK, 2))
		} else {
			out = append(out, ck(A, "config", Warn, 2, "files", strings.Join(f.OpenFiles, ", ")))
		}
	}
	if f.UnraidURL != "" {
		st, kind := OK, "private"
		lower := strings.ToLower(f.UnraidURL)
		switch {
		case strings.HasPrefix(lower, "https://") && f.UnraidNoTLS:
			st, kind = Warn, "insecure"
		case strings.HasPrefix(lower, "https://"):
			kind = "https"
		case !privateHost(f.UnraidURL):
			st, kind = Risk, "public"
		}
		out = append(out, ck(A, "unraid", st, 2, "kind", kind))
	}
	return out
}

func container(f Facts, now time.Time) []Check {
	const A = "container"
	var out []Check
	if p := f.Proc; p != nil {
		if p.UID == 0 {
			out = append(out, ck(A, "user", Risk, 3, "uid", "0"))
		} else {
			out = append(out, ck(A, "user", OK, 3, "uid", strconv.Itoa(p.UID)))
		}
		var extra []string
		for i, n := range capNames {
			if p.CapBnd&(1<<uint(i)) != 0 && allowedCaps&(1<<uint(i)) == 0 {
				extra = append(extra, n)
			}
		}
		switch {
		case len(extra) == 0 && p.NoNewPrivs:
			out = append(out, ck(A, "privileges", OK, 2))
		default:
			nnp := "on"
			if !p.NoNewPrivs {
				nnp = "off"
			}
			out = append(out, ck(A, "privileges", Warn, 2, "extra", strings.Join(extra, ", "), "count", strconv.Itoa(len(extra)), "nnp", nnp))
		}
	}
	if f.MemoryLimit != nil {
		if *f.MemoryLimit > 0 {
			out = append(out, ck(A, "memory", OK, 1, "mb", strconv.FormatInt(*f.MemoryLimit>>20, 10)))
		} else {
			out = append(out, ck(A, "memory", Warn, 1))
		}
	}
	if !f.Built.IsZero() {
		age := now.Sub(f.Built)
		c := ck(A, "image", OK, 1, "date", f.Built.UTC().Format("2006-01-02"), "days", strconv.Itoa(int(age.Hours()/24)),
			"alpine", f.Alpine, "go", f.GoVersion)
		if age > ImageMaxAge {
			c.State = Warn
		}
		out = append(out, c)
	}
	return out
}

// Evaluate computes score, level and checks.
func Evaluate(f Facts, now time.Time) Result {
	cs := append(append(access(f), data(f)...), container(f, now)...)
	score := func(items []Check) int {
		w, v := 0.0, 0.0
		for _, it := range items {
			w += float64(it.Weight)
			switch it.State {
			case OK:
				v += float64(it.Weight)
			case Warn:
				v += float64(it.Weight) / 2
			}
		}
		if w == 0 {
			return 100
		}
		return int(math.Round(100 * v / w))
	}
	r := Result{Score: score(cs), Checks: cs, At: now, Counts: map[string]int{OK: 0, Warn: 0, Risk: 0}}
	switch {
	case r.Score >= 90:
		r.Level = "high"
	case r.Score >= 65:
		r.Level = "medium"
	default:
		r.Level = "low"
	}
	for _, it := range cs {
		r.Counts[it.State]++
		if it.State == Risk && it.Weight >= 3 {
			r.Level = "low" // a serious risk is not offset by many checks in order
		}
	}
	if r.Level == "high" && r.Counts[Risk] > 0 {
		r.Level = "medium"
	}
	for _, a := range Areas {
		var in []Check
		for _, it := range cs {
			if it.Area == a {
				in = append(in, it)
			}
		}
		if len(in) > 0 {
			r.Areas = append(r.Areas, AreaScore{Name: a, Score: score(in)})
		}
	}
	return r
}

// privateHost is true when the URL's host is a loopback, private (RFC 1918 / ULA), link-local address or a local
// name (.local, .lan, .home.arpa, no dot).
func privateHost(raw string) bool {
	h := raw
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	l := strings.ToLower(h)
	return !strings.Contains(l, ".") || strings.HasSuffix(l, ".local") || strings.HasSuffix(l, ".lan") || strings.HasSuffix(l, ".home.arpa")
}

// PublicIP is true for an address that is not loopback, private or link-local.
func PublicIP(ip string) bool {
	a := net.ParseIP(ip)
	return a != nil && !a.IsLoopback() && !a.IsPrivate() && !a.IsLinkLocalUnicast() && !a.IsUnspecified()
}

// ---------------------------------------------------------------- real facts

// ReadProc reads the user, the capability bounding set and no-new-privileges (nil outside Linux).
func ReadProc(path string) *Proc {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v := map[string][]string{}
	for _, line := range strings.Split(string(b), "\n") {
		k, rest, _ := strings.Cut(line, ":")
		v[k] = strings.Fields(rest)
	}
	if len(v["Uid"]) < 2 || len(v["CapBnd"]) < 1 {
		return nil
	}
	uid, err1 := strconv.Atoi(v["Uid"][1])
	bnd, err2 := strconv.ParseUint(v["CapBnd"][0], 16, 64)
	if err1 != nil || err2 != nil {
		return nil
	}
	return &Proc{UID: uid, CapBnd: bnd, NoNewPrivs: len(v["NoNewPrivs"]) > 0 && v["NoNewPrivs"][0] == "1"}
}

// ReadMemoryLimit reads cgroup v2 memory.max (nil when there is no cgroup v2; 0 = no limit).
func ReadMemoryLimit(root string) *int64 {
	b, err := os.ReadFile(filepath.Join(root, "memory.max"))
	if err != nil {
		return nil
	}
	s := strings.TrimSpace(string(b))
	var n int64
	if s != "max" {
		if n, err = strconv.ParseInt(s, 10, 64); err != nil {
			return nil
		}
	}
	return &n
}

// ReadShareMounts returns, for every first-level directory of dataRoot that is a mount point, whether it is
// mounted read-only (nil when the mount table cannot be read).
func ReadShareMounts(mountinfo, dataRoot string) map[string]bool {
	b, err := os.ReadFile(mountinfo)
	if err != nil {
		return nil
	}
	root := filepath.Clean(dataRoot)
	out := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		fl := strings.Fields(line)
		if len(fl) < 6 || filepath.Dir(fl[4]) != root {
			continue
		}
		ro := false
		for _, o := range strings.Split(fl[5], ",") {
			ro = ro || o == "ro"
		}
		out[filepath.Base(fl[4])] = ro
	}
	return out
}

// Mode is a file's permission bits (nil when it does not exist).
func Mode(path string) *os.FileMode {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	m := st.Mode().Perm()
	return &m
}

// OpenFiles lists the given files that exist and are readable by other users (nil when dir is unreadable).
func OpenFiles(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode().Perm()&0o004 != 0 {
			out = append(out, filepath.Base(p)+" (0"+strconv.FormatUint(uint64(st.Mode().Perm()), 8)+")")
		}
	}
	return out
}

// AlpineRelease reads the Alpine version of the image ("" outside the container).
func AlpineRelease() string {
	b, err := os.ReadFile("/etc/alpine-release")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// BuiltAt is the modification time of the running executable: in the image it is the build time.
func BuiltAt() time.Time {
	exe, err := os.Executable()
	if err != nil {
		return time.Time{}
	}
	st, err := os.Stat(exe)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}
