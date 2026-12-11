//go:build race

package vt

// raceEnabled reports whether the race detector is on. It slows the
// randomized single-goroutine tests (fast-path comparison, scrollback round
// trips) by 10-50x without finding anything, so they run fewer seeds.
const raceEnabled = true
