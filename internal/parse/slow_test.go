package parse

import (
	"strings"
	"testing"
	"time"
)

// TestLongInputs guards against rules that are quadratic in the token count.
func TestLongInputs(t *testing.T) {
	units := []string{
		"OP ", "a-", "- 01 ", "[x] ", "(a b) ", "1080p 720p ", "S01E01 ", "Menu - ", "x264-", "[1080p][720p]",
		"a / ", "01-", "v2 ", "END ", "[", "]", "(", "【", "1.", "E01", "Season 2 ", "[tvdbid-1]", "{x}", "第1話 ",
		"- ED ", "Dual ", "漢 ", "II - ", "[01]", "(2019) ", "2019 ", "5.1 ", "CR ", "a/", "No 8 ", "x ",
	}
	for _, u := range units {
		in := strings.Repeat(u, 20000)
		start := time.Now()
		r := ParsePath(in)
		checkInvariants(t, in, r)
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("unit %q x20000 took %v", u, d)
		}
	}
}
