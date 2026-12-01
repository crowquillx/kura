package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/anidb"
)

var latencyBuckets = []float64{0.005, 0.025, 0.1, 0.5, 2.5, 10}

type httpSeries struct {
	count   uint64
	sum     float64
	buckets []uint64
}

// httpMetrics counts requests by method, route pattern and status.
type httpMetrics struct {
	mu     sync.Mutex
	counts map[[3]string]uint64
	lat    map[string]*httpSeries // by route
}

func newHTTPMetrics() *httpMetrics {
	return &httpMetrics{counts: map[[3]string]uint64{}, lat: map[string]*httpSeries{}}
}

func (m *httpMetrics) record(method, route string, status int, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[[3]string{method, route, fmt.Sprint(status)}]++
	s := m.lat[route]
	if s == nil {
		s = &httpSeries{buckets: make([]uint64, len(latencyBuckets))}
		m.lat[route] = s
	}
	sec := d.Seconds()
	s.count++
	s.sum += sec
	for i, b := range latencyBuckets {
		if sec <= b {
			s.buckets[i]++
		}
	}
}

func label(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)
}

// handleMetrics writes the Prometheus text exposition format.
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) error {
	ctx, q := r.Context(), s.app.Store.R()
	var b strings.Builder
	head := func(name, typ, help string) { fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ) }

	io, err := q.SumIOCounters(ctx)
	if err != nil {
		return err
	}
	roots, err := q.ListStorageRoots(ctx)
	if err != nil {
		return err
	}
	live := s.app.LiveIO()
	type rootIO struct {
		name                       string
		ops                        map[string]uint64
		errors, notExist, timeouts uint64
		latency                    float64
		contentOpens, contentBytes uint64
	}
	byName := map[string]*rootIO{}
	var order []string
	for _, c := range io {
		byName[c.RootName] = &rootIO{name: c.RootName, ops: map[string]uint64{"readdir": uint64(c.ReaddirCalls), "lstat": uint64(c.LstatCalls),
			"stat": uint64(c.StatCalls), "readlink": uint64(c.ReadlinkCalls)}, errors: uint64(c.Errors), notExist: uint64(c.NotExist),
			timeouts: uint64(c.Timeouts), latency: float64(c.LatencyNs) / 1e9, contentOpens: uint64(c.ContentOpens), contentBytes: uint64(c.ContentBytesRead)}
		order = append(order, c.RootName)
	}
	for _, root := range roots {
		st, ok := live[root.ID]
		v := byName[root.Name]
		if !ok || v == nil {
			continue
		}
		v.ops["readdir"] += st.ReadDir.Calls
		v.ops["lstat"] += st.Lstat.Calls
		v.ops["stat"] += st.Stat.Calls
		v.ops["readlink"] += st.Readlink.Calls
		for _, o := range []struct {
			Errors, NotExist, Timeouts uint64
			Latency                    time.Duration
		}{{st.ReadDir.Errors, st.ReadDir.NotExist, st.ReadDir.Timeouts, st.ReadDir.Latency}, {st.Lstat.Errors, st.Lstat.NotExist, st.Lstat.Timeouts, st.Lstat.Latency},
			{st.Stat.Errors, st.Stat.NotExist, st.Stat.Timeouts, st.Stat.Latency}, {st.Readlink.Errors, st.Readlink.NotExist, st.Readlink.Timeouts, st.Readlink.Latency}} {
			v.errors += o.Errors
			v.notExist += o.NotExist
			v.timeouts += o.Timeouts
			v.latency += o.Latency.Seconds()
		}
		v.contentOpens += st.ContentOpens
		v.contentBytes += st.ContentBytesRead
	}
	head("kura_fsmeta_ops_total", "counter", "Metadata calls (readdir, lstat, stat, readlink) made per storage root, by imports and by probes.")
	for _, n := range order {
		for _, op := range []string{"lstat", "readdir", "readlink", "stat"} {
			fmt.Fprintf(&b, "kura_fsmeta_ops_total{root=\"%s\",op=\"%s\"} %d\n", label(n), op, byName[n].ops[op])
		}
	}
	head("kura_fsmeta_errors_total", "counter", "Metadata calls that returned an error, per storage root. Includes not-exist and timeouts.")
	for _, n := range order {
		fmt.Fprintf(&b, "kura_fsmeta_errors_total{root=\"%s\"} %d\n", label(n), byName[n].errors)
	}
	head("kura_fsmeta_not_exist_total", "counter", "Metadata calls that found nothing at the path, per storage root.")
	for _, n := range order {
		fmt.Fprintf(&b, "kura_fsmeta_not_exist_total{root=\"%s\"} %d\n", label(n), byName[n].notExist)
	}
	head("kura_fsmeta_timeouts_total", "counter", "Metadata calls that timed out, per storage root.")
	for _, n := range order {
		fmt.Fprintf(&b, "kura_fsmeta_timeouts_total{root=\"%s\"} %d\n", label(n), byName[n].timeouts)
	}
	head("kura_fsmeta_latency_seconds_total", "counter", "Total time spent in metadata calls, per storage root.")
	for _, n := range order {
		fmt.Fprintf(&b, "kura_fsmeta_latency_seconds_total{root=\"%s\"} %g\n", label(n), byName[n].latency)
	}
	var opens, bytesRead uint64
	for _, n := range order {
		opens += byName[n].contentOpens
		bytesRead += byName[n].contentBytes
	}
	head("kura_media_content_opens_total", "counter", "Media files opened by Kura. Always 0 by construction: the filesystem interface Kura uses has no open or read operation, so nothing can increment this.")
	fmt.Fprintf(&b, "kura_media_content_opens_total %d\n", opens)
	head("kura_media_content_bytes_read_total", "counter", "Bytes of media content read by Kura. Always 0 by construction, for the same reason as kura_media_content_opens_total.")
	fmt.Fprintf(&b, "kura_media_content_bytes_read_total %d\n", bytesRead)

	jobs, err := q.CountJobsByState(ctx)
	if err != nil {
		return err
	}
	head("kura_jobs", "gauge", "Jobs in the jobs table by kind and state.")
	for _, j := range jobs {
		fmt.Fprintf(&b, "kura_jobs{kind=\"%s\",state=\"%s\"} %d\n", label(j.Kind), label(j.State), j.N)
	}
	idents, err := q.CountIdentificationsByStatusTier(ctx)
	if err != nil {
		return err
	}
	head("kura_identifications", "gauge", "Current identifications by status and tier.")
	for _, i := range idents {
		fmt.Fprintf(&b, "kura_identifications{status=\"%s\",tier=\"%s\"} %d\n", label(i.Status), label(i.Tier), i.N)
	}

	s.metrics.mu.Lock()
	keys := make([][3]string, 0, len(s.metrics.counts))
	for k := range s.metrics.counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return strings.Join(keys[i][:], "\x00") < strings.Join(keys[j][:], "\x00") })
	head("kura_http_requests_total", "counter", "HTTP requests by method, route pattern and status code.")
	for _, k := range keys {
		fmt.Fprintf(&b, "kura_http_requests_total{method=\"%s\",route=\"%s\",code=\"%s\"} %d\n", label(k[0]), label(k[1]), k[2], s.metrics.counts[k])
	}
	routes := make([]string, 0, len(s.metrics.lat))
	for k := range s.metrics.lat {
		routes = append(routes, k)
	}
	sort.Strings(routes)
	head("kura_http_request_duration_seconds", "histogram", "HTTP request duration by route pattern.")
	for _, rt := range routes {
		se := s.metrics.lat[rt]
		for i, le := range latencyBuckets {
			fmt.Fprintf(&b, "kura_http_request_duration_seconds_bucket{route=\"%s\",le=\"%g\"} %d\n", label(rt), le, se.buckets[i])
		}
		fmt.Fprintf(&b, "kura_http_request_duration_seconds_bucket{route=\"%s\",le=\"+Inf\"} %d\n", label(rt), se.count)
		fmt.Fprintf(&b, "kura_http_request_duration_seconds_sum{route=\"%s\"} %g\n", label(rt), se.sum)
		fmt.Fprintf(&b, "kura_http_request_duration_seconds_count{route=\"%s\"} %d\n", label(rt), se.count)
	}
	s.metrics.mu.Unlock()

	head("kura_event_streams", "gauge", "Open Server-Sent Events streams.")
	fmt.Fprintf(&b, "kura_event_streams %d\n", s.streams.Load())

	out := s.app.Outbound()
	okeys := make([][2]string, 0, len(out))
	for k := range out {
		okeys = append(okeys, k)
	}
	sort.Slice(okeys, func(i, j int) bool { return okeys[i][0]+"\x00"+okeys[i][1] < okeys[j][0]+"\x00"+okeys[j][1] })
	head("kura_outbound_requests_total", "counter", "Outbound requests by integration and outcome, since start-up.")
	for _, k := range okeys {
		fmt.Fprintf(&b, "kura_outbound_requests_total{integration=\"%s\",outcome=\"%s\"} %d\n", label(k[0]), label(k[1]), out[k])
	}
	if ast, err := s.app.AniDBStatus(ctx); err == nil {
		head("kura_anidb_requests_total", "counter", "Requests sent to AniDB by channel (http, udp, images) and outcome, since start-up.")
		for _, c := range ast.Requests {
			fmt.Fprintf(&b, "kura_anidb_requests_total{channel=\"%s\",outcome=\"%s\"} %d\n", label(c.Channel), label(c.Label), c.N)
		}
		head("kura_anidb_cache_hits_total", "counter", "AniDB answers served from Kura's cache without a request, by channel, since start-up.")
		for _, c := range ast.CacheHits {
			fmt.Fprintf(&b, "kura_anidb_cache_hits_total{channel=\"%s\"} %d\n", label(c.Channel), c.N)
		}
		head("kura_anidb_backoffs_total", "counter", "Back-offs entered by channel and kind (banned, server, timeout, auth, client), since start-up.")
		for _, c := range ast.Backoffs {
			fmt.Fprintf(&b, "kura_anidb_backoffs_total{channel=\"%s\",kind=\"%s\"} %d\n", label(c.Channel), label(c.Label), c.N)
		}
		limiters := []struct {
			name string
			st   anidb.LimiterStatus
		}{{"http", ast.HTTP}, {"images", ast.Images}, {"udp", ast.UDP}}
		flag := func(v bool) int {
			if v {
				return 1
			}
			return 0
		}
		head("kura_anidb_backoff_active", "gauge", "1 while a channel sends nothing because of a back-off.")
		for _, l := range limiters {
			fmt.Fprintf(&b, "kura_anidb_backoff_active{channel=\"%s\"} %d\n", l.name, flag(l.st.BackoffUntil != nil))
		}
		head("kura_anidb_banned", "gauge", "1 while a channel is in the back-off that follows a ban reply.")
		for _, l := range limiters {
			fmt.Fprintf(&b, "kura_anidb_banned{channel=\"%s\"} %d\n", l.name, flag(l.st.Banned))
		}
		head("kura_anidb_budget_used", "gauge", "Requests counted against today's budget, by channel.")
		for _, l := range limiters {
			fmt.Fprintf(&b, "kura_anidb_budget_used{channel=\"%s\"} %d\n", l.name, l.st.UsedToday)
		}
		head("kura_anidb_queue_length", "gauge", "Anime whose metadata is due plus file lookups that are due.")
		fmt.Fprintf(&b, "kura_anidb_queue_length %d\n", ast.QueueLength)
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, err = w.Write([]byte(b.String()))
	return err
}
