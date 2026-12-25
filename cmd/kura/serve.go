package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/api"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/worker"
)

// version, commit and date are set at build time with
// -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
// commit is the short hash of the built commit and date the build time in
// UTC (RFC 3339); a build that does not pass them reports "unknown".
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

// versionLine is what `kura version` and `kura --version` print.
func versionLine() string {
	return fmt.Sprintf("kura %s (commit %s, built %s)", version, commit, date)
}

const defaultListen = "127.0.0.1:8484"

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// parsePrefixes reads a comma-separated list of networks or single
// addresses.
func parsePrefixes(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q is not an address or a CIDR network", part)
		}
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// listFlag collects a repeatable flag; each value may also hold several
// entries separated by commas.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*l = append(*l, part)
		}
	}
	return nil
}

const setupTokenFile = "setup-token"

// prepareSetupToken handles the one-time first-run token. While no user
// exists it makes a fresh token on every start, writes it to
// <data dir>/setup-token with mode 0600 and returns it; the caller logs it.
// Once a user exists the file is removed and "" is returned.
func prepareSetupToken(dataDir string, users int64) (string, error) {
	path := filepath.Join(dataDir, setupTokenFile)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("remove the old setup token: %w", err)
	}
	if users > 0 {
		return "", nil
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	// O_EXCL after the remove: the file is created here, with this mode, and
	// is never an existing file or link that someone else put in its place.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //kura:allow-content-io writes Kura's own setup token into its data directory; never media
	if err != nil {
		return "", fmt.Errorf("write the setup token: %w", err)
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		f.Close()
		return "", fmt.Errorf("write the setup token: %w", err)
	}
	return token, f.Close()
}

// allowedHosts builds the Host allow-list from the flags. The loopback
// names are always accepted by the server. A specific listen address is
// accepted by name; a wildcard listen address stands for every address of
// the machine, which cannot be listed, so Host values that are IP address
// literals are accepted then.
func allowedHosts(listen string, extra []string) (hosts []string, anyIP bool) {
	hosts = append(hosts, extra...)
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return hosts, false
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		return hosts, true
	}
	return append(hosts, host), false
}

func (a *env) cmdServe(args []string) error {
	fs := a.flags("serve")
	listen := fs.String("listen", envOr("KURA_LISTEN", defaultListen), "address to listen on (env KURA_LISTEN)")
	proxies := fs.String("trusted-proxy", os.Getenv("KURA_TRUSTED_PROXY"), "comma-separated CIDR networks whose X-Forwarded-For and X-Forwarded-Proto are believed (env KURA_TRUSTED_PROXY)")
	baseURL := fs.String("base-url", os.Getenv("KURA_BASE_URL"), "public origin of the server, e.g. https://kura.example (env KURA_BASE_URL)")
	drain := fs.Duration("shutdown-timeout", 30*time.Second, "how long running jobs may finish at shutdown")
	noSched := fs.Bool("no-scheduler", false, "do not schedule recurring jobs (dataset updates, scans); jobs are still run when queued through the API")
	var hostFlag listFlag
	_ = hostFlag.Set(os.Getenv("KURA_ALLOWED_HOSTS"))
	fs.Var(&hostFlag, "allowed-host", "host name or address the server answers to, without a port; repeatable, or comma-separated (env KURA_ALLOWED_HOSTS). "+
		"Without it the server answers to every Host, as fits a home network. With it, only loopback names, the listen address, the host of --base-url and these names are accepted; other Host values get 421. \"*\" accepts every host")
	if err := fs.Parse(args); err != nil {
		return err
	}
	trusted, err := parsePrefixes(*proxies)
	if err != nil {
		return err
	}
	if *baseURL != "" {
		u, err := url.Parse(*baseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("--base-url %q must be an http or https origin", *baseURL)
		}
	}
	ctx, rt, log := a.ctx, a.app, a.log

	if err := rt.Reload(ctx); err != nil {
		if !errors.Is(err, datasets.ErrNoActive) {
			return fmt.Errorf("load datasets: %w", err)
		}
		log.Warn("no mapping dataset is loaded yet; the scheduler fetches them unless it is disabled")
	}
	// The address is taken before anything is changed: a second server on the
	// same data directory must fail here, not after it replaced the running
	// server's setup token or took a job. Requests are served further down,
	// once the journal is recovered.
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	users, err := rt.Store.Q().CountUsers(ctx)
	if err != nil {
		return err
	}
	setupToken, err := prepareSetupToken(a.dataDir, users)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	w := worker.New(worker.Config{Store: rt.Store, Owner: fmt.Sprintf("serve:%s:%d", host, os.Getpid()), Handlers: rt.Handlers(),
		// Journal recovery comes first: no job may plan against a tree with
		// an operation of unknown outcome.
		Before: rt.RecoverAll, Log: log})
	rt.SetWake(w.Wake)
	if err := w.Start(ctx); err != nil {
		return err
	}
	schedCtx, stopSched := context.WithCancel(ctx)
	defer stopSched()
	if !*noSched {
		go (&worker.Scheduler{Store: rt.Store, Plan: rt.Schedules, Wake: w.Wake, Log: log}).Run(schedCtx)
	}

	hosts, anyIP := allowedHosts(*listen, hostFlag)
	if len(hostFlag) == 0 {
		// No names given: Kura sits on a home network and is reached by
		// whatever name the network gives it (http://kura, a MagicDNS name,
		// an address), so the Host check is off (ADR 0025).
		hosts, anyIP = []string{"*"}, true
	}
	srv := api.New(api.Config{App: rt, Log: log, TrustedProxies: trusted, BaseURL: *baseURL, Version: version, Commit: commit, BuildDate: date,
		AllowedHosts: hosts, AllowIPHosts: anyIP, SetupToken: setupToken,
		OnSetup: func() {
			// One-time: the token is useless once the administrator exists.
			if err := os.Remove(filepath.Join(a.dataDir, setupTokenFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Warn("remove the setup token file", "error", err)
			}
		}})
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 64 << 10, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	if setupToken != "" {
		// The token is meant to be read here: it is the proof that whoever
		// completes first-run setup from another machine can read this log
		// or the data directory. The attribute is named so that the log
		// redaction, which hides attributes named "token", leaves it alone.
		log.Warn("no user exists yet: first-run setup from outside the local network needs this one-time setup token; setup from this machine or the local network does not",
			"setup_code", setupToken, "file", filepath.Join(a.dataDir, setupTokenFile))
	}
	log.Info("kura is listening", "addr", ln.Addr().String(), "version", version, "commit", commit, "build_date", date, "allowed_hosts", strings.Join(hosts, ","), "any_ip_host", anyIP)
	serveErr := make(chan error, 1)
	go func() { serveErr <- hs.Serve(ln) }()

	select {
	case err = <-serveErr:
	case <-ctx.Done():
		err = nil
	}
	log.Info("shutting down")
	stopSched()
	srv.Close() // ends the event streams, which Shutdown would wait for
	httpCtx, cancelHTTP := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelHTTP()
	if serr := hs.Shutdown(httpCtx); serr != nil {
		log.Warn("http shutdown", "error", serr)
	}
	jobCtx, cancelJobs := context.WithTimeout(context.Background(), *drain)
	defer cancelJobs()
	if werr := w.Shutdown(jobCtx); werr != nil {
		log.Warn("worker shutdown", "error", werr)
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// healthcheck asks a running server for /api/v1/health and reports through
// the exit code. It exists because the container image has no shell and no
// HTTP client.
func healthcheck(args []string, errOut io.Writer) int {
	fs := flag.NewFlagSet("kura healthcheck", flag.ContinueOnError)
	fs.SetOutput(errOut)
	addr := fs.String("addr", envOr("KURA_LISTEN", defaultListen), "address the server listens on (env KURA_LISTEN)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	host, port, err := net.SplitHostPort(*addr)
	if err != nil {
		fmt.Fprintf(errOut, "kura healthcheck: %v\n", err)
		return 2
	}
	// A wildcard listen address is reached through loopback.
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get("http://" + net.JoinHostPort(host, port) + api.Prefix + "/health")
	if err != nil {
		fmt.Fprintf(errOut, "kura healthcheck: %v\n", err)
		return 1
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintf(errOut, "kura healthcheck: HTTP %d\n", res.StatusCode)
		return 1
	}
	return 0
}
