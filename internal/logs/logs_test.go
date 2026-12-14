package logs

import "testing"

func TestDetectLevel(t *testing.T) {
	cases := map[string]string{
		`{"level":"warn","msg":"x"}`: "WARN",
		`{"severity":"ERROR"}`:       "ERROR",
		`2026-01-01 INFO started`:    "INFO",
		`[ERROR] db timeout`:         "ERROR",
		`level=debug foo`:            "DEBUG",
		`plain line`:                 "INFO",
		`WARNING: disk almost full`:  "WARN",
	}
	for in, want := range cases {
		if got := DetectLevel(in); got != want {
			t.Errorf("%q: got %s want %s", in, got, want)
		}
	}
}
