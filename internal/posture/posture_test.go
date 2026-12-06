package posture

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

// The NAS on 6 Dec 2026: hardened container, HTTPS through Cloudflare, every share writable.
func nasFacts(now time.Time) Facts {
	mem := int64(3 << 30)
	key := os.FileMode(0o600)
	return Facts{
		SeenHTTPS: yes(), SeenPublicPlain: no(), UserAuth: "optional", MaxLoginAttempts: 5, LoginLockout: 15 * time.Minute,
		SessionTTL: 12 * time.Hour, DeviceRegistry: "on", WebUIKeyFileMode: &key,
		Headers:   &Headers{NoSniff: true, FrameDeny: true, Referrer: true, CSP: true},
		Shares:    map[string]bool{"documents": false, "media": false},
		OpenFiles: []string{}, UnraidURL: "http://192.168.0.100",
		Proc:        &Proc{UID: 99, CapBnd: 0xc0, NoNewPrivs: true},
		MemoryLimit: &mem, Built: now.Add(-2 * 24 * time.Hour), Alpine: "3.24.4", GoVersion: "go1.27.4",
	}
}

func find(r Result, id string) *Check {
	for i := range r.Checks {
		if r.Checks[i].ID == id {
			return &r.Checks[i]
		}
	}
	return nil
}

func TestNASIsHighWithWritableSharesAsOnlyWarning(t *testing.T) {
	now := time.Now()
	r := Evaluate(nasFacts(now), now)
	if r.Level != "high" || r.Score < 95 || r.Counts[Risk] != 0 || r.Counts[Warn] != 1 {
		t.Fatalf("got %d %s %v", r.Score, r.Level, r.Counts)
	}
	if c := find(r, "shares"); c == nil || c.State != Warn {
		t.Fatalf("shares: %+v", c)
	}
	if len(r.Areas) != 3 {
		t.Fatalf("areas: %+v", r.Areas)
	}
}

func TestRootIsLow(t *testing.T) {
	now := time.Now()
	f := nasFacts(now)
	f.Proc.UID = 0
	if r := Evaluate(f, now); r.Level != "low" {
		t.Fatalf("root must be low, got %d %s", r.Score, r.Level)
	}
}

func TestPublicPlainHTTPIsRisk(t *testing.T) {
	now := time.Now()
	f := nasFacts(now)
	f.SeenPublicPlain = yes()
	r := Evaluate(f, now)
	if c := find(r, "https"); c == nil || c.State != Risk || r.Level != "low" {
		t.Fatalf("https: %+v level %s", c, r.Level)
	}
}

func TestExtraCapabilitiesAndNoNNP(t *testing.T) {
	now := time.Now()
	f := nasFacts(now)
	f.Proc.CapBnd = 0xa80425fb // Docker's default set
	f.Proc.NoNewPrivs = false
	c := find(Evaluate(f, now), "privileges")
	if c == nil || c.State != Warn || c.Params["nnp"] != "off" || c.Params["count"] == "0" {
		t.Fatalf("privileges: %+v", c)
	}
}

func TestStaleImageAndNoMemoryLimit(t *testing.T) {
	now := time.Now()
	f := nasFacts(now)
	f.Built = now.Add(-30 * 24 * time.Hour)
	zero := int64(0)
	f.MemoryLimit = &zero
	r := Evaluate(f, now)
	if find(r, "image").State != Warn || find(r, "memory").State != Warn {
		t.Fatalf("%+v", r.Checks)
	}
}

func TestUnknownFactsAreLeftOut(t *testing.T) {
	now := time.Now()
	r := Evaluate(Facts{UserAuth: "optional", MaxLoginAttempts: 5, LoginLockout: time.Hour, SessionTTL: time.Hour}, now)
	for _, id := range []string{"https", "headers", "user", "privileges", "memory", "image", "config", "unraid"} {
		if find(r, id) != nil {
			t.Fatalf("%s should be left out", id)
		}
	}
}

func TestUnraidURL(t *testing.T) {
	cases := map[string]string{"http://192.168.0.100": OK, "http://tower.local": OK, "http://tower": OK, "https://unraid.example.com": OK, "http://unraid.example.com": Risk}
	for u, want := range cases {
		c := find(Evaluate(Facts{UnraidURL: u}, time.Now()), "unraid")
		if c == nil || c.State != want {
			t.Errorf("%s: got %+v want %s", u, c, want)
		}
	}
	if c := find(Evaluate(Facts{UnraidURL: "https://10.0.0.2", UnraidNoTLS: true}, time.Now()), "unraid"); c.State != Warn {
		t.Errorf("insecure TLS: %+v", c)
	}
}

func TestReaders(t *testing.T) {
	dir := t.TempDir()
	st := filepath.Join(dir, "status")
	os.WriteFile(st, []byte("Name:\tx\nUid:\t99\t99\t99\t99\nCapBnd:\t00000000000000c0\nNoNewPrivs:\t1\n"), 0o644)
	p := ReadProc(st)
	if p == nil || p.UID != 99 || p.CapBnd != 0xc0 || !p.NoNewPrivs {
		t.Fatalf("proc: %+v", p)
	}
	os.WriteFile(filepath.Join(dir, "memory.max"), []byte("max\n"), 0o644)
	if m := ReadMemoryLimit(dir); m == nil || *m != 0 {
		t.Fatalf("memory: %v", m)
	}
	mi := filepath.Join(dir, "mountinfo")
	os.WriteFile(mi, []byte("1 2 0:1 / /data/documents rw,nosuid shared:1 - shfs shfs rw\n3 4 0:2 / /data/media ro,nosuid - shfs shfs ro\n5 6 0:3 / /config rw - xfs x rw\n"), 0o644)
	sh := ReadShareMounts(mi, "/data")
	if len(sh) != 2 || sh["documents"] || !sh["media"] {
		t.Fatalf("shares: %v", sh)
	}
	open := filepath.Join(dir, "open.json")
	closed := filepath.Join(dir, "closed.json")
	os.WriteFile(open, []byte("{}"), 0o644)
	os.WriteFile(closed, []byte("{}"), 0o600)
	os.Chmod(open, 0o644)
	if got := OpenFiles([]string{open, closed, filepath.Join(dir, "missing")}); len(got) != 1 {
		t.Fatalf("open files: %v", got)
	}
}
