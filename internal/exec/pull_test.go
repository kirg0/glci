package exec

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestPullPolicies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		flag    string
		want    []string
		wantErr string
		why     string
	}{
		{name: "unset", flag: "", want: []string{"if-not-present"}, why: "no flag keeps the runner default"},
		{name: "missing", flag: "missing", want: []string{"if-not-present"}, why: "the flag word missing is the policy if-not-present"},
		{name: "always", flag: "always", want: []string{"always"}, why: "same word on both sides"},
		{name: "never", flag: "never", want: []string{"never"}, why: "same word on both sides"},
		{name: "policy word is not a flag value", flag: "if-not-present", wantErr: `--pull: unknown value "if-not-present", expected "always", "missing" or "never"`, why: "the flag takes missing, not the policy name"},
		{name: "case matters", flag: "Always", wantErr: `--pull: unknown value "Always", expected "always", "missing" or "never"`, why: "values are exact"},
		{name: "padded", flag: " never", wantErr: `--pull: unknown value " never", expected "always", "missing" or "never"`, why: "no trimming"},
		{name: "unknown", flag: "x", wantErr: `--pull: unknown value "x", expected "always", "missing" or "never"`, why: "anything else is refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := PullPolicies(tt.flag)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("PullPolicies(%q) error = %v, want nil (%s)", tt.flag, err, tt.why)
			case tt.wantErr != "" && err == nil:
				t.Fatalf("PullPolicies(%q) = %v, want error %q (%s)", tt.flag, got, tt.wantErr, tt.why)
			case err != nil && err.Error() != tt.wantErr:
				t.Errorf("PullPolicies(%q) error = %q, want %q (%s)", tt.flag, err.Error(), tt.wantErr, tt.why)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("PullPolicies(%q) mismatch (-want +got), %s:\n%s", tt.flag, tt.why, diff)
			}
		})
	}
}
