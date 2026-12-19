package dns

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

const (
	rfc2136TestKeyName = "certwarden."
	rfc2136TestSecret  = "c2VjcmV0LWtleS1mb3ItdGVzdHM=" // base64("secret-key-for-tests")
)

type rfc2136TestZone struct {
	mu         sync.Mutex
	records    map[string]map[string]bool
	inserts    int
	removals   int
	authErrors int
}

func newRFC2136TestZone() *rfc2136TestZone {
	return &rfc2136TestZone{records: make(map[string]map[string]bool)}
}

func (z *rfc2136TestZone) snapshot() (map[string][]string, int, int, int) {
	z.mu.Lock()
	defer z.mu.Unlock()
	out := make(map[string][]string, len(z.records))
	for name, values := range z.records {
		list := make([]string, 0, len(values))
		for value := range values {
			list = append(list, value)
		}
		out[name] = list
	}
	return out, z.inserts, z.removals, z.authErrors
}

func (z *rfc2136TestZone) handler(w dns.ResponseWriter, r *dns.Msg) {
	if w.TsigStatus() != nil {
		z.mu.Lock()
		z.authErrors++
		z.mu.Unlock()
		m := new(dns.Msg)
		m.SetRcode(r, dns.RcodeNotAuth)
		_ = w.WriteMsg(m)
		return
	}
	reply := new(dns.Msg)
	reply.SetReply(r)
	switch r.Opcode {
	case dns.OpcodeUpdate:
		z.mu.Lock()
		for _, rr := range r.Ns {
			txt, ok := rr.(*dns.TXT)
			if !ok || txt.Hdr.Rrtype != dns.TypeTXT {
				continue
			}
			name := dns.CanonicalName(txt.Hdr.Name)
			value := strings.Join(txt.Txt, "")
			switch txt.Hdr.Class {
			case dns.ClassINET:
				if z.records[name] == nil {
					z.records[name] = make(map[string]bool)
				}
				z.records[name][value] = true
				z.inserts++
			case dns.ClassNONE:
				delete(z.records[name], value)
				if len(z.records[name]) == 0 {
					delete(z.records, name)
				}
				z.removals++
			}
		}
		z.mu.Unlock()
	case dns.OpcodeQuery:
		if len(r.Question) == 1 && r.Question[0].Qtype == dns.TypeTXT {
			name := dns.CanonicalName(r.Question[0].Name)
			z.mu.Lock()
			for value := range z.records[name] {
				reply.Answer = append(reply.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{value},
				})
			}
			z.mu.Unlock()
		} else {
			reply.SetRcode(r, dns.RcodeRefused)
		}
	default:
		reply.SetRcode(r, dns.RcodeRefused)
	}
	if r.IsTsig() != nil {
		reply.SetTsig(rfc2136TestKeyName, dns.HmacSHA256, 300, time.Now().Unix())
	}
	_ = w.WriteMsg(reply)
}

func startRFC2136TestServer(t *testing.T, secret string) (*rfc2136TestZone, string) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	zone := newRFC2136TestZone()
	srv := &dns.Server{
		PacketConn: pc,
		Handler:    dns.HandlerFunc(zone.handler),
		TsigSecret: map[string]string{rfc2136TestKeyName: secret},
		// The library's default accept policy rejects UPDATE opcodes; this
		// test zone accepts them so it can act as an authoritative server.
		MsgAcceptFunc: func(dns.Header) dns.MsgAcceptAction { return dns.MsgAccept },
	}
	started := make(chan struct{})
	srv.NotifyStartedFunc = func() { close(started) }
	go func() {
		_ = srv.ActivateAndServe()
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("dns test server did not start")
	}
	t.Cleanup(func() {
		_ = srv.Shutdown()
		_ = pc.Close()
	})
	return zone, pc.LocalAddr().String()
}

func writeRFC2136Creds(t *testing.T, doc map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal creds: %v", err)
	}
	path := filepath.Join(t.TempDir(), "rfc2136.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write creds: %v", err)
	}
	return path
}

func TestRFC2136ProviderLifecycle(t *testing.T) {
	zone, nameserver := startRFC2136TestServer(t, rfc2136TestSecret)
	creds := writeRFC2136Creds(t, map[string]any{
		"nameserver":     nameserver,
		"tsig_key_name":  rfc2136TestKeyName,
		"tsig_secret":    rfc2136TestSecret,
		"tsig_algorithm": "hmac-sha256",
		"ttl":            120,
	})
	factory := NewFactory()
	if err := factory.Register(ProviderConfig{
		Name: "bind", Kind: ProviderRFC2136, Zone: "example.com", CredentialsFile: creds, Timeout: 2 * time.Second,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	provider, err := factory.Resolve(context.Background(), "bind")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const name = "_acme-challenge.example.com."
	if err := provider.Present(ctx, name, "value-1"); err != nil {
		t.Fatalf("Present value-1: %v", err)
	}
	if err := provider.CheckPropagation(ctx, name, "value-1"); err != nil {
		t.Fatalf("CheckPropagation value-1: %v", err)
	}
	if err := provider.Present(ctx, name, "value-2"); err != nil {
		t.Fatalf("Present value-2: %v", err)
	}
	if err := provider.CleanUp(ctx, name, "value-1"); err != nil {
		t.Fatalf("CleanUp value-1: %v", err)
	}

	records, inserts, removals, authErrors := zone.snapshot()
	if authErrors != 0 {
		t.Fatalf("TSIG verification failed %d times", authErrors)
	}
	if inserts != 2 || removals != 1 {
		t.Fatalf("inserts/removals = %d/%d, want 2/1", inserts, removals)
	}
	got := records[strings.ToLower(name)]
	if len(got) != 1 || got[0] != "value-2" {
		t.Fatalf("records after cleanup = %v, want [value-2]", got)
	}

	if err := provider.CleanUp(ctx, name, "value-2"); err != nil {
		t.Fatalf("CleanUp value-2: %v", err)
	}
	records, _, _, _ = zone.snapshot()
	if len(records) != 0 {
		t.Fatalf("records after final cleanup = %v, want empty", records)
	}
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer shortCancel()
	if err := provider.CheckPropagation(shortCtx, name, "value-2"); err == nil {
		t.Fatal("CheckPropagation succeeded after cleanup")
	}
}

func TestRFC2136ProviderRejectsBadTSIG(t *testing.T) {
	zone, nameserver := startRFC2136TestServer(t, rfc2136TestSecret)
	wrong := base64.StdEncoding.EncodeToString([]byte("wrong-key"))
	creds := writeRFC2136Creds(t, map[string]any{
		"nameserver":    nameserver,
		"tsig_key_name": rfc2136TestKeyName,
		"tsig_secret":   wrong,
	})
	provider, err := newRFC2136(ProviderConfig{Name: "bind", Zone: "example.com", CredentialsFile: creds, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("newRFC2136: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = provider.Present(ctx, "_acme-challenge.example.com.", "value-1")
	if err == nil {
		t.Fatal("Present succeeded with a TSIG secret the server rejects")
	}
	records, inserts, _, authErrors := zone.snapshot()
	if authErrors == 0 || inserts != 0 || len(records) != 0 {
		t.Fatalf("zone = %v, inserts=%d, authErrors=%d", records, inserts, authErrors)
	}
}

func TestRFC2136ProviderRejectsOutsideZone(t *testing.T) {
	provider := &rfc2136Provider{
		nameserver: "127.0.0.1:1",
		zone:       "example.com.",
		keyName:    "key.",
		secret:     rfc2136TestSecret,
		algorithm:  dns.HmacSHA256,
		ttl:        60,
		timeout:    time.Second,
	}
	err := provider.Present(context.Background(), "_acme-challenge.other.example.", "value")
	if err == nil || !strings.Contains(err.Error(), "outside configured zone") {
		t.Fatalf("Present outside zone = %v", err)
	}
}

func TestRFC2136ConfigValidation(t *testing.T) {
	validCreds := map[string]any{
		"nameserver":    "127.0.0.1:53",
		"tsig_key_name": rfc2136TestKeyName,
		"tsig_secret":   rfc2136TestSecret,
	}
	valid := writeRFC2136Creds(t, validCreds)

	tests := []struct {
		name    string
		zone    string
		creds   map[string]any
		wantErr string
	}{
		{name: "missing nameserver", zone: "example.com", creds: map[string]any{"tsig_key_name": "k.", "tsig_secret": rfc2136TestSecret}, wantErr: "nameserver is required"},
		{name: "bad port", zone: "example.com", creds: map[string]any{"nameserver": "127.0.0.1:99999", "tsig_key_name": "k.", "tsig_secret": rfc2136TestSecret}, wantErr: "invalid port"},
		{name: "missing zone", zone: "", creds: validCreds, wantErr: "zone is required"},
		{name: "root zone", zone: ".", creds: validCreds, wantErr: "DNS root"},
		{name: "missing key", zone: "example.com", creds: map[string]any{"nameserver": "127.0.0.1:53", "tsig_secret": rfc2136TestSecret}, wantErr: "tsig_key_name is required"},
		{name: "missing secret", zone: "example.com", creds: map[string]any{"nameserver": "127.0.0.1:53", "tsig_key_name": "k."}, wantErr: "tsig_secret is required"},
		{name: "bad secret", zone: "example.com", creds: map[string]any{"nameserver": "127.0.0.1:53", "tsig_key_name": "k.", "tsig_secret": "not base64!"}, wantErr: "tsig_secret must be non-empty base64"},
		{name: "bad algorithm", zone: "example.com", creds: map[string]any{"nameserver": "127.0.0.1:53", "tsig_key_name": "k.", "tsig_secret": rfc2136TestSecret, "tsig_algorithm": "hmac-md5"}, wantErr: "unsupported tsig_algorithm"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeRFC2136Creds(t, tc.creds)
			_, err := newRFC2136(ProviderConfig{Name: "bind", Zone: tc.zone, CredentialsFile: path})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("newRFC2136 error = %v, want %q", err, tc.wantErr)
			}
		})
	}

	if _, err := newRFC2136(ProviderConfig{Name: "bind", Zone: "example.com", CredentialsFile: valid}); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestRFC2136NormalizationHelpers(t *testing.T) {
	ns, err := normalizeRFC2136Nameserver("dns.example.com")
	if err != nil || ns != "dns.example.com:53" {
		t.Fatalf("nameserver without port = %q, %v", ns, err)
	}
	ns, err = normalizeRFC2136Nameserver("[2001:db8::1]:5353")
	if err != nil || ns != "[2001:db8::1]:5353" {
		t.Fatalf("IPv6 nameserver = %q, %v", ns, err)
	}
	if _, err := normalizeRFC2136Nameserver("2001:db8::1"); err == nil {
		t.Fatal("bare IPv6 nameserver without port should be rejected")
	}
	secret, err := normalizeTSIGSecret("c2VjcmV0MQ")
	if err != nil || secret != "c2VjcmV0MQ==" {
		t.Fatalf("raw base64 secret = %q, %v", secret, err)
	}
	for input, want := range map[string]string{
		"":             dns.HmacSHA256,
		"hmac-sha256":  dns.HmacSHA256,
		"Hmac-SHA512.": dns.HmacSHA512,
		"hmac-sha1":    dns.HmacSHA1,
		"hmac-sha224":  dns.HmacSHA224,
		"hmac-sha384":  dns.HmacSHA384,
	} {
		got, err := rfc2136Algorithm(input)
		if err != nil || got != want {
			t.Fatalf("rfc2136Algorithm(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}
