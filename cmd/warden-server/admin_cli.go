package main

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/adminclient"
	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/dns"
)

// defaultAdminDataDir matches serve's default data_dir. The admin socket lives
// at <data_dir>/admin.sock unless configured otherwise.
const defaultAdminDataDir = "/var/lib/certwarden"

// csvListFlag accepts repeated flags and comma-separated values. Seen
// distinguishes an omitted flag from an explicitly empty value, which matters
// for operations such as replacing an agent's grants.
type csvListFlag struct {
	values []string
	seen   bool
}

func (f *csvListFlag) String() string { return strings.Join(f.values, ",") }

func (f *csvListFlag) Set(value string) error {
	f.seen = true
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			f.values = append(f.values, part)
		}
	}
	return nil
}

// repeatFlag appends each occurrence of a flag without splitting on commas.
type repeatFlag []string

func (f *repeatFlag) String() string { return strings.Join(*f, ",") }

func (f *repeatFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

type adminCLIFlags struct {
	socket  *string
	actor   *string
	jsonOut *bool
}

func bindAdminFlags(fs *flag.FlagSet, flags *adminCLIFlags) {
	socket := strings.TrimSpace(os.Getenv("CERTWARDEN_ADMIN_SOCKET"))
	if socket == "" {
		socket = adminclient.DefaultSocketPath
	}
	actor := strings.TrimSpace(os.Getenv("CERTWARDEN_ADMIN_ACTOR"))
	flags.socket = fs.String("socket", socket, "path to the local admin Unix socket (default $CERTWARDEN_ADMIN_SOCKET or "+adminclient.DefaultSocketPath+")")
	flags.actor = fs.String("actor", actor, "operator name recorded in admin audit entries")
	flags.jsonOut = fs.Bool("json", false, "write a machine-readable JSON report")
}

func (f adminCLIFlags) client() *adminclient.Client {
	c := adminclient.New(strings.TrimSpace(*f.socket))
	c.Actor = strings.TrimSpace(*f.actor)
	return c
}

func (f adminCLIFlags) json() bool { return f.jsonOut != nil && *f.jsonOut }

// adminCallError turns transport and API failures into actionable CLI errors.
func adminCallError(err error, subject string) error {
	if err == nil {
		return nil
	}
	var apiErr *adminclient.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusServiceUnavailable:
			return withHint(err, "the server is missing a dependency; check 'warden-server serve' logs and server.yaml (for example acme.cas, master key, or data_dir)")
		case http.StatusNotFound:
			return withHint(err, "check the %s id and list the current objects first", subject)
		case http.StatusConflict:
			return withHint(err, "refresh the object state or change the conflicting values, then retry")
		default:
			return err
		}
	}
	return withHint(err, "is 'warden-server serve' running? verify --socket or the admin_socket setting in server.yaml")
}

type cliDNSProvider struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Zone      string    `json:"zone"`
	Timeout   string    `json:"timeout"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type cliDNSProviderList struct {
	Providers []cliDNSProvider `json:"providers"`
}

func runDNSCommandUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("dns", nil))
		return usageErrHint("run '"+prog+" help dns' for subcommands", "dns: missing subcommand")
	}
	switch args[0] {
	case "list":
		return runDNSListUI(ui, args[1:])
	case "add":
		return runDNSAddUI(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("dns", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help dns' for subcommands", "dns: unknown subcommand %q", args[0])
	}
}

func runDNSListUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "dns")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("dns", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("dns list", fs.Args())
	}
	var list cliDNSProviderList
	if err := flags.client().Get(context.Background(), "/v1/admin/providers", &list); err != nil {
		return adminCallError(err, "provider")
	}
	if list.Providers == nil {
		list.Providers = []cliDNSProvider{}
	}
	if flags.json() {
		return writeJSON(ui.Out, list)
	}
	ui.Printf("dns providers: %d\n", len(list.Providers))
	for _, provider := range list.Providers {
		ui.Printf("  %-16s kind=%-11s zone=%-24s timeout=%s\n",
			provider.Name, provider.Kind, dash(provider.Zone), dash(provider.Timeout))
	}
	if len(list.Providers) == 0 {
		ui.Notef("no DNS providers configured; add one with '%s dns add --name NAME --kind KIND'", prog)
	}
	return nil
}

func runDNSAddUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "dns")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	var cfg dns.ManagedConfig
	fs.StringVar(&cfg.Name, "name", "", "provider name (required)")
	fs.StringVar(&cfg.Kind, "kind", "", "provider kind: manual, cloudflare, rfc2136, acmedns, or exec (required)")
	fs.StringVar(&cfg.Zone, "zone", "", "managed DNS zone")
	fs.StringVar(&cfg.Timeout, "timeout", "", "provider operation timeout (for example 5s)")
	fs.StringVar(&cfg.APIToken, "api-token", "", "Cloudflare API token")
	fs.StringVar(&cfg.APIEmail, "api-email", "", "Cloudflare API email")
	fs.StringVar(&cfg.APIKey, "api-key", "", "Cloudflare API key")
	fs.StringVar(&cfg.APIURL, "api-url", "", "Cloudflare-compatible API base URL")
	fs.StringVar(&cfg.Nameserver, "nameserver", "", "RFC 2136 nameserver host:port")
	fs.StringVar(&cfg.TSIGKeyName, "tsig-key-name", "", "RFC 2136 TSIG key name")
	fs.StringVar(&cfg.TSIGSecret, "tsig-secret", "", "RFC 2136 TSIG secret")
	fs.StringVar(&cfg.TSIGAlgorithm, "tsig-algorithm", "", "RFC 2136 TSIG algorithm")
	fs.IntVar(&cfg.TTL, "ttl", 0, "RFC 2136 TXT record TTL")
	fs.StringVar(&cfg.Username, "username", "", "acme-dns username")
	fs.StringVar(&cfg.Password, "password", "", "acme-dns password")
	fs.StringVar(&cfg.Subdomain, "subdomain", "", "acme-dns subdomain")
	fs.StringVar(&cfg.FullDomain, "fulldomain", "", "acme-dns full domain")
	fs.StringVar(&cfg.ServerURL, "server-url", "", "acme-dns server URL")
	var present, cleanup repeatFlag
	fs.Var(&present, "present", "exec provider present command (repeatable)")
	fs.Var(&cleanup, "cleanup", "exec provider cleanup command (repeatable)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("dns", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("dns add", fs.Args())
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.Kind = strings.ToLower(strings.TrimSpace(cfg.Kind))
	if cfg.Name == "" {
		return usageErrHint("run '"+prog+" help dns' for flags and examples", "dns add: --name is required")
	}
	if cfg.Kind == "" {
		return usageErrHint("run '"+prog+" help dns' for flags and examples", "dns add: --kind is required")
	}
	cfg.Present = []string(present)
	cfg.Cleanup = []string(cleanup)
	var created cliDNSProvider
	if err := flags.client().Post(context.Background(), "/v1/admin/providers", cfg, &created); err != nil {
		return adminCallError(err, "provider")
	}
	if flags.json() {
		return writeJSON(ui.Out, created)
	}
	ui.Printf("dns provider %s: kind=%s zone=%s timeout=%s\n",
		created.Name, created.Kind, dash(created.Zone), dash(created.Timeout))
	return nil
}

type cliDomain struct {
	Name        string    `json:"name"`
	Zone        string    `json:"zone"`
	DNSProvider string    `json:"dns_provider"`
	Notes       string    `json:"notes"`
	CreatedAt   time.Time `json:"created_at"`
}

type cliDomainList struct {
	Domains []cliDomain `json:"domains"`
}

type cliDomainRequest struct {
	Name        string `json:"name"`
	Zone        string `json:"zone,omitempty"`
	DNSProvider string `json:"dns_provider"`
	Notes       string `json:"notes,omitempty"`
}

func runDomainCommandUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("domain", nil))
		return usageErrHint("run '"+prog+" help domain' for subcommands", "domain: missing subcommand")
	}
	switch args[0] {
	case "list":
		return runDomainListUI(ui, args[1:])
	case "add":
		return runDomainAddUI(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("domain", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help domain' for subcommands", "domain: unknown subcommand %q", args[0])
	}
}

func runDomainListUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "domain")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("domain", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("domain list", fs.Args())
	}
	var list cliDomainList
	if err := flags.client().Get(context.Background(), "/v1/admin/domains", &list); err != nil {
		return adminCallError(err, "domain")
	}
	if list.Domains == nil {
		list.Domains = []cliDomain{}
	}
	if flags.json() {
		return writeJSON(ui.Out, list)
	}
	ui.Printf("domains: %d\n", len(list.Domains))
	for _, domain := range list.Domains {
		notes := ""
		if domain.Notes != "" {
			notes = " notes=" + domain.Notes
		}
		ui.Printf("  %-32s zone=%-24s provider=%s%s\n",
			domain.Name, domain.Zone, domain.DNSProvider, notes)
	}
	if len(list.Domains) == 0 {
		ui.Notef("no domains configured; bind one with '%s domain add --name NAME --dns-provider NAME'", prog)
	}
	return nil
}

func runDomainAddUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "domain")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	req := cliDomainRequest{}
	fs.StringVar(&req.Name, "name", "", "domain or zone apex to bind (required)")
	fs.StringVar(&req.Zone, "zone", "", "zone containing the domain (default: --name)")
	fs.StringVar(&req.DNSProvider, "dns-provider", "", "configured DNS provider name (required)")
	fs.StringVar(&req.Notes, "notes", "", "free-form notes")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("domain", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("domain add", fs.Args())
	}
	req.Name = strings.TrimSpace(req.Name)
	req.DNSProvider = strings.TrimSpace(req.DNSProvider)
	if req.Name == "" {
		return usageErrHint("run '"+prog+" help domain' for flags and examples", "domain add: --name is required")
	}
	if req.DNSProvider == "" {
		return usageErrHint("run '"+prog+" help domain' for flags and examples", "domain add: --dns-provider is required")
	}
	var created cliDomain
	if err := flags.client().Post(context.Background(), "/v1/admin/domains", req, &created); err != nil {
		return adminCallError(err, "domain")
	}
	if flags.json() {
		return writeJSON(ui.Out, created)
	}
	ui.Printf("domain %s: zone=%s dns_provider=%s\n", created.Name, created.Zone, created.DNSProvider)
	return nil
}

type cliAgent struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Status              string     `json:"status"`
	Version             string     `json:"version"`
	CreatedAt           time.Time  `json:"created_at"`
	LastSeenAt          *time.Time `json:"last_seen_at,omitempty"`
	EncryptionPublicKey string     `json:"encryption_public_key,omitempty"`
	Grants              []string   `json:"grants"`
}

type cliAgentList struct {
	Agents []cliAgent `json:"agents"`
}

type cliCreateAgentRequest struct {
	Name    string   `json:"name"`
	Grants  []string `json:"grants"`
	Version string   `json:"version,omitempty"`
}

type cliCreateAgentResponse struct {
	AgentID         string    `json:"agent_id"`
	Name            string    `json:"name"`
	EnrollToken     string    `json:"enroll_token"`
	EnrollExpiresAt time.Time `json:"enroll_expires_at"`
	Grants          []string  `json:"grants"`
}

type cliGrantsRequest struct {
	Grants []string `json:"grants"`
}

type cliGrantsResponse struct {
	AgentID string   `json:"agent_id"`
	Grants  []string `json:"grants"`
}

func runAgentCommandUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("agent", nil))
		return usageErrHint("run '"+prog+" help agent' for subcommands", "agent: missing subcommand")
	}
	switch args[0] {
	case "list":
		return runAgentListUI(ui, args[1:])
	case "create":
		return runAgentCreateUI(ui, args[1:])
	case "grants":
		return runAgentGrantsUI(ui, args[1:])
	case "revoke":
		return runAgentRevokeUI(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("agent", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help agent' for subcommands", "agent: unknown subcommand %q", args[0])
	}
}

func runAgentListUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "agent")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("agent", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("agent list", fs.Args())
	}
	var list cliAgentList
	if err := flags.client().Get(context.Background(), "/v1/admin/agents", &list); err != nil {
		return adminCallError(err, "agent")
	}
	if list.Agents == nil {
		list.Agents = []cliAgent{}
	}
	if flags.json() {
		return writeJSON(ui.Out, list)
	}
	ui.Printf("agents: %d\n", len(list.Agents))
	for _, agent := range list.Agents {
		ui.Printf("  %-12s %-24s id=%s version=%s grants=%s\n",
			agent.Status, agent.Name, agent.ID, dash(agent.Version), strings.Join(agent.Grants, ","))
		if agent.LastSeenAt != nil {
			ui.Printf("    last seen: %s\n", agent.LastSeenAt.UTC().Format(time.RFC3339))
		}
	}
	if len(list.Agents) == 0 {
		ui.Notef("no agents enrolled; create one with '%s agent create --name NAME'", prog)
	}
	return nil
}

func runAgentCreateUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "agent")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	name := fs.String("name", "", "agent name (required)")
	version := fs.String("version", "", "reported client version")
	var grants csvListFlag
	fs.Var(&grants, "grants", "comma-separated domain grants (repeatable)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("agent", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("agent create", fs.Args())
	}
	if strings.TrimSpace(*name) == "" {
		return usageErrHint("run '"+prog+" help agent' for flags and examples", "agent create: --name is required")
	}
	grantValues := grants.values
	if grantValues == nil {
		grantValues = []string{}
	}
	req := cliCreateAgentRequest{Name: strings.TrimSpace(*name), Grants: grantValues, Version: strings.TrimSpace(*version)}
	var created cliCreateAgentResponse
	if err := flags.client().Post(context.Background(), "/v1/admin/agents", req, &created); err != nil {
		return adminCallError(err, "agent")
	}
	if created.Grants == nil {
		created.Grants = []string{}
	}
	if flags.json() {
		return writeJSON(ui.Out, created)
	}
	ui.Printf("agent created: %s (%s)\n", created.Name, created.AgentID)
	ui.Printf("  enroll token: %s\n", created.EnrollToken)
	ui.Printf("  expires: %s\n", created.EnrollExpiresAt.UTC().Format(time.RFC3339))
	ui.Printf("  grants: %s\n", dash(strings.Join(created.Grants, ",")))
	ui.Notef("the enrollment token is shown once; hand it to the agent before it expires")
	return nil
}

func runAgentGrantsUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "agent")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	id := fs.String("id", "", "agent id (required)")
	var grants csvListFlag
	fs.Var(&grants, "grants", "comma-separated domain grants replacing the current set (required; use '' to clear)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("agent", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("agent grants", fs.Args())
	}
	agentID := strings.TrimSpace(*id)
	if agentID == "" {
		return usageErrHint("run '"+prog+" help agent' for flags and examples", "agent grants: --id is required")
	}
	if !grants.seen {
		return usageErrHint("pass --grants with the full replacement list; use --grants '' to clear grants", "agent grants: --grants is required")
	}
	values := grants.values
	if values == nil {
		values = []string{}
	}
	var updated cliGrantsResponse
	if err := flags.client().Post(context.Background(), "/v1/admin/agents/"+url.PathEscape(agentID)+"/grants", cliGrantsRequest{Grants: values}, &updated); err != nil {
		return adminCallError(err, "agent")
	}
	if updated.Grants == nil {
		updated.Grants = []string{}
	}
	if flags.json() {
		return writeJSON(ui.Out, updated)
	}
	ui.Printf("agent %s grants: %s\n", updated.AgentID, dash(strings.Join(updated.Grants, ",")))
	return nil
}

func runAgentRevokeUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "agent")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	id := fs.String("id", "", "agent id (required)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("agent", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("agent revoke", fs.Args())
	}
	agentID := strings.TrimSpace(*id)
	if agentID == "" {
		return usageErrHint("run '"+prog+" help agent' for flags and examples", "agent revoke: --id is required")
	}
	if err := flags.client().Post(context.Background(), "/v1/admin/agents/"+url.PathEscape(agentID)+"/revoke", nil, nil); err != nil {
		return adminCallError(err, "agent")
	}
	if flags.json() {
		return writeJSON(ui.Out, map[string]any{"agent_id": agentID, "revoked": true})
	}
	ui.Printf("agent %s revoked\n", agentID)
	return nil
}

type cliIssueRequest struct {
	Names          []string `json:"names"`
	Challenge      string   `json:"challenge,omitempty"`
	DNSProvider    string   `json:"dns_provider,omitempty"`
	AccountID      string   `json:"account_id,omitempty"`
	Trigger        string   `json:"trigger,omitempty"`
	IdempotencyKey string   `json:"idempotency_key,omitempty"`
}

type cliOrderAccepted struct {
	OrderID       string   `json:"order_id"`
	Status        string   `json:"status"`
	Names         []string `json:"names"`
	ChallengeType string   `json:"challenge_type"`
	Trigger       string   `json:"trigger"`
}

func runIssueUI(ui *cliui.UI, args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		ui.RenderCommand(serverCommandHelp("issue", nil))
		return nil
	}
	fs := newFlagSet(ui, "issue")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	var domains repeatFlag
	fs.Var(&domains, "domain", "domain SAN to issue (repeatable)")
	var domainsCSV csvListFlag
	fs.Var(&domainsCSV, "domains", "comma-separated domain SANs")
	challenge := fs.String("challenge", "", "challenge type: dns-01 or http-01 (default dns-01)")
	provider := fs.String("dns-provider", "", "DNS provider name for dns-01")
	accountID := fs.String("account", "", "ACME account id (default: server default account)")
	trigger := fs.String("trigger", "", "order trigger: manual, scheduler, agent, or ari (default manual)")
	idempotencyKey := fs.String("idempotency-key", "", "optional idempotency key")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("issue", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("issue", fs.Args())
	}
	names := make([]string, 0, len(domains)+len(domainsCSV.values))
	for _, name := range domains {
		name = strings.TrimSpace(name)
		if name != "" {
			names = append(names, name)
		}
	}
	names = append(names, domainsCSV.values...)
	if len(names) == 0 {
		return usageErrHint("run '"+prog+" help issue' for flags and examples", "issue: at least one --domain or --domains value is required")
	}
	challengeValue := strings.ToLower(strings.TrimSpace(*challenge))
	switch challengeValue {
	case "", "dns-01", "http-01":
	default:
		return usageErrHint("use dns-01 or http-01", "issue: invalid --challenge %q", *challenge)
	}
	triggerValue := strings.ToLower(strings.TrimSpace(*trigger))
	switch triggerValue {
	case "", "manual", "scheduler", "agent", "ari":
	default:
		return usageErrHint("use manual, scheduler, agent, or ari", "issue: invalid --trigger %q", *trigger)
	}
	req := cliIssueRequest{
		Names:          names,
		Challenge:      challengeValue,
		DNSProvider:    strings.TrimSpace(*provider),
		AccountID:      strings.TrimSpace(*accountID),
		Trigger:        triggerValue,
		IdempotencyKey: strings.TrimSpace(*idempotencyKey),
	}
	var accepted cliOrderAccepted
	if err := flags.client().Post(context.Background(), "/v1/admin/orders", req, &accepted); err != nil {
		return adminCallError(err, "order")
	}
	if accepted.Names == nil {
		accepted.Names = []string{}
	}
	if flags.json() {
		return writeJSON(ui.Out, accepted)
	}
	ui.Printf("order %s: status=%s challenge=%s trigger=%s\n",
		accepted.OrderID, accepted.Status, accepted.ChallengeType, accepted.Trigger)
	ui.Printf("  names: %s\n", strings.Join(accepted.Names, ", "))
	if accepted.Status == "awaiting_dns" {
		ui.Notef("publish the DNS-01 TXT records, then run '%s order continue --id %s'", prog, accepted.OrderID)
	}
	return nil
}

type cliAdminOrder struct {
	ID             string    `json:"id"`
	AccountID      string    `json:"account_id"`
	Names          []string  `json:"names"`
	ChallengeType  string    `json:"challenge_type"`
	Status         string    `json:"status"`
	Error          string    `json:"error"`
	Attempts       int       `json:"attempts"`
	IdempotencyKey string    `json:"idempotency_key"`
	Trigger        string    `json:"trigger"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func runOrderCommandUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("order", nil))
		return usageErrHint("run '"+prog+" help order' for subcommands", "order: missing subcommand")
	}
	switch args[0] {
	case "show":
		return runOrderShowUI(ui, args[1:])
	case "continue":
		return runOrderContinueUI(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("order", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help order' for subcommands", "order: unknown subcommand %q", args[0])
	}
}

func runOrderShowUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "order")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	id := fs.String("id", "", "order id (required)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("order", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("order show", fs.Args())
	}
	orderID := strings.TrimSpace(*id)
	if orderID == "" {
		return usageErrHint("run '"+prog+" help order' for flags and examples", "order show: --id is required")
	}
	var order cliAdminOrder
	if err := flags.client().Get(context.Background(), "/v1/admin/orders/"+url.PathEscape(orderID), &order); err != nil {
		return adminCallError(err, "order")
	}
	if order.Names == nil {
		order.Names = []string{}
	}
	if flags.json() {
		return writeJSON(ui.Out, order)
	}
	ui.Printf("order %s: status=%s challenge=%s trigger=%s\n",
		order.ID, order.Status, order.ChallengeType, order.Trigger)
	ui.Printf("  account: %s\n", dash(order.AccountID))
	ui.Printf("  names: %s\n", strings.Join(order.Names, ", "))
	ui.Printf("  attempts: %d  updated: %s\n", order.Attempts, order.UpdatedAt.UTC().Format(time.RFC3339))
	if order.IdempotencyKey != "" {
		ui.Printf("  idempotency key: %s\n", order.IdempotencyKey)
	}
	if order.Error != "" {
		ui.Printf("  error: %s\n", order.Error)
	}
	return nil
}

func runOrderContinueUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "order")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	id := fs.String("id", "", "order id (required)")
	cancel := fs.Bool("cancel", false, "cancel the order instead of continuing it")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("order", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("order continue", fs.Args())
	}
	orderID := strings.TrimSpace(*id)
	if orderID == "" {
		return usageErrHint("run '"+prog+" help order' for flags and examples", "order continue: --id is required")
	}
	body := map[string]bool{"cancel": *cancel}
	if err := flags.client().Post(context.Background(), "/v1/admin/orders/"+url.PathEscape(orderID)+"/continue", body, nil); err != nil {
		return adminCallError(err, "order")
	}
	action := "continued"
	if *cancel {
		action = "canceled"
	}
	if flags.json() {
		return writeJSON(ui.Out, map[string]any{"order_id": orderID, "action": action})
	}
	ui.Printf("order %s %s\n", orderID, action)
	return nil
}

type cliAdminCertificate struct {
	ID                string     `json:"id"`
	PrimaryDomain     string     `json:"primary_domain"`
	KeyType           string     `json:"key_type"`
	Issuer            string     `json:"issuer"`
	Serial            string     `json:"serial"`
	FingerprintSHA256 string     `json:"fingerprint_sha256"`
	NotBefore         time.Time  `json:"not_before"`
	NotAfter          time.Time  `json:"not_after"`
	Status            string     `json:"status"`
	CurrentVersion    int        `json:"current_version"`
	OrderID           string     `json:"order_id"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
}

type cliAdminCertificateList struct {
	Certificates []cliAdminCertificate `json:"certificates"`
}

type cliRenewAccepted struct {
	RenewalID     string    `json:"renewal_id"`
	CertificateID string    `json:"certificate_id"`
	Status        string    `json:"status"`
	ScheduledAt   time.Time `json:"scheduled_at"`
}

type cliRevokeRequest struct {
	Reason int `json:"reason"`
}

func runCertCommandUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("cert", nil))
		return usageErrHint("run '"+prog+" help cert' for subcommands", "cert: missing subcommand")
	}
	switch args[0] {
	case "list":
		return runCertListUI(ui, args[1:])
	case "renew":
		return runCertRenewUI(ui, args[1:])
	case "revoke":
		return runCertRevokeUI(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("cert", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help cert' for subcommands", "cert: unknown subcommand %q", args[0])
	}
}

func runCertListUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "cert")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	expiring := fs.String("expiring", "", "only show non-revoked certificates expiring within this window (for example 30d or 720h)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("cert", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("cert list", fs.Args())
	}
	path := "/v1/admin/certificates"
	if window := strings.TrimSpace(*expiring); window != "" {
		path += "?expiring=" + url.QueryEscape(window)
	}
	var list cliAdminCertificateList
	if err := flags.client().Get(context.Background(), path, &list); err != nil {
		return adminCallError(err, "certificate")
	}
	if list.Certificates == nil {
		list.Certificates = []cliAdminCertificate{}
	}
	if flags.json() {
		return writeJSON(ui.Out, list)
	}
	now := time.Now().UTC()
	ui.Printf("certificates: %d\n", len(list.Certificates))
	for _, cert := range list.Certificates {
		days := int(cert.NotAfter.Sub(now).Hours() / 24)
		ui.Printf("  %-8s %-24s %-32s expires=%s (%dd) v%d\n",
			cert.Status, cert.ID, cert.PrimaryDomain,
			cert.NotAfter.UTC().Format(time.RFC3339), days, cert.CurrentVersion)
	}
	if len(list.Certificates) == 0 {
		ui.Notef("no certificates matched")
	}
	return nil
}

func runCertRenewUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "cert")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	id := fs.String("id", "", "certificate id (required)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("cert", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("cert renew", fs.Args())
	}
	certID := strings.TrimSpace(*id)
	if certID == "" {
		return usageErrHint("run '"+prog+" help cert' for flags and examples", "cert renew: --id is required")
	}
	var accepted cliRenewAccepted
	if err := flags.client().Post(context.Background(), "/v1/admin/certificates/"+url.PathEscape(certID)+"/renew", nil, &accepted); err != nil {
		return adminCallError(err, "certificate")
	}
	if flags.json() {
		return writeJSON(ui.Out, accepted)
	}
	ui.Printf("renewal %s scheduled for certificate %s: status=%s at=%s\n",
		accepted.RenewalID, accepted.CertificateID, accepted.Status, accepted.ScheduledAt.UTC().Format(time.RFC3339))
	return nil
}

func runCertRevokeUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "cert")
	var flags adminCLIFlags
	bindAdminFlags(fs, &flags)
	id := fs.String("id", "", "certificate id (required)")
	reason := fs.Int("reason", 0, "ACME revocation reason code")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("cert", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("cert revoke", fs.Args())
	}
	certID := strings.TrimSpace(*id)
	if certID == "" {
		return usageErrHint("run '"+prog+" help cert' for flags and examples", "cert revoke: --id is required")
	}
	if err := flags.client().Post(context.Background(), "/v1/admin/certificates/"+url.PathEscape(certID)+"/revoke", cliRevokeRequest{Reason: *reason}, nil); err != nil {
		return adminCallError(err, "certificate")
	}
	if flags.json() {
		return writeJSON(ui.Out, map[string]any{"certificate_id": certID, "revoked": true})
	}
	ui.Printf("certificate %s revoked\n", certID)
	return nil
}
