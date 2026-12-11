// Command tainerhub is the hub: web UI + API (behind Nginx Proxy Manager) and
// the agent gateway that the agents on each Docker host connect to.
package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/prezmc/tainerhub/internal/debugsrv"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prezmc/tainerhub/internal/api"
	"github.com/prezmc/tainerhub/internal/auth"
	"github.com/prezmc/tainerhub/internal/gateway"
	"github.com/prezmc/tainerhub/internal/monitor"
	"github.com/prezmc/tainerhub/internal/pki"
	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/version"
	"github.com/prezmc/tainerhub/internal/wire"
	"github.com/prezmc/tainerhub/web"
)

type config struct {
	PublicURL   *url.URL
	HTTPAddr    string
	AgentListen string
	AgentAddr   string
	AgentSANs   []string
	DataDir     string
	DatabaseURL string
	DBPassword  string
	Trusted     []netip.Prefix
	// AuditRetention is how long audit log entries are kept; 0 keeps them
	// forever.
	AuditRetention time.Duration
	// UpdateCheckEvery is how often the hub has each host check its
	// containers' images for updates (with the saved registry logins); 0
	// leaves it to the agents' own checks.
	UpdateCheckEvery time.Duration
}

func loadConfig() (config, error) {
	var c config
	// Optional: the https:// address users browse to once TainerHub is behind
	// a reverse proxy. Without it the hub works over plain HTTP with password
	// sign-in; setting it turns on passkeys and Secure cookies.
	if raw := os.Getenv("TAINERHUB_PUBLIC_URL"); raw != "" {
		u, err := url.Parse(strings.TrimSuffix(raw, "/"))
		if err != nil || u.Host == "" {
			return c, fmt.Errorf("TAINERHUB_PUBLIC_URL is not a valid URL: %q", raw)
		}
		if u.Scheme != "https" && u.Hostname() != "localhost" {
			return c, errors.New("TAINERHUB_PUBLIC_URL must be https (passkeys only work over HTTPS, except on localhost); leave it unset to use plain HTTP with passwords")
		}
		c.PublicURL = u
	}
	c.HTTPAddr = envOr("TAINERHUB_HTTP_ADDR", ":8585")
	c.AgentListen = envOr("TAINERHUB_AGENT_LISTEN", ":7443")
	c.AgentAddr = os.Getenv("TAINERHUB_AGENT_ADDR") // optional: default is chosen per request
	c.DataDir = envOr("TAINERHUB_DATA_DIR", "/data")
	days, err := strconv.Atoi(envOr("TAINERHUB_AUDIT_RETENTION_DAYS", "365"))
	if err != nil || days < 0 {
		return c, fmt.Errorf("TAINERHUB_AUDIT_RETENTION_DAYS must be a whole number of days (0 keeps the audit log forever), got %q", os.Getenv("TAINERHUB_AUDIT_RETENTION_DAYS"))
	}
	c.AuditRetention = time.Duration(days) * 24 * time.Hour
	hours, err := strconv.Atoi(envOr("TAINERHUB_UPDATE_CHECK_HOURS", "6"))
	if err != nil || hours < 0 {
		return c, fmt.Errorf("TAINERHUB_UPDATE_CHECK_HOURS must be a whole number of hours (0 turns the hub's scheduled image update checks off), got %q", os.Getenv("TAINERHUB_UPDATE_CHECK_HOURS"))
	}
	c.UpdateCheckEvery = time.Duration(hours) * time.Hour
	c.DatabaseURL = os.Getenv("TAINERHUB_DATABASE_URL")
	if c.DatabaseURL == "" {
		return c, errors.New("TAINERHUB_DATABASE_URL is required, e.g. postgres://tainerhub@postgres:5432/tainerhub")
	}
	if f := os.Getenv("TAINERHUB_DATABASE_PASSWORD_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return c, fmt.Errorf("read database password file: %w", err)
		}
		c.DBPassword = strings.TrimSpace(string(b))
	}
	// Agents verify the gateway by the hub's pinned CA, not by name, so these
	// names only matter to other TLS clients.
	c.AgentSANs = []string{"localhost", "127.0.0.1"}
	if c.AgentAddr != "" {
		agentHost, _, err := net.SplitHostPort(c.AgentAddr)
		if err != nil {
			return c, fmt.Errorf("TAINERHUB_AGENT_ADDR must be host:port: %w", err)
		}
		c.AgentSANs = append(c.AgentSANs, agentHost)
	}
	for _, s := range strings.Split(os.Getenv("TAINERHUB_AGENT_SANS"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.AgentSANs = append(c.AgentSANs, s)
		}
	}
	for _, s := range strings.Split(os.Getenv("TAINERHUB_TRUSTED_PROXIES"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, err2 := netip.ParseAddr(s)
			if err2 != nil {
				return c, fmt.Errorf("TAINERHUB_TRUSTED_PROXIES: %q is not an IP or CIDR", s)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		c.Trusted = append(c.Trusted, p.Masked())
		if api.TrustedRangeTooBroad(p) {
			// Still applied, so an existing install keeps starting, but a range
			// this wide lets almost anything claim any client IP.
			slog.Warn("TAINERHUB_TRUSTED_PROXIES: range is very broad; list your reverse proxy's own IP instead", "range", p.Masked().String())
		}
	}
	return c, nil
}

func main() {
	// `tainerhub healthcheck` lets Docker check the hub without a shell or curl
	// in the distroless image.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			os.Exit(healthcheck())
		case "setup-link":
			os.Exit(printSetupLink())
		case "db-password":
			os.Exit(printDBPassword())
		}
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel()}))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("tainerhub stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	debugsrv.Start(log)
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	publicURL := "(plain HTTP with passwords; turn on HTTPS and passkeys under Settings)"
	if cfg.PublicURL != nil {
		publicURL = cfg.PublicURL.String()
	}
	log.Info("tainerhub starting", "version", version.Version, "public_url", publicURL, "agent_addr", cfg.AgentAddr)
	if cfg.PublicURL != nil && len(cfg.Trusted) == 0 {
		log.Warn("TAINERHUB_PUBLIC_URL is set but TAINERHUB_TRUSTED_PROXIES is not. Until it is, TainerHub can't see visitors' real IPs (one bad guesser locks everyone out of signing in) or that they used HTTPS (cookies aren't marked Secure). Set it to your reverse proxy's IP")
	}

	var st *store.Store
	if cfg.DBPassword != "" { // TAINERHUB_DATABASE_PASSWORD_FILE: managed by the admin
		st, err = store.Open(ctx, cfg.DatabaseURL, cfg.DBPassword)
	} else {
		open := func(ctx context.Context, pw string) (*store.Store, error) {
			return store.Open(ctx, cfg.DatabaseURL, pw)
		}
		st, err = openManaged(ctx, open, urlPassword(cfg.DatabaseURL), cfg.DataDir, log)
	}
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// A move can't continue after a restart: say so on the stack's page,
	// where its state and what to do next are shown.
	interrupted, err := st.InterruptMoves(ctx)
	if err != nil {
		return fmt.Errorf("check for interrupted stack moves: %w", err)
	} else if len(interrupted) > 0 {
		log.Warn("stack moves were interrupted by the restart; see the stack's page", "count", len(interrupted))
	}

	ca, err := pki.LoadOrCreateCA(filepath.Join(cfg.DataDir, "pki"))
	if err != nil {
		return fmt.Errorf("certificate authority: %w", err)
	}
	srvCert, err := ca.ServerCert(cfg.AgentSANs)
	if err != nil {
		return err
	}

	reg := registry.New()
	// Trends and alerts, from what agents already send (see the monitor package).
	mon := &monitor.Monitor{DB: st, Reg: reg, Log: log.With("component", "monitor"),
		Audit: func(e store.AuditEntry) {
			if err := st.Audit(context.WithoutCancel(ctx), e); err != nil {
				log.Warn("audit write failed", "err", err)
			}
		}}
	// reg.OnEvent is set once the API server exists (see below).
	reg.OnSnapshot = mon.Snapshot
	reg.OnCloned = func(hostID, name string, addrs []string, n int) {
		log.Warn("agent connections keep replacing each other from different addresses: two machines may share one agent certificate",
			"host", name, "host_id", hostID, "replacements", n, "addresses", addrs)
		mon.Activity(context.WithoutCancel(ctx), "securityChange", hostID, name, "",
			"Two machines may be connecting as "+name,
			fmt.Sprintf("Its connection was taken over %d times in %d minutes, from %s. A cloned VM or a restored backup may be running with the same agent certificate, so commands can land on either machine. Turn one off, or remove the host and add it again.",
				n, int(registry.CloneWindow.Minutes()), strings.Join(addrs, ", ")))
	}
	for _, mv := range interrupted { // alert like any failed move
		name := mv.FromHost
		if h, err := st.GetHost(ctx, mv.FromHost); err == nil {
			name = h.Name
		}
		mon.MoveResult(ctx, mv.FromHost, name, mv.StackName, mv.Kind, mv.Error)
	}
	gwStore := &hostWatchStore{Store: st, mon: mon}
	gw := &gateway.Gateway{CA: ca, Store: gwStore, Reg: reg, Log: log.With("component", "gateway")}

	authSvc, err := auth.New(st, cfg.PublicURL, cfg.Trusted, log.With("component", "auth"))
	if err != nil {
		return err
	}
	authSvc.SetupTokenFile = filepath.Join(cfg.DataDir, setupTokenFile)
	// The hub's compose file runs an agent for this server too; enroll it.
	if dir := os.Getenv("TAINERHUB_LOCAL_AGENT_DIR"); dir != "" {
		la := &localAgent{st: st, caFP: ca.Fingerprint(), dataDir: cfg.DataDir, shareDir: dir, log: log.With("component", "local-agent"), now: time.Now,
			renamed: reg.Disconnect} // the agent reconnects within seconds, under its new name
		go la.run(ctx)
	}
	go authSvc.RunSetupTokenLoop(ctx)
	go authSvc.RunSessionJanitor(ctx)
	go runAuditJanitor(ctx, st, cfg.AuditRetention, log)

	apiSrv := &api.Server{Store: st, Auth: authSvc, Reg: reg, CA: ca, Log: log.With("component", "api"), AgentAddr: cfg.AgentAddr, Web: web.Dist(), DataDir: cfg.DataDir,
		HTTPS: api.HTTPSConfig{EnvPublicURL: cfg.PublicURL, EnvTrusted: cfg.Trusted, HTTPPort: httpPort(cfg.HTTPAddr)}}
	apiSrv.Mon = mon
	reg.OnEvent = func(hostID string, ev wire.DockerEvent) {
		if ev.Type == "tainerhub" { // the agent's own notes (start order after Docker started)
			apiSrv.AgentNote(hostID, ev)
			return
		}
		log.Debug("docker event", "host_id", hostID, "action", ev.Action, "container", ev.Name)
		mon.Event(hostID, ev)
	}
	mon.Changed = apiSrv.AlertsChanged
	mon.Unseal = apiSrv.Unseal
	mon.Link = func() string {
		if u := authSvc.PublicURL(); u != nil {
			return u.String()
		}
		return ""
	}
	go mon.Run(ctx)
	// Commands that pull images carry the saved registry logins they need.
	reg.AddAuth = apiSrv.AddRegistryAuth
	gwStore.changed = apiSrv.HostsChanged // set before the gateway starts serving
	// Scheduled image update checks go through the same path as "Check for
	// updates", so they carry the saved registry logins too.
	go (&registry.UpdateChecker{Reg: reg, Every: cfg.UpdateCheckEvery, Log: log.With("component", "update-checks")}).Run(ctx)
	// Opt-in automatic updates, in the maintenance window set under Settings.
	go apiSrv.RunAutoUpdates(ctx)
	// Automatic prune (off until an admin turns it on under Settings).
	go apiSrv.RunAutoPrune(ctx)
	if err := apiSrv.LoadStatsSettings(ctx); err != nil {
		log.Warn("load stats settings", "err", err)
	}
	if err := apiSrv.LoadHTTPSSettings(ctx); err != nil {
		log.Warn("couldn't load the HTTPS settings saved in the UI", "err", err)
	} else if u := authSvc.PublicURL(); cfg.PublicURL == nil && u != nil {
		log.Info("HTTPS turned on under Settings", "public_url", u.String())
	}
	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second, // request bodies; SSE responses are not limited
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	gwSrv := gw.Server(cfg.AgentListen, srvCert)
	// The hub issues itself a 1-year server certificate at start; reissue it
	// before it runs out on a hub that stays up that long.
	gwSrv.TLSConfig.Certificates = nil
	gwSrv.TLSConfig.GetCertificate = ca.RenewingServerCert(srvCert, cfg.AgentSANs, 30*24*time.Hour)
	// Every request's context derives from this one, so cancelling it at
	// shutdown ends long-lived streams promptly.
	reqCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	baseCtx := func(net.Listener) context.Context { return reqCtx }
	httpSrv.BaseContext = baseCtx
	gwSrv.BaseContext = baseCtx

	errc := make(chan error, 2)
	go func() {
		log.Info("web UI and API listening", "addr", cfg.HTTPAddr)
		errc <- httpSrv.ListenAndServe()
	}()
	go func() {
		log.Info("agent gateway listening (mTLS)", "addr", cfg.AgentListen, "ca_fingerprint", ca.Fingerprint())
		errc <- gwSrv.ListenAndServeTLS("", "")
	}()

	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	log.Info("shutting down")
	// Shutdown only waits for requests to finish; event streams and agent
	// streams never do on their own, so end them first instead of sitting
	// out the whole timeout.
	cancelRequests()
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(sctx)
	_ = gwSrv.Shutdown(sctx)
	return nil
}

func healthcheck() int {
	addr := envOr("TAINERHUB_HTTP_ADDR", ":8585")
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "unhealthy:", resp.Status)
		return 1
	}
	return 0
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func logLevel() slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(envOr("TAINERHUB_LOG_LEVEL", "info"))); err != nil {
		return slog.LevelInfo
	}
	return l
}

// urlPassword returns the password in a postgres:// URL, or "".
func urlPassword(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return ""
	}
	pw, _ := u.User.Password()
	return pw
}

const setupTokenFile = "setup_token"

// printSetupLink prints the path of the one-time setup link while no account
// exists yet: `docker exec tainerhub /tainerhub setup-link`.
func printSetupLink() int {
	b, err := os.ReadFile(filepath.Join(envOr("TAINERHUB_DATA_DIR", "/data"), setupTokenFile))
	tok := strings.TrimSpace(string(b))
	if err != nil || tok == "" {
		fmt.Fprintln(os.Stderr, "No setup link: the owner account already exists, or the hub hasn't finished starting (try again in a few seconds).")
		return 1
	}
	fmt.Println("/setup?token=" + tok)
	return 0
}

// printDBPassword prints the database password the hub generated on first
// start: `docker exec tainerhub /tainerhub db-password`.
func printDBPassword() int {
	b, err := os.ReadFile(filepath.Join(envOr("TAINERHUB_DATA_DIR", "/data"), dbPasswordFile))
	if err != nil {
		fmt.Fprintln(os.Stderr, "No saved database password: either the hub hasn't started yet, or you chose your own (DB_PASSWORD).")
		return 1
	}
	fmt.Println(strings.TrimSpace(string(b)))
	return 0
}

func httpPort(addr string) string {
	if _, p, err := net.SplitHostPort(addr); err == nil && p != "" {
		return p
	}
	return "8585"
}

// hostWatchStore is the gateway's store, telling the API when an agent's
// enrollment, hello or disconnect updates its host row, so the cached fleet
// shown to browsers is refreshed right away.
type hostWatchStore struct {
	*store.Store
	changed func()
	mon     *monitor.Monitor
}

// RecordEnrollment also raises the host-added (or, for a host whose old
// certificate stopped working, security) alert.
func (h *hostWatchStore) RecordEnrollment(ctx context.Context, hostID, hostName, remoteIP string, reenrolled bool) error {
	err := h.Store.RecordEnrollment(ctx, hostID, hostName, remoteIP, reenrolled)
	if err == nil && h.mon != nil {
		rule, title := "hostActivity", "Host "+hostName+" was added"
		if reenrolled {
			rule, title = "securityChange", "Host "+hostName+" was enrolled again: its previous agent certificate stopped working"
		}
		go h.mon.Activity(context.WithoutCancel(ctx), rule, hostID, hostName, "", title, "From "+remoteIP+".")
	}
	return err
}

func (h *hostWatchStore) CompleteEnrollment(ctx context.Context, tokenID, hostID, certSerial string) error {
	err := h.Store.CompleteEnrollment(ctx, tokenID, hostID, certSerial)
	if err == nil && h.changed != nil {
		h.changed()
	}
	return err
}

func (h *hostWatchStore) TouchHost(ctx context.Context, hostID string, hello *wire.Hello, at time.Time) error {
	err := h.Store.TouchHost(ctx, hostID, hello, at)
	if err == nil && h.changed != nil {
		h.changed()
	}
	return err
}
