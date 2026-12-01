package app_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/config"
)

func TestParsePull(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value string
		want  config.Pull
		err   string
	}{
		{"always", config.PullAlways, ""},
		{"missing", config.PullMissing, ""},
		{"never", config.PullNever, ""},
		{"", "", `unknown value "" for --pull, expected one of always, missing, never`},
		{"Always", "", `unknown value "Always" for --pull, expected one of always, missing, never`},
		{"if-not-present", "", `unknown value "if-not-present" for --pull, expected one of always, missing, never`},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()

			got, err := app.ParsePull(tt.value)
			switch {
			case tt.err == "" && err != nil:
				t.Fatalf("ParsePull(%q) error = %v", tt.value, err)
			case tt.err != "" && (err == nil || err.Error() != tt.err):
				t.Fatalf("ParsePull(%q) error = %v, want %q", tt.value, err, tt.err)
			}
			if got != tt.want {
				t.Errorf("ParsePull(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestPullPolicyForLadder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		runtime config.Runtime
		flags   app.CheckFlags
		want    config.Pull
	}{
		{"nothing set", config.Runtime{}, app.CheckFlags{}, config.PullMissing},
		{"runtime.pull alone", config.Runtime{Pull: config.PullNever}, app.CheckFlags{}, config.PullNever},
		{"flag alone", config.Runtime{}, app.CheckFlags{Pull: config.PullAlways}, config.PullAlways},
		{"flag beats runtime.pull", config.Runtime{Pull: config.PullNever}, app.CheckFlags{Pull: config.PullAlways}, config.PullAlways},
		{"flag missing beats runtime.pull", config.Runtime{Pull: config.PullAlways}, app.CheckFlags{Pull: config.PullMissing}, config.PullMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := app.PullPolicyFor(tt.runtime, tt.flags); got != tt.want {
				t.Errorf("PullPolicyFor = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCheckFlagsValidateRejectsAnUnknownPull(t *testing.T) {
	t.Parallel()

	if err := (app.CheckFlags{Pull: "zzz"}).Validate(); err == nil || !strings.Contains(err.Error(), `unknown value "zzz" for --pull`) {
		t.Errorf("Validate error = %v, want an unknown --pull value", err)
	}
	if err := (app.CheckFlags{Pull: config.PullNever}).Validate(); err != nil {
		t.Errorf("Validate error = %v for a known value, want nil", err)
	}
	if err := (app.CheckFlags{}).Validate(); err != nil {
		t.Errorf("Validate error = %v for no value, want nil", err)
	}
}
