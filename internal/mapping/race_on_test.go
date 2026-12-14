//go:build race

package mapping

// raceEnabled relaxes the timing target: the race detector slows parsing about tenfold.
const raceEnabled = true
