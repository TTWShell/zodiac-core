package cli

import (
	"bytes"
	"testing"
)

func TestVersion(t *testing.T) {
	for _, tc := range []struct{ version, want string }{
		{"v1.2.3", "zodiac version v1.2.3\n"},
		{"", "zodiac version (devel)\n"},
	} {
		cmd := newRootCommand(tc.version)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--version"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); got != tc.want {
			t.Errorf("version %q: got %q, want %q", tc.version, got, tc.want)
		}
	}
}
