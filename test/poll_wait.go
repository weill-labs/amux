package test

import "time"

// pollFor calls fetch now and then every interval until it reports ok or
// timeout passes. It returns the last value fetched and whether it matched;
// fetch runs one final time once the deadline has passed.
//
// Use it for state that has no change signal to wait on (command output,
// files, processes). Prefer cmdHarness.waitForCaptureJSON or waitForFunc for
// capture state, which re-check on layout changes.
func pollFor[T any](timeout, interval time.Duration, fetch func() (T, bool)) (T, bool) {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		got, ok := fetch()
		if ok || !time.Now().Before(deadline) {
			return got, ok
		}
		select {
		case <-ticker.C:
		case <-time.After(time.Until(deadline)):
		}
	}
}
