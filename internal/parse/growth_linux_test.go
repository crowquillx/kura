package parse

import (
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestLongInputs guards against rules that are quadratic in the token count.
// It compares the work for an input with the work for one eight times as
// long: about 8 times for a linear parser, 64 for a quadratic one. The work
// is the memory allocated, which hardly varies, and the processor time of
// this thread, which a busy machine changes far less than the clock's.
func TestLongInputs(t *testing.T) {
	units := []string{
		"OP ", "a-", "- 01 ", "[x] ", "(a b) ", "1080p 720p ", "S01E01 ", "Menu - ", "x264-", "[1080p][720p]",
		"a / ", "01-", "v2 ", "END ", "[", "]", "(", "【", "1.", "E01", "Season 2 ", "[tvdbid-1]", "{x}", "第1話 ",
		"- ED ", "Dual ", "漢 ", "II - ", "[01]", "(2019) ", "2019 ", "5.1 ", "CR ", "a/", "No 8 ", "x ",
	}
	for _, u := range units {
		cpu, mem := growth(t, ParsePath, u)
		// Whatever disturbs a measurement only adds to it: a rule that is
		// quadratic is over the limit every time.
		for try := 0; try < 4 && (cpu > maxGrowth || mem > maxGrowth); try++ {
			cpu, mem = growth(t, ParsePath, u)
		}
		t.Logf("unit %q: processor time x%.1f, memory x%.1f", u, cpu, mem)
		if cpu > maxGrowth || mem > maxGrowth {
			t.Errorf("unit %q: 8 times the input took %.0f times the processor time and %.0f times the memory", u, cpu, mem)
		}
	}
}

// TestGrowthSeesQuadraticWork: the measure of TestLongInputs has to tell a
// quadratic rule from a linear one, also a cheap one that allocates nothing.
func TestGrowthSeesQuadraticWork(t *testing.T) {
	quadratic := func(in string) Result {
		words := strings.Fields(in)
		for i := range words {
			for j := range words {
				if len(words[j]) != len(words[i]) {
					t.Fatal("the words differ")
				}
			}
		}
		return ParsePath(in)
	}
	cpu, _ := growth(t, quadratic, "x ")
	t.Logf("processor time x%.1f", cpu)
	if cpu <= maxGrowth {
		t.Errorf("a quadratic rule took only %.0f times the processor time", cpu)
	}
}

const maxGrowth = 20

// growth returns how many times the processor time and the allocated memory
// of parse grow from 2,500 repeats of unit to 20,000. A ratio of two tiny
// amounts says nothing, so a little is added to the smaller one.
func growth(t *testing.T, parse func(string) Result, unit string) (cpu, mem float64) {
	t.Helper()
	const small, large = 2500, 20000
	// The collector's work depends on the heap and not on the parser, and
	// runs on other threads.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	measure := func(n int) (time.Duration, uint64) {
		in := strings.Repeat(unit, n)
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := threadCPU(t)
		r := parse(in)
		spent := threadCPU(t) - start
		runtime.ReadMemStats(&after)
		checkInvariants(t, in, r)
		return spent, after.TotalAlloc - before.TotalAlloc
	}
	s1, b1 := measure(small)
	s2, b2 := measure(large)
	return float64(s2) / float64(s1+time.Millisecond), float64(b2) / float64(b1+64<<10)
}

// threadCPU is the processor time this thread has used.
func threadCPU(t *testing.T) time.Duration {
	t.Helper()
	const rusageThread = 1 // RUSAGE_THREAD
	var r syscall.Rusage
	if err := syscall.Getrusage(rusageThread, &r); err != nil {
		t.Fatal(err)
	}
	return time.Duration(r.Utime.Nano() + r.Stime.Nano())
}
