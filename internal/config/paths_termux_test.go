package config

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestResolveTermuxBasePrecedence(t *testing.T) {
	cases := []struct {
		name    string
		prefix  string
		home    string
		homeErr error
		want    string
	}{
		{
			name:   "PREFIX wins over HOME",
			prefix: "/data/data/com.termux/files/usr",
			home:   "/home/tester",
			want:   "/data/data/com.termux/files/usr",
		},
		{
			name: "HOME fallback when PREFIX is unset",
			home: "/home/tester",
			want: filepath.Join("/home/tester", ".certwarden"),
		},
		{
			name:    "Android fallback when HOME is unavailable",
			homeErr: errors.New("no home"),
			want:    "/data/data/com.termux/files/usr",
		},
		{
			name: "Android fallback when HOME is empty",
			want: "/data/data/com.termux/files/usr",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveTermuxBase(tc.prefix, tc.home, tc.homeErr); got != tc.want {
				t.Fatalf("resolveTermuxBase(%q, %q, %v) = %q, want %q", tc.prefix, tc.home, tc.homeErr, got, tc.want)
			}
		})
	}
}
