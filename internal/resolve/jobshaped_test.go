package resolve_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDefaultsTakesAJobShapedDefaultForAJob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "the keys of a job-shaped default go to no job",
			src: "" +
				"default:\n" +
				"  script: [x]\n" +
				"  tags: [docker]\n" +
				"  before_script: [setup]\n" +
				"build:\n" +
				"  script: [make]\n",
			want: "" +
				"default:\n" +
				"  script: [x]\n" +
				"  tags: [docker]\n" +
				"  before_script: [setup]\n" +
				"build:\n" +
				"  script: [make]\n",
		},
		{
			name: "a root double reaches the job-shaped default and the job beside it",
			src: "" +
				"image: root-image\n" +
				"default:\n" +
				"  script: [x]\n" +
				"build:\n" +
				"  script: [make]\n",
			want: "" +
				"image: root-image\n" +
				"default:\n" +
				"  script: [x]\n" +
				"  image: root-image\n" +
				"build:\n" +
				"  script: [make]\n" +
				"  image: root-image\n",
		},
		{
			name: "a job-shaped default keeps its own key and is in no conflict with the root",
			src: "" +
				"image: root-image\n" +
				"default:\n" +
				"  needs: [build]\n" +
				"  image: own-image\n" +
				"build:\n" +
				"  script: [make]\n",
			want: "" +
				"image: root-image\n" +
				"default:\n" +
				"  needs: [build]\n" +
				"  image: own-image\n" +
				"build:\n" +
				"  script: [make]\n" +
				"  image: root-image\n",
		},
		{
			name: "a job-shaped workflow receives the root double",
			src: "" +
				"image: root-image\n" +
				"workflow:\n" +
				"  script: [x]\n",
			want: "" +
				"image: root-image\n" +
				"workflow:\n" +
				"  script: [x]\n" +
				"  image: root-image\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, tt.src)
			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: default: here is a job, not a block to conflict with", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGlobalsHandsTheVariablesToAJobShapedRootKey(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  G: \"1\"\n" +
		"default:\n" +
		"  script: [x]\n" +
		"workflow:\n" +
		"  needs: [build]\n" +
		"build:\n" +
		"  script: [make]\n"
	const want = "" +
		"variables:\n" +
		"  G: \"1\"\n" +
		"default:\n" +
		"  script: [x]\n" +
		"  variables:\n" +
		"    G: \"1\"\n" +
		"workflow:\n" +
		"  needs: [build]\n" +
		"  variables:\n" +
		"    G: \"1\"\n" +
		"build:\n" +
		"  script: [make]\n" +
		"  variables:\n" +
		"    G: \"1\"\n"

	body, diags := applyGlobals(t, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\ndefault: and workflow: with a job's body are jobs and get the global variables", diff)
	}
}

func TestPhasesSixAndSevenTellTheTwoShapesOfDefaultApart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "block",
			src: "" +
				"variables:\n  G: \"1\"\n" +
				"default:\n  tags: [docker]\n" +
				"build:\n  script: [make]\n",
			want: "" +
				"variables:\n  G: \"1\"\n" +
				"default:\n  tags: [docker]\n" +
				"build:\n  script: [make]\n  tags: [docker]\n  variables:\n    G: \"1\"\n",
		},
		{
			name: "job",
			src: "" +
				"variables:\n  G: \"1\"\n" +
				"default:\n  script: [x]\n  tags: [docker]\n" +
				"build:\n  script: [make]\n",
			want: "" +
				"variables:\n  G: \"1\"\n" +
				"default:\n  script: [x]\n  tags: [docker]\n  variables:\n    G: \"1\"\n" +
				"build:\n  script: [make]\n  variables:\n    G: \"1\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaultsThenGlobals(t, tt.src)
			if !diags.IsEmpty() {
				t.Fatalf("phases 6 and 7 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s", diff)
			}
		})
	}
}
