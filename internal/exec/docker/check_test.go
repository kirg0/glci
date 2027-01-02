//go:build docker

package docker

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/testfs"
)

func TestJobContainerCheckProjectDir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		shell exec.Shell
		dir   string
		ok    bool
		why   string
	}{
		{"bash posix", exec.ShellBash, "/builds/x", true, "posix absolute path"},
		{"bash relative", exec.ShellBash, "builds/x", false, "relative path"},
		{"bash empty", exec.ShellBash, "", false, "empty path"},
		{"powershell backslash", exec.ShellPowerShell, `C:\builds\x`, true, "drive letter with backslashes"},
		{"powershell slash", exec.ShellPowerShell, "c:/builds/x", true, "drive letter with forward slashes"},
		{"powershell drive root", exec.ShellPowerShell, `D:\`, true, "drive root"},
		{"powershell posix", exec.ShellPowerShell, "/builds/x", false, "posix path has no drive"},
		{"powershell relative", exec.ShellPowerShell, `builds\x`, false, "relative path"},
		{"powershell drive relative", exec.ShellPowerShell, "C:builds", false, "drive-relative path"},
		{"powershell rooted", exec.ShellPowerShell, `\builds`, false, "rooted path without drive"},
		{"powershell empty", exec.ShellPowerShell, "", false, "empty path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := JobContainer{
				Project:    "zzz-project",
				Pipeline:   "zzz-pipeline",
				Job:        "zzz-job",
				Image:      "zzz-image",
				Workspace:  testfs.TempDir(t),
				ProjectDir: tt.dir,
			}
			err := spec.check(tt.shell)
			switch {
			case tt.ok && err != nil:
				t.Errorf("check(%q) with %q = %v, want nil (%s)", tt.shell, tt.dir, err, tt.why)
			case !tt.ok && err == nil:
				t.Errorf("check(%q) with %q = nil, want an error (%s)", tt.shell, tt.dir, tt.why)
			case !tt.ok:
				want := "project dir " + `"` + strings.ReplaceAll(tt.dir, `\`, `\\`) + `"` + " is not an absolute container path"
				if err.Error() != want {
					t.Errorf("check(%q) with %q = %q, want %q (%s)", tt.shell, tt.dir, err.Error(), want, tt.why)
				}
			}
		})
	}
}

func TestJobContainerCheckFileVars(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		shell exec.Shell
		env   []string
		files []string
		want  []string
		why   string
	}{
		{"valid names", exec.ShellBash, nil, []string{"A", "_", "a1_B", "KUBECONFIG", "_1"}, nil, "letters, digits after the first, underscore"},
		{"valid under powershell", exec.ShellPowerShell, []string{"OTHER=1"}, []string{"KUBECONFIG"}, nil, "an unrelated env entry is no conflict"},
		{"no file variables", exec.ShellBash, []string{"A=1"}, nil, nil, "nothing declared, nothing to reject"},
		{"traversal name", exec.ShellBash, nil, []string{"../x"}, []string{`file variable name "../x" is not a valid variable name`}, "a name must not leave the .tmp directory"},
		{"slash name", exec.ShellBash, nil, []string{"a/b"}, []string{`file variable name "a/b" is not a valid variable name`}, "a name must not nest"},
		{"backslash name", exec.ShellPowerShell, nil, []string{`a\b`}, []string{`file variable name "a\\b" is not a valid variable name`}, "a backslash is a path separator under powershell"},
		{"empty name", exec.ShellBash, nil, []string{""}, []string{`file variable name "" is not a valid variable name`}, "an empty name would point at the directory"},
		{"leading digit", exec.ShellBash, nil, []string{"1A"}, []string{`file variable name "1A" is not a valid variable name`}, "a digit cannot start a name"},
		{"dash", exec.ShellBash, nil, []string{"A-B"}, []string{`file variable name "A-B" is not a valid variable name`}, "a dash is not a name character"},
		{"space", exec.ShellBash, nil, []string{"A B"}, []string{`file variable name "A B" is not a valid variable name`}, "a space is not a name character"},
		{"equals sign", exec.ShellBash, nil, []string{"A=B"}, []string{`file variable name "A=B" is not a valid variable name`}, "an equals sign splits an env entry"},
		{"unicode letter", exec.ShellBash, nil, []string{"Ä"}, []string{`file variable name "Ä" is not a valid variable name`}, "only ASCII letters"},
		{"at sign", exec.ShellBash, nil, []string{"@"}, []string{`file variable name "@" is not a valid variable name`}, "0x40 is next to A but not a letter"},
		{"backtick", exec.ShellBash, nil, []string{"`"}, []string{"file variable name \"`\" is not a valid variable name"}, "0x60 is next to a but not a letter"},
		{"brace", exec.ShellBash, nil, []string{"{"}, []string{`file variable name "{" is not a valid variable name`}, "0x7b is next to z but not a letter"},
		{"bracket", exec.ShellBash, nil, []string{"["}, []string{`file variable name "[" is not a valid variable name`}, "0x5b is next to Z but not a letter"},
		{"conflict with env", exec.ShellBash, []string{"KUBECONFIG=x"}, []string{"KUBECONFIG"}, []string{"variable KUBECONFIG is both a file variable and an environment variable"}, "one name cannot be a file and a value"},
		{"conflict with value holding equals", exec.ShellBash, []string{"K=a=b"}, []string{"K"}, []string{"variable K is both a file variable and an environment variable"}, "only the part before the first equals sign is the name"},
		{"conflict with bare env entry", exec.ShellBash, []string{"K"}, []string{"K"}, []string{"variable K is both a file variable and an environment variable"}, "an entry without an equals sign is a name"},
		{"duplicate file variable", exec.ShellBash, nil, []string{"K", "K"}, []string{"file variable K is declared more than once"}, "each file variable names one file"},
		{"env value looks like a name", exec.ShellBash, []string{"OTHER=K"}, []string{"K"}, nil, "a value equal to a file name is no conflict"},
		{
			"all errors at once", exec.ShellBash, []string{"A-B=1", "OK=1"}, []string{"A-B", "../x", "OK"},
			[]string{
				`file variable name "A-B" is not a valid variable name`,
				`variable A-B is both a file variable and an environment variable`,
				`file variable name "../x" is not a valid variable name`,
				`variable OK is both a file variable and an environment variable`,
			},
			"the broken name goes first and every error is reported, in declaration order",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var files []exec.FileVar
			for _, n := range tt.files {
				files = append(files, exec.FileVar{Name: n, Value: "v"})
			}
			spec := JobContainer{
				Project:    "zzz-project",
				Pipeline:   "zzz-pipeline",
				Job:        "zzz-job",
				Image:      "zzz-image",
				Workspace:  testfs.TempDir(t),
				ProjectDir: map[exec.Shell]string{exec.ShellBash: "/builds/x", exec.ShellPowerShell: `C:\builds\x`}[tt.shell],
				Env:        tt.env,
				FileVars:   files,
			}
			err := spec.check(tt.shell)
			var got []string
			if err != nil {
				got = strings.Split(err.Error(), "\n")
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("check(%q) errors mismatch (-want +got) (%s):\n%s", tt.shell, tt.why, diff)
			}
		})
	}
}

func TestJobContainerCheckImageOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		policy   []string
		platform string
		want     string
		why      string
	}{
		{"empty options", nil, "", "", "unset options are valid"},
		{"always", []string{"always"}, "", "", "known policy"},
		{"if-not-present", []string{"if-not-present"}, "", "", "known policy"},
		{"never", []string{"never"}, "", "", "known policy"},
		{"fallback chain", []string{"always", "if-not-present", "never"}, "", "", "every element known"},
		{"unknown policy", []string{"sometimes"}, "", `"sometimes"`, "value outside the three policies"},
		{"unknown after valid", []string{"always", "sometimes"}, "", `"sometimes"`, "the second element is checked too"},
		{"unknown before valid", []string{"sometimes", "always"}, "", `"sometimes"`, "the first element is checked too"},
		{"policy case", []string{"Always"}, "", `"Always"`, "policy names are case-sensitive"},
		{"empty policy element", []string{""}, "", `""`, "an empty element is not a policy"},
		{"os/arch", nil, "linux/amd64", "", "two segments"},
		{"os/arch/variant", nil, "linux/arm/v7", "", "three segments"},
		{"one segment", nil, "linux", `"linux"`, "arch is missing"},
		{"four segments", nil, "linux/arm/v7/x", `"linux/arm/v7/x"`, "too many segments"},
		{"empty arch", nil, "linux/", `"linux/"`, "empty segment"},
		{"empty os", nil, "/amd64", `"/amd64"`, "empty segment"},
		{"empty variant", nil, "linux/arm/", `"linux/arm/"`, "empty segment"},
		{"slash only", nil, "/", `"/"`, "all segments empty"},
		{"both bad", []string{"sometimes"}, "linux", `"sometimes"`, "the policy error is reported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := JobContainer{
				Project:    "zzz-project",
				Pipeline:   "zzz-pipeline",
				Job:        "zzz-job",
				Image:      "zzz-image",
				Workspace:  testfs.TempDir(t),
				ProjectDir: "/builds/x",
				PullPolicy: tt.policy,
				Platform:   tt.platform,
			}
			err := spec.check(exec.ShellBash)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("check() = %v, want nil (%s)", err, tt.why)
			case tt.want != "" && err == nil:
				t.Errorf("check() = nil, want an error naming %s (%s)", tt.want, tt.why)
			case tt.want != "" && !strings.Contains(err.Error(), tt.want):
				t.Errorf("check() = %q, want it to contain %s (%s)", err, tt.want, tt.why)
			}
		})
	}
}

func TestJobContainerCheckServiceImageOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		policy   []string
		platform string
		want     []string
		why      string
	}{
		{"empty options", nil, "", nil, "control: unset options are valid"},
		{"known chain", []string{"always", "never"}, "linux/arm/v7", nil, "control: valid values pass"},
		{"unknown policy", []string{"sometimes"}, "", []string{`service "zzz/svc:1"`, `"sometimes"`}, "the error names the service and the value"},
		{"unknown after valid", []string{"always", "sometimes"}, "", []string{`service "zzz/svc:1"`, `"sometimes"`}, "every element is checked"},
		{"empty policy element", []string{""}, "", []string{`service "zzz/svc:1"`, `""`}, "an empty element is not a policy"},
		{"one segment platform", nil, "linux", []string{`service "zzz/svc:1"`, `"linux"`}, "arch is missing"},
		{"four segment platform", nil, "linux/arm/v7/x", []string{`service "zzz/svc:1"`, `"linux/arm/v7/x"`}, "too many segments"},
		{"both bad", []string{"sometimes"}, "linux", []string{`service "zzz/svc:1"`, `"sometimes"`, `"linux"`}, "both errors are reported at once"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := JobContainer{
				Project:    "zzz-project",
				Pipeline:   "zzz-pipeline",
				Job:        "zzz-job",
				Image:      "zzz-image",
				Workspace:  testfs.TempDir(t),
				ProjectDir: "/builds/x",
				Services:   []ServiceContainer{{Name: "zzz/svc:1", Image: "zzz/svc:1", PullPolicy: tt.policy, Platform: tt.platform}},
			}
			err := spec.check(exec.ShellBash)
			if tt.want == nil {
				if err != nil {
					t.Errorf("check() = %v, want nil (%s)", err, tt.why)
				}

				return
			}
			if err == nil {
				t.Fatalf("check() = nil, want an error (%s)", tt.why)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("check() = %q, want it to contain %s (%s)", err, want, tt.why)
				}
			}
		})
	}
}
