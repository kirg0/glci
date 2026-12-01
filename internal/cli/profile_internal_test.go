package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/vars"
)

func parsedCommand(t *testing.T, args []string) *cobra.Command {
	t.Helper()

	root := NewRootCommand()
	cmd, rest, err := root.Find(args)
	if err != nil {
		t.Fatalf("Find(%q): %v", args, err)
	}
	if err := cmd.ParseFlags(rest); err != nil {
		t.Fatalf("ParseFlags(%q): %v", rest, err)
	}

	return cmd
}

func TestProfileFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want profileArgs
	}{
		{name: "nothing given", want: profileArgs{Profile: "default"}},
		{name: "--profile default", args: []string{"--profile", "default"}, want: profileArgs{Profile: "default"}},
		{name: "-p default", args: []string{"-p", "default"}, want: profileArgs{Profile: "default"}},
		{name: "--profile another name is read, not refused", args: []string{"--profile", "mr-to-main"},
			want: profileArgs{Profile: "mr-to-main"}},
		{name: "-p another name", args: []string{"-p", "release"}, want: profileArgs{Profile: "release"}},
		{name: "--profile the last one wins", args: []string{"--profile", "release", "--profile", "mr-to-main"},
			want: profileArgs{Profile: "mr-to-main"}},
		{name: "--profile next to the flags of the run", args: []string{"--profile", "mr-to-main", "--ref", "main"},
			want: profileArgs{Profile: "mr-to-main", Ref: "main"}},
		{name: "--ref bare is a branch", args: []string{"--ref", "main"},
			want: profileArgs{Profile: "default", Ref: "main"}},
		{name: "--ref bare with slashes is a branch", args: []string{"--ref", "feature/x"},
			want: profileArgs{Profile: "default", Ref: "feature/x"}},
		{name: "--ref refs/heads/ is a branch", args: []string{"--ref", "refs/heads/feature/x"},
			want: profileArgs{Profile: "default", Ref: "feature/x"}},
		{name: "--ref refs/tags/ is a tag", args: []string{"--ref", "refs/tags/v1"},
			want: profileArgs{Profile: "default", Ref: "v1", Tag: true}},
		{name: "--ref bare v1 is a branch, git is not asked", args: []string{"--ref", "v1"},
			want: profileArgs{Profile: "default", Ref: "v1"}},
		{name: "--ref the last one wins", args: []string{"--ref", "refs/tags/v1", "--ref", "main"},
			want: profileArgs{Profile: "default", Ref: "main"}},
		{name: "--base-ref as typed", args: []string{"--base-ref", "origin/main"},
			want: profileArgs{Profile: "default", BaseRef: "origin/main"}},
		{name: "--base-ref a ref git does not know is not refused here", args: []string{"--base-ref", "no/such/ref"},
			want: profileArgs{Profile: "default", BaseRef: "no/such/ref"}},
		{name: "--base-ref empty is the same as not given", args: []string{"--base-ref", ""},
			want: profileArgs{Profile: "default"}},
		{name: "--changed once", args: []string{"--changed", "docs/a.md"},
			want: profileArgs{Profile: "default", Changed: []string{"docs/a.md"}}},
		{name: "--changed repeated keeps the order", args: []string{"--changed", "src/b.go", "--changed", "docs/a.md"},
			want: profileArgs{Profile: "default", Changed: []string{"src/b.go", "docs/a.md"}}},
		{name: "--changed a comma is part of the path", args: []string{"--changed", "a,b.md"},
			want: profileArgs{Profile: "default", Changed: []string{"a,b.md"}}},
		{name: "--changed the same path twice is passed twice", args: []string{"--changed", "a.md", "--changed", "a.md"},
			want: profileArgs{Profile: "default", Changed: []string{"a.md", "a.md"}}},
		{name: "--changed is not normalised", args: []string{"--changed", "./docs/../docs/a.md"},
			want: profileArgs{Profile: "default", Changed: []string{"./docs/../docs/a.md"}}},
		{name: "all five", args: []string{
			"-p", "default", "--source", "merge_request_event", "--ref", "refs/heads/topic",
			"--base-ref", "origin/main", "--changed", "docs/a.md",
		}, want: profileArgs{
			Profile: "default", Source: "merge_request_event", Ref: "topic",
			BaseRef: "origin/main", Changed: []string{"docs/a.md"},
		}},
	}
	for _, s := range vars.PipelineSources() {
		tests = append(tests, struct {
			name string
			args []string
			want profileArgs
		}{name: "--source " + s, args: []string{"--source", s}, want: profileArgs{Profile: "default", Source: s}})
	}

	for _, command := range []string{"lint", "dump"} {
		for _, tt := range tests {
			t.Run(command+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				cmd := parsedCommand(t, append([]string{command}, tt.args...))
				got, err := profileFlags(cmd)
				if err != nil {
					t.Fatalf("profileFlags(%q) = %v, want no error", tt.args, err)
				}
				// No EquateEmpty: nil and an empty --changed are different answers, ADR-0169
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Errorf("profileFlags(%q) (-want +got):\n%s", tt.args, diff)
				}
				if tt.want.Changed == nil && got.Changed != nil {
					t.Errorf("Changed = %#v, want nil: --changed was not given", got.Changed)
				}
			})
		}
	}
	t.Logf("profile flag cases: %d per command, %d sources of SPEC §7.2 among them", len(tests), len(vars.PipelineSources()))
}

func TestProfileFlagsRefusesAValue(t *testing.T) {
	t.Parallel()

	sourceList := strings.Join(vars.PipelineSources(), ", ")
	tests := []struct {
		name    string
		args    []string
		message string
	}{
		{name: "--profile empty", args: []string{"--profile", ""},
			message: `invalid value "" for --profile: a profile name`},
		{name: "-p empty", args: []string{"-p", ""},
			message: `invalid value "" for --profile: a profile name`},
		{name: "--profile empty after a name", args: []string{"--profile", "x", "--profile", ""},
			message: `invalid value "" for --profile: a profile name`},
		{name: "--profile empty is read before the rest", args: []string{"--profile", "", "--source", "bogus"},
			message: `invalid value "" for --profile: a profile name`},
		{name: "a profile name lets the rest be read", args: []string{"--profile", "x", "--source", "bogus"},
			message: `invalid value "bogus" for --source: one of ` + sourceList},
		{name: "--source unknown", args: []string{"--source", "bogus"},
			message: `invalid value "bogus" for --source: one of ` + sourceList},
		{name: "--source empty on purpose", args: []string{"--source", ""},
			message: `invalid value "" for --source: one of ` + sourceList},
		{name: "--source wrong case", args: []string{"--source", "Push"},
			message: `invalid value "Push" for --source: one of ` + sourceList},
		{name: "--ref empty", args: []string{"--ref", ""},
			message: `invalid value "" for --ref: a branch name, refs/heads/<branch> or refs/tags/<tag>`},
		{name: "--ref refs/tags/ with no name", args: []string{"--ref", "refs/tags/"},
			message: `invalid value "refs/tags/" for --ref: a branch name, refs/heads/<branch> or refs/tags/<tag>`},
		{name: "--ref refs/heads/ with no name", args: []string{"--ref", "refs/heads/"},
			message: `invalid value "refs/heads/" for --ref: a branch name, refs/heads/<branch> or refs/tags/<tag>`},
		{name: "--changed empty alone", args: []string{"--changed", ""},
			message: `invalid value "" for --changed: a path relative to the project root`},
		{name: "--changed empty among paths", args: []string{"--changed", "a.md", "--changed", ""},
			message: `invalid value "" for --changed: a path relative to the project root`},
	}

	for _, command := range []string{"lint", "dump"} {
		for _, tt := range tests {
			t.Run(command+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				cmd := parsedCommand(t, append([]string{command}, tt.args...))
				_, err := profileFlags(cmd)
				if err == nil {
					t.Fatalf("profileFlags(%q) = nil error, want %q", tt.args, tt.message)
				}
				if got := err.Error(); got != tt.message {
					t.Errorf("message = %q, want %q", got, tt.message)
				}
				var usage UsageError
				if !errors.As(err, &usage) {
					t.Errorf("error is %T, want UsageError", err)
				}
				var notImpl NotImplementedError
				if errors.As(err, &notImpl) {
					t.Errorf("error is a NotImplementedError %+v, want none: --profile <name> is implemented (ADR-0250 D1)", notImpl)
				}
				if code := Report(io.Discard, err); code != 3 {
					t.Errorf("exit code = %d, want 3", code)
				}
			})
		}
	}
}

func TestProfileArgsNameTheRunOnlyForANamedProfile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		args      []string
		wantNamed bool
		wantName  string
		why       string
	}{
		{name: "no --profile", wantNamed: false, wantName: "default",
			why: "the implicit minimal profile is named by its flags, ADR-0183"},
		{name: "--profile default", args: []string{"--profile", "default"}, wantNamed: false, wantName: "default",
			why: "default without a definition is the implicit minimal profile, ADR-0250 D1"},
		{name: "--profile default with flags", args: []string{"--profile", "default", "--source", "web"},
			wantNamed: false, wantName: "src=web,ref=",
			why: "the flags name the implicit profile, ADR-0183"},
		{name: "--profile another name", args: []string{"--profile", "mr-to-main", "--source", "web"},
			wantNamed: true, wantName: "mr-to-main",
			why: "a profile of the configuration is named by its name in run_started, ADR-0250 D2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args, err := profileFlags(parsedCommand(t, append([]string{"lint"}, tt.args...)))
			if err != nil {
				t.Fatalf("profileFlags(%q): %v", tt.args, err)
			}
			in := args.input()
			if in.Named != tt.wantNamed {
				t.Errorf("Named = %v, want %v\nwhy: %s", in.Named, tt.wantNamed, tt.why)
			}
			if got := in.CanonicalName(); got != tt.wantName {
				t.Errorf("CanonicalName() = %q, want %q\nwhy: %s", got, tt.wantName, tt.why)
			}
		})
	}
}
