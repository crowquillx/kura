package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestJobStateOnTheStream: a job's state changes reach an open stream as
// job.state messages, named and plain, without an id; they are not rows of
// the event log.
func TestJobStateOnTheStream(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	key := h.want(h.do("POST", "/auth/api-keys", M{"name": "stream"}), 201).Body["key"].(string)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.ts.URL+Prefix+"/events/stream", nil)
	req.Header.Set(apiKeyHeader, key)
	res, err := (&http.Client{}).Do(req)
	h.must(err)
	defer res.Body.Close()
	type message struct {
		id, event string
		data      map[string]any
	}
	msgs := make(chan message, 256)
	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(res.Body)
		var m message
		first := true
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if m.event != "" {
					msgs <- m
				}
				m = message{}
			case strings.HasPrefix(line, ":") && first:
				first = false
				close(ready)
			case strings.HasPrefix(line, "id: "):
				m.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				m.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(line[6:]), &m.data)
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not open")
	}
	job := h.runJob("/identifications/rerun", M{"all": true})
	id := job["id"].(float64)
	named, plain := map[string]bool{}, map[string]bool{}
	deadline := time.After(10 * time.Second)
	for !(named["succeeded"] && plain["succeeded"]) {
		select {
		case m := <-msgs:
			payload, _ := m.data["payload"].(map[string]any)
			if m.data["kind"] != "job.state" || payload["job_id"] != id {
				continue
			}
			if m.id != "" || m.data["id"] != nil {
				t.Errorf("a job.state message carries an id: %+v", m)
			}
			if payload["kind"] != "identify_rerun" || payload["updated_at"] == "" {
				t.Errorf("payload: %v", payload)
			}
			state, _ := payload["state"].(string)
			switch m.event {
			case "job.state":
				named[state] = true
			case "message":
				plain[state] = true
			default:
				t.Errorf("event name %q", m.event)
			}
		case <-deadline:
			t.Fatalf("no job.state for the end of job %v: named %v, plain %v", id, named, plain)
		}
	}
	// Not in the event log.
	if r := h.want(h.do("GET", "/events?kind=job.state", nil), 200); r.Body["total"] != float64(0) {
		t.Errorf("job.state was written to the event log: %s", r.Raw)
	}
}
