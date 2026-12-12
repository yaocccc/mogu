// Package require provides fatal assertions for Mogu tests. Pass only cheap,
// side-effect-free diagnostics. Leave expensive failure reporting in the test.
package require

import "testing"

// NoError stops the test if err is non-nil.
func NoError(t testing.TB, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// That requires ok, reporting details with t.Fatal on failure.
func That(t testing.TB, ok bool, details ...any) {
	if !ok {
		t.Helper()
		t.Fatal(details...)
	}
}

// Thatf requires ok, reporting a formatted diagnostic on failure.
func Thatf(t testing.TB, ok bool, format string, args ...any) {
	if !ok {
		t.Helper()
		t.Fatalf(format, args...)
	}
}
