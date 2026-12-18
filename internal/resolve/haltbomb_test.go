package resolve_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

func laughsSource(levels, fan int) string {
	var b strings.Builder
	b.WriteString("a0: &a0 [" + strings.TrimSuffix(strings.Repeat("x, ", fan), ", ") + "]\n")
	for i := 1; i < levels; i++ {
		prev := fmt.Sprintf("*a%d", i-1)
		fmt.Fprintf(&b, "a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(prev+", ", fan), ", "))
	}

	return b.String()
}

func referenceFanSource(levels, fan int) string {
	var b strings.Builder
	b.WriteString(".t0:\n  script: [x]\n")
	for i := 1; i <= levels; i++ {
		name := fmt.Sprintf(".t%d", i)
		if i == levels {
			name = "job"
		}
		refs := strings.TrimSuffix(strings.Repeat(fmt.Sprintf("!reference [.t%d, script], ", i-1), fan), ", ")
		fmt.Fprintf(&b, "%s:\n  script: [%s]\n", name, refs)
	}

	return b.String()
}

func TestABombHaltsTheResolverAtThePhaseThatFoundIt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		code  string
		text  string
		roomy bool
	}{
		{
			name:  "an anchor budget stops the run before include",
			src:   laughsSource(9, 10) + "include: nowhere.yml\n",
			code:  "cfg.yaml",
			text:  "anchor expansion node budget exhausted",
			roomy: true,
		},
		{
			name: "a !reference budget stops the run before defaults",
			src:  referenceFanSource(9, 10) + "noscript:\n  stage: test\n",
			code: "cfg.reference",
			text: "!reference expansion node budget exhausted",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sources := gitlabver.Sources{}
			if tt.roomy {
				sources.Limits.MaxYAMLSizeBytes = roomyYAMLSize
			}
			target, _ := gitlabver.Resolve(sources)
			st := &resolve.State{
				File:   rootFile,
				Source: []byte(tt.src),
				Prov:   provenance.NewBuilder(),
				Target: target,
			}
			mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)

			if !st.Halted() {
				t.Error("State.Halted() = false, want the run stopped by the bomb")
			}
			found := false
			for _, e := range st.Diag.Errs {
				if e.Code != tt.code {
					t.Errorf("diagnostic %q carries %q, want only %s: later phases must not run", e.Msg, e.Code, tt.code)
				}
				if strings.Contains(e.Msg, tt.text) {
					found = true
				}
			}
			if !found {
				t.Errorf("diagnostics %v have no %q", messages(st.Diag), tt.text)
			}
		})
	}
}

func TestAnAnchorBombInAnIncludedFileIsBlockedWhereItIsRead(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"bomb.yml": laughsSource(9, 10)})

	target, _ := gitlabver.Resolve(gitlabver.Sources{Limits: gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize}})
	_, diags := runWith(t, root, rootFile, "include: bomb.yml\n", includeOptions{Target: &target})

	found := false
	for _, e := range diags.Errs {
		if e.Code != "cfg.yaml" {
			t.Errorf("diagnostic %q carries %q, want only cfg.yaml", e.Msg, e.Code)
		}
		if strings.Contains(e.Msg, "anchor expansion node budget exhausted") {
			found = true
		}
	}
	if !found {
		t.Errorf("phase 3 = %v, want the anchor budget", messages(diags))
	}
}
