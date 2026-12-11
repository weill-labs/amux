//go:build race

package vt

// raceEnabled reports whether the race detector is on. It slows the
// randomized fast-path comparison about 50x, so that test runs fewer seeds.
const raceEnabled = true
