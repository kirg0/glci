package resolve

import (
	"testing"

	"github.com/kiril/glci/internal/yamlutil"
)

func rootEntryOf(t *testing.T, src string) yamlutil.Entry {
	t.Helper()

	parsed, diags := Parse("ci.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v", src, diags.Error())
	}
	entries, ok := yamlutil.Mapping("ci.yml", parsed.Body)
	if !ok || len(entries) != 1 {
		t.Fatalf("%q is not a mapping of one key", src)
	}

	return entries[0]
}

func TestTypedVisibleAsksTheKeyAndNotItsValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		src  string
		want bool
	}{
		{"b:\n  script: [x]\n", true},
		{"b:\n  run: [{name: a, script: x}]\n", true},
		{"b:\n  trigger: other/project\n", true},
		{"b:\n  needs: [a]\n", true},
		{"b:\n  script:\n", true},
		{"b:\n  needs:\n", true},
		{"b:\n  needs: []\n", true},
		{"b:\n  extends: .base\n", false},
		{"b:\n  image: x\n  stage: test\n", false},
		{"b:\n  before_script: [x]\n  after_script: [x]\n", false},
		{"b:\n  Script: [x]\n", false},
		{"b: {}\n", false},
	}
	for _, tt := range tests {
		entry := rootEntryOf(t, tt.src)
		fields, ok := yamlutil.Mapping("ci.yml", entry.Value)
		if !ok {
			t.Fatalf("%q: the job is not a mapping", tt.src)
		}
		if got := typedVisible(fields); got != tt.want {
			t.Errorf("typedVisible(%q) = %v, want %v", tt.src, got, tt.want)
		}
	}
}

func TestJobShapedRootKeyIsDefaultOrWorkflowWithAJobsBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		src  string
		want bool
	}{
		{"default:\n  script: [x]\n", true},
		{"workflow:\n  script: [x]\n", true},
		{"default:\n  needs: [a]\n", true},
		{"workflow:\n  trigger: other/project\n", true},
		{"default:\n  run: [{name: a, script: x}]\n", true},
		{"default:\n  image: x\n", false},
		{"workflow:\n  rules: [{when: always}]\n", false},
		{"default: 1\n", false},
		{"workflow:\n", false},
		{"build:\n  script: [x]\n", false},
		{"variables:\n  script: [echo]\n", false},
		{"image:\n  script: [echo]\n", false},
		{"cache:\n  script: [echo]\n", false},
		{"stages:\n  script: [echo]\n", false},
		{"include:\n  script: [echo]\n", false},
	}
	for _, tt := range tests {
		if got := jobShapedRootKey("ci.yml", rootEntryOf(t, tt.src)); got != tt.want {
			t.Errorf("jobShapedRootKey(%q) = %v, want %v", tt.src, got, tt.want)
		}
	}
}
