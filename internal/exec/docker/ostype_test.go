//go:build docker

package docker

import (
	"testing"

	"github.com/kiril/glci/internal/exec"
)

func TestShellForOSType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		osType string
		shell  exec.Shell
		err    string
		why    string
	}{
		{"linux", exec.ShellBash, "", "linux daemon runs bash"},
		{"freebsd", exec.ShellBash, "", "gitlab-runner validateOSType accepts freebsd (docker.go:1621)"},
		{"windows", exec.ShellPowerShell, "", "windows daemon runs powershell"},
		{"", "", "unsupported os type: ", "an empty answer is not a known os"},
		{"darwin", "", "unsupported os type: darwin", "any other os is named in the error"},
		{"Linux", "", "unsupported os type: Linux", "the daemon reports lowercase, no folding"},
		{"Windows", "", "unsupported os type: Windows", "no case folding for windows either"},
	}
	for _, tt := range tests {
		t.Run(tt.osType, func(t *testing.T) {
			t.Parallel()

			shell, err := shellForOSType(tt.osType)
			switch {
			case tt.err == "" && err != nil:
				t.Errorf("shellForOSType(%q) error = %v, want nil (%s)", tt.osType, err, tt.why)
			case tt.err != "" && (err == nil || err.Error() != tt.err):
				t.Errorf("shellForOSType(%q) error = %v, want %q (%s)", tt.osType, err, tt.err, tt.why)
			}
			if shell != tt.shell {
				t.Errorf("shellForOSType(%q) shell = %q, want %q (%s)", tt.osType, shell, tt.shell, tt.why)
			}
		})
	}
}
