package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/api"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/worker"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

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

func (a *env) cmdServe(args []string) error {
	fs := a.flags("serve")
	listen := fs.String("listen", envOr("KURA_LISTEN", defaultListen), "address to listen on (env KURA_LISTEN)")
	proxies := fs.String("trusted-proxy", os.Getenv("KURA_TRUSTED_PROXY"), "comma-separated CIDR networks whose X-Forwarded-For and X-Forwarded-Proto are believed (env KURA_TRUSTED_PROXY)")
	baseURL := fs.String("base-url", os.Getenv("KURA_BASE_URL"), "public origin of the server, e.g. https://kura.example (env KURA_BASE_URL)")
	drain := fs.Duration("shutdown-timeout", 30*time.Second, "how long running jobs may finish at shutdown")
	noSched := fs.Bool("no-scheduler", false, "do not schedule recurring jobs (dataset updates, scans); jobs are still run when queued through the API")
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

	srv := api.New(api.Config{App: rt, Log: log, TrustedProxies: trusted, BaseURL: *baseURL, Version: version})
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 64 << 10, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok && !tcp.IP.IsLoopback() {
		if n, err := rt.Store.Q().CountUsers(ctx); err == nil && n == 0 {
			log.Warn("listening on a non-loopback address before first-run setup: whoever reaches this port first can create the administrator")
		}
	}
	log.Info("kura is listening", "addr", ln.Addr().String(), "version", version)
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
func healthcheck(args []string, errOut *os.File) int {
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
