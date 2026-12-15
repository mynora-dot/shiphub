package api

import "testing"

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v0.0.6", "v0.0.7", true},
		{"0.0.6", "v0.0.7", true},
		{"v0.0.7", "v0.0.7", false},
		{"v0.0.8", "v0.0.7", false},
		{"dev", "v0.0.7", false},
		{"v0.0.6", "", false},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.current, tc.latest); got != tc.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
		}
	}
}
