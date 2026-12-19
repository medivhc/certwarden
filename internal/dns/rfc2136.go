package dns

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
)

const (
	defaultRFC2136TTL     = 60
	defaultRFC2136Timeout = 15 * time.Second
	rfc2136TSIGFudge      = 300
)

// rfc2136Credentials is the JSON layout of the RFC 2136 credentials file:
//
//	{"nameserver":"127.0.0.1:53","tsig_key_name":"certwarden.",
//	 "tsig_secret":"base64-secret","tsig_algorithm":"hmac-sha256","ttl":60}
//
// The zone is configured on the provider entry in server.yaml, matching the
// cloudflare provider. TSIG is mandatory so dynamic updates are authenticated.
type rfc2136Credentials struct {
	Nameserver    string `json:"nameserver"`
	TSIGKeyName   string `json:"tsig_key_name"`
	TSIGSecret    string `json:"tsig_secret"`
	TSIGAlgorithm string `json:"tsig_algorithm"`
	TTL           uint32 `json:"ttl"`
}

type rfc2136Provider struct {
	nameserver string
	zone       string
	keyName    string
	secret     string
	algorithm  string
	ttl        uint32
	timeout    time.Duration
}

func newRFC2136(cfg ProviderConfig) (DNSProvider, error) {
	var creds rfc2136Credentials
	if err := loadJSONFile(cfg.CredentialsFile, &creds); err != nil {
		return nil, err
	}
	nameserver, err := normalizeRFC2136Nameserver(creds.Nameserver)
	if err != nil {
		return nil, fmt.Errorf("dns: rfc2136 provider %q: %w", cfg.Name, err)
	}
	zone, err := normalizeRFC2136Zone(cfg.Zone)
	if err != nil {
		return nil, fmt.Errorf("dns: rfc2136 provider %q: %w", cfg.Name, err)
	}
	keyName := strings.TrimSpace(creds.TSIGKeyName)
	if keyName == "" {
		return nil, fmt.Errorf("dns: rfc2136 provider %q: tsig_key_name is required", cfg.Name)
	}
	keyName = strings.ToLower(dns.Fqdn(keyName))
	secret, err := normalizeTSIGSecret(creds.TSIGSecret)
	if err != nil {
		return nil, fmt.Errorf("dns: rfc2136 provider %q: %w", cfg.Name, err)
	}
	algorithm, err := rfc2136Algorithm(creds.TSIGAlgorithm)
	if err != nil {
		return nil, fmt.Errorf("dns: rfc2136 provider %q: %w", cfg.Name, err)
	}
	ttl := creds.TTL
	if ttl == 0 {
		ttl = defaultRFC2136TTL
	}
	return &rfc2136Provider{
		nameserver: nameserver,
		zone:       zone,
		keyName:    keyName,
		secret:     secret,
		algorithm:  algorithm,
		ttl:        ttl,
		timeout:    providerTimeout(cfg, defaultRFC2136Timeout),
	}, nil
}

func normalizeRFC2136Nameserver(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("nameserver is required")
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		// Allow "dns.example.com" or "192.0.2.53" without an explicit port.
		if strings.Contains(err.Error(), "missing port") {
			host, port = value, "53"
		} else {
			return "", fmt.Errorf("nameserver %q must be host:port", value)
		}
	}
	if strings.TrimSpace(host) == "" {
		return "", fmt.Errorf("nameserver %q is missing a host", value)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", fmt.Errorf("nameserver %q has invalid port %q", value, port)
	}
	return net.JoinHostPort(host, port), nil
}

func normalizeRFC2136Zone(raw string) (string, error) {
	zone := strings.TrimSpace(raw)
	if zone == "" {
		return "", fmt.Errorf("zone is required")
	}
	zone = strings.ToLower(dns.Fqdn(zone))
	if strings.Trim(zone, ".") == "" {
		return "", fmt.Errorf("zone must not be the DNS root")
	}
	if _, ok := dns.IsDomainName(zone); !ok {
		return "", fmt.Errorf("invalid zone %q", raw)
	}
	return zone, nil
}

func normalizeTSIGSecret(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("tsig_secret is required")
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(value)
	}
	if err != nil || len(decoded) == 0 {
		return "", fmt.Errorf("tsig_secret must be non-empty base64")
	}
	return base64.StdEncoding.EncodeToString(decoded), nil
}

func rfc2136Algorithm(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), ".")) {
	case "", "hmac-sha256":
		return dns.HmacSHA256, nil
	case "hmac-sha1":
		return dns.HmacSHA1, nil
	case "hmac-sha224":
		return dns.HmacSHA224, nil
	case "hmac-sha384":
		return dns.HmacSHA384, nil
	case "hmac-sha512":
		return dns.HmacSHA512, nil
	default:
		return "", fmt.Errorf("unsupported tsig_algorithm %q (use hmac-sha1/224/256/384/512)", raw)
	}
}

func (p *rfc2136Provider) Present(ctx context.Context, fqdn, value string) error {
	if err := p.update(ctx, fqdn, value, false); err != nil {
		return fmt.Errorf("dns: rfc2136 present %s: %w", strings.TrimSuffix(strings.TrimSpace(fqdn), "."), err)
	}
	return nil
}

func (p *rfc2136Provider) CleanUp(ctx context.Context, fqdn, value string) error {
	if err := p.update(ctx, fqdn, value, true); err != nil {
		return fmt.Errorf("dns: rfc2136 cleanup %s: %w", strings.TrimSuffix(strings.TrimSpace(fqdn), "."), err)
	}
	return nil
}

func (p *rfc2136Provider) CheckPropagation(ctx context.Context, fqdn, value string) error {
	name := strings.TrimSuffix(strings.TrimSpace(fqdn), ".")
	if name == "" {
		return fmt.Errorf("dns: empty TXT name")
	}
	return lookupTXTWith(ctx, &rfc2136TXTResolver{provider: p}, name, value)
}

func (p *rfc2136Provider) update(ctx context.Context, fqdn, value string, remove bool) error {
	name := dns.Fqdn(strings.TrimSpace(fqdn))
	if strings.Trim(name, ".") == "" {
		return fmt.Errorf("empty record name")
	}
	if !dns.IsSubDomain(p.zone, name) {
		return fmt.Errorf("record %s is outside configured zone %s", name, p.zone)
	}
	build := func() *dns.Msg {
		rr := &dns.TXT{
			Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: p.ttl},
			Txt: []string{value},
		}
		msg := new(dns.Msg)
		msg.SetUpdate(p.zone)
		if remove {
			msg.Remove([]dns.RR{rr})
		} else {
			msg.Insert([]dns.RR{rr})
		}
		msg.SetTsig(p.keyName, p.algorithm, rfc2136TSIGFudge, time.Now().Unix())
		return msg
	}
	resp, err := p.exchange(ctx, build(), "udp")
	if err != nil {
		return err
	}
	if resp.Truncated {
		resp, err = p.exchange(ctx, build(), "tcp")
		if err != nil {
			return err
		}
	}
	if resp.Rcode != dns.RcodeSuccess {
		code := dns.RcodeToString[resp.Rcode]
		if code == "" {
			code = strconv.Itoa(resp.Rcode)
		}
		return fmt.Errorf("update rejected by %s: %s", p.nameserver, code)
	}
	return nil
}

func (p *rfc2136Provider) exchange(ctx context.Context, msg *dns.Msg, network string) (*dns.Msg, error) {
	client := &dns.Client{
		Net:        network,
		Timeout:    p.timeout,
		TsigSecret: map[string]string{p.keyName: p.secret},
	}
	resp, _, err := client.ExchangeContext(ctx, msg, p.nameserver)
	if err != nil {
		return nil, fmt.Errorf("exchange %s %s: %w", network, p.nameserver, err)
	}
	if resp == nil {
		return nil, fmt.Errorf("exchange %s %s: empty response", network, p.nameserver)
	}
	return resp, nil
}

type rfc2136TXTResolver struct {
	provider *rfc2136Provider
}

func (r *rfc2136TXTResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(name), dns.TypeTXT)
	resp, err := r.provider.exchange(ctx, msg, "udp")
	if err != nil {
		return nil, err
	}
	if resp.Rcode != dns.RcodeSuccess {
		code := dns.RcodeToString[resp.Rcode]
		if code == "" {
			code = strconv.Itoa(resp.Rcode)
		}
		return nil, fmt.Errorf("TXT query %s rejected by %s: %s", name, r.provider.nameserver, code)
	}
	want := dns.CanonicalName(dns.Fqdn(name))
	values := make([]string, 0, len(resp.Answer))
	for _, rr := range resp.Answer {
		txt, ok := rr.(*dns.TXT)
		if !ok || dns.CanonicalName(txt.Hdr.Name) != want {
			continue
		}
		values = append(values, strings.Join(txt.Txt, ""))
	}
	return values, nil
}
