package resolve_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
)

func TestDefaultKeysDoNotMakeABridgeUnknownKeyed(t *testing.T) {
	t.Parallel()

	src := "" +
		"default:\n" +
		"  image: alpine\n" +
		"  before_script: [x]\n" +
		"  after_script: [x]\n" +
		"  tags: [t]\n" +
		"  interruptible: true\n" +
		"trig:\n" +
		"  trigger: {project: a/b}\n" +
		"need:\n" +
		"  needs:\n" +
		"    - pipeline: 123\n" +
		"build:\n" +
		"  script: [make]\n"

	st, _ := resolveThroughTyped(t, []byte(src), resolve.TypedPhaseOptions{})
	for _, m := range diagMessages(st.Diag) {
		if strings.Contains(m, "contains unknown keys") {
			t.Errorf("default: keys reached a bridge as its own keys: %q", m)
		}
	}
	for _, m := range diagMessages(st.Warnings) {
		if strings.Contains(m, "contains unknown keys") {
			t.Errorf("default: keys reached a bridge as its own keys (warning): %q", m)
		}
	}
}

func TestDefaultBeforeScriptDoesNotClashWithRun(t *testing.T) {
	t.Parallel()

	src := "" +
		"default:\n" +
		"  before_script: [x]\n" +
		"build:\n" +
		"  run:\n" +
		"    - name: s\n" +
		"      script: echo\n"

	st, _ := resolveThroughTyped(t, []byte(src), resolve.TypedPhaseOptions{})
	for _, e := range st.Diag.Errs {
		if e.Code == "cfg.script" {
			t.Errorf("a default:before_script made a run: job cfg.script: %q", e.Msg)
		}
	}
}

func TestAllowUnknownKeysLowersABridgeKeyOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		src     string
		warnHas string
		errHas  string
	}{
		{
			name:    "image on a needs bridge",
			src:     "build:\n  needs: [ok]\n  image: alpine\nok:\n  script: [echo]\n",
			warnHas: "contains unknown keys: image",
			errHas:  "config should contain either a trigger or a needs:pipeline",
		},
		{
			name:    "start_in on a trigger bridge with when: delayed",
			src:     "build:\n  trigger: {project: a/b}\n  when: delayed\n  start_in: 1 hour\n",
			warnHas: "contains unknown keys: start_in",
			errHas:  "when should be one of: on_success, on_failure, always, manual",
		},
		{
			name:   "parallel: 0 on a bridge",
			src:    "build:\n  trigger: {project: a/b}\n  parallel: 0\n",
			errHas: "must be greater than or equal to 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			strict, _ := resolveThroughTyped(t, []byte(tt.src), resolve.TypedPhaseOptions{})
			lax, _ := resolveThroughTyped(t, []byte(tt.src), resolve.TypedPhaseOptions{AllowUnknownKeys: true})

			if tt.warnHas != "" {
				if !anyContains(diagMessages(strict.Diag), tt.warnHas) {
					t.Errorf("without the flag %q is not an error: %q", tt.warnHas, diagMessages(strict.Diag))
				}
				if !anyContains(diagMessages(lax.Warnings), tt.warnHas) {
					t.Errorf("with the flag %q is not a warning: %q", tt.warnHas, diagMessages(lax.Warnings))
				}
			}
			if anyContains(diagMessages(lax.Diag), "contains unknown keys") {
				t.Errorf("the flag left an unknown key an error: %q", diagMessages(lax.Diag))
			}
			if !anyContains(diagMessages(lax.Diag), tt.errHas) {
				t.Errorf("with the flag %q is not an error: %q", tt.errHas, diagMessages(lax.Diag))
			}
		})
	}
}

func anyContains(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}

	return false
}

func TestTypoHintOfABridgeOffersBridgeKeysOnly(t *testing.T) {
	t.Parallel()

	st, _ := resolveThroughTyped(t, []byte("build:\n  trigger: {project: a/b}\n  imagx: alpine\n"), resolve.TypedPhaseOptions{})
	var found bool
	for _, e := range st.Diag.Errs {
		if !strings.Contains(e.Msg, "contains unknown keys: imagx") {
			continue
		}
		found = true
		if strings.Contains(e.Hint, "did you mean image:") {
			t.Errorf("the hint offers image: to a bridge: %q", e.Hint)
		}
	}
	if !found {
		t.Fatalf("no unknown key sentence for imagx: %q", diagMessages(st.Diag))
	}

	ctl, _ := resolveThroughTyped(t, []byte("build:\n  script: [x]\n  imagx: alpine\n"), resolve.TypedPhaseOptions{})
	offered := false
	for _, e := range ctl.Diag.Errs {
		offered = offered || strings.Contains(e.Hint, "did you mean image:")
	}
	if !offered {
		t.Errorf("control: an ordinary job is not offered image: for imagx: %q", diagMessages(ctl.Diag))
	}
}
