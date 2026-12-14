package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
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

// TestEventStreamFormat: ?format= selects which of the two forms of a
// message the stream sends. The default is both, as before the parameter
// existed.
func TestEventStreamFormat(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	key := h.want(h.do("POST", "/auth/api-keys", M{"name": "stream"}), 201).Body["key"].(string)
	h.runJob("/identifications/rerun", M{"all": true})
	// The replay after ID 0 is the whole log: a fixed set to count in.
	log := h.want(h.do("GET", "/events?limit=1", nil), 200)
	total := int(log.Body["total"].(float64))
	last := log.Body["items"].([]any)[0].(map[string]any)["id"].(float64)
	if total < 2 {
		t.Fatalf("the log holds %d events, the test needs some", total)
	}

	cases := []struct {
		query        string
		named, plain int // forms per event
	}{
		{"", 1, 1},
		{"&format=both", 1, 1},
		{"&format=named", 1, 0},
		{"&format=message", 0, 1},
	}
	for _, c := range cases {
		t.Run("format"+c.query, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", h.ts.URL+Prefix+"/events/stream?last_event_id=0"+c.query, nil)
			req.Header.Set(apiKeyHeader, key)
			res, err := (&http.Client{}).Do(req)
			h.must(err)
			defer res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatalf("status %d", res.StatusCode)
			}
			named, plain := map[string]int{}, map[string]int{}
			var id, event string
			var data map[string]any
			sc := bufio.NewScanner(res.Body)
			sc.Buffer(make([]byte, 64<<10), 4<<20)
			wantLast := c.named + c.plain
			lastID := fmt.Sprint(int64(last))
			for sc.Scan() && named[lastID]+plain[lastID] < wantLast {
				line := sc.Text()
				switch {
				case strings.HasPrefix(line, "id: "):
					id = line[4:]
				case strings.HasPrefix(line, "event: "):
					event = line[7:]
				case strings.HasPrefix(line, "data: "):
					data = nil
					_ = json.Unmarshal([]byte(line[6:]), &data)
				case line == "" && event != "":
					// job.state messages carry no id and are not counted;
					// they follow the same selection.
					if event == "message" {
						if c.plain == 0 {
							t.Errorf("a plain message on a named stream: %v", data)
						}
						if id != "" {
							plain[id]++
						}
					} else {
						if c.named == 0 {
							t.Errorf("a named message (%s) on a plain stream", event)
						}
						if data["kind"] != event {
							t.Errorf("event %q carries kind %v", event, data["kind"])
						}
						if id != "" {
							named[id]++
						}
					}
					if id != "" && fmt.Sprint(data["id"]) != id {
						t.Errorf("SSE id %s, data id %v", id, data["id"])
					}
					id, event = "", ""
				}
			}
			if named[lastID]+plain[lastID] < wantLast {
				t.Fatalf("the stream ended before event %s: %v", lastID, sc.Err())
			}
			if len(named) != total*c.named || len(plain) != total*c.plain {
				t.Errorf("%d events: %d named, %d plain", total, len(named), len(plain))
			}
			for id, n := range named {
				if n != 1 {
					t.Errorf("event %s was sent %d times under its kind", id, n)
				}
			}
			for id, n := range plain {
				if n != 1 {
					t.Errorf("event %s was sent %d times as a message", id, n)
				}
			}
		})
	}
	if r := h.do("GET", "/events/stream?format=xml", nil); r.Status != 400 {
		t.Errorf("an unknown format: %d %s", r.Status, r.Raw)
	}
}
