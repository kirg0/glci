package resolve_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		wantBody bool
		wantSpec bool
	}{
		{
			name:     "plain config",
			src:      "stages: [build]\nbuild:\n  script: echo\n",
			wantBody: true,
		},
		{
			name:     "empty source",
			src:      "",
			wantBody: false,
		},
		{
			name:     "component: spec header then body",
			src:      "spec:\n  inputs:\n    stage:\n      default: test\n    count:\n      type: number\n---\njob:\n  stage: $[[ inputs.stage ]]\n",
			wantBody: true,
			wantSpec: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, diags := resolve.Parse("t.yml", []byte(tt.src))
			if !diags.IsEmpty() {
				t.Fatalf("Parse(%q) = %v, want no diagnostics", tt.src, diags)
			}
			if (got.Body != nil) != tt.wantBody {
				t.Errorf("Parse(%q).Body = %v, want present=%v", tt.src, got.Body, tt.wantBody)
			}
			if (got.Specs != nil) != tt.wantSpec {
				t.Errorf("Parse(%q).Specs = %v, want present=%v", tt.src, got.Specs, tt.wantSpec)
			}
			if got.File != "t.yml" {
				t.Errorf("Parse().File = %q, want t.yml", got.File)
			}
		})
	}
}

func TestParseSyntaxError(t *testing.T) {
	got, diags := resolve.Parse("t.yml", []byte("job:\n  script: [unclosed\n"))
	if diags.IsEmpty() {
		t.Fatal("Parse accepted broken YAML, want a diagnostic")
	}
	if got != nil {
		t.Errorf("Parse returned %v alongside the error, want nil", got)
	}
	if code := diags.Errs[0].Code; code != "cfg.yaml" {
		t.Errorf("diagnostic code = %q, want cfg.yaml", code)
	}
}

func TestExpandAnchors(t *testing.T) {
	const src = ".base: &base\n  image: alpine\n  stage: test\nbuild:\n  <<: *base\n  script: echo\n"

	parsed, diags := resolve.Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse = %v, want no diagnostics", diags)
	}

	out, warns := resolve.ExpandAnchors("t.yml", parsed.Body, yamlutil.NewAliasBudget())
	if !warns.IsEmpty() {
		t.Fatalf("ExpandAnchors = %v, want no diagnostics", warns)
	}

	got := out.String()
	for _, want := range []string{"image: alpine", "stage: test", "script: echo"} {
		if !strings.Contains(got, want) {
			t.Errorf("expanded tree = %q, want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "<<") || strings.Contains(got, "*base") {
		t.Errorf("expanded tree = %q, want the merge key and the alias resolved", got)
	}
}

func TestExpandAnchorsUndefined(t *testing.T) {
	parsed, _ := resolve.Parse("t.yml", []byte("build:\n  <<: *nosuch\n"))

	_, warns := resolve.ExpandAnchors("t.yml", parsed.Body, yamlutil.NewAliasBudget())
	if warns.Len() != 1 {
		t.Fatalf("ExpandAnchors = %v, want one diagnostic", warns)
	}
	if code := warns.Errs[0].Code; code != "cfg.yaml" {
		t.Errorf("diagnostic code = %q, want cfg.yaml", code)
	}
	if pos := warns.Errs[0].Pos; pos.File != "t.yml" || pos.Line == 0 {
		t.Errorf("diagnostic pos = %+v, want the file and a line", pos)
	}
}
