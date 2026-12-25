package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
)

func loadedNames(l *recordingLoader) []string {
	var out []string
	for _, name := range l.calls() {
		out = append(out, strings.TrimPrefix(name, "/"))
	}

	return out
}

func TestIncludeStopsAtTheFirstFileWhoseInputsLayerFails(t *testing.T) {
	t.Parallel()

	const next = "  - local: b.yml\n"
	const nested = "include:\n  - local: c.yml\n"
	tests := []struct {
		name       string
		src        string
		a          string
		wantLoaded []string
		refused    bool
		why        string
	}{
		{
			name:       "a failed header",
			src:        "include:\n  - local: a.yml\n" + next,
			a:          "spec:\n  inputs:\n    a:\n      type: bogus\n---\n" + nested + "job_a:\n  script: [a]\n",
			wantLoaded: []string{"a.yml"},
			refused:    true,
			why:        "an unknown type is the server's header error",
		},
		{
			name:       "a wrong value",
			src:        "include:\n  - local: a.yml\n    inputs:\n      a: five\n" + next,
			a:          "spec:\n  inputs:\n    a:\n      type: number\n---\n" + nested + "job_a:\n  script: [a]\n",
			wantLoaded: []string{"a.yml"},
			refused:    true,
			why:        "a value that is not a number is a refusal of the file",
		},
		{
			name:       "inputs passed to a file without spec",
			src:        "include:\n  - local: a.yml\n    inputs:\n      a: 1\n" + next,
			a:          nested + "job_a:\n  script: [a]\n",
			wantLoaded: []string{"a.yml"},
			refused:    true,
			why:        "the file takes no inputs",
		},
		{
			name:       "control: a sound file loads everything",
			src:        "include:\n  - local: a.yml\n    inputs:\n      a: 5\n" + next,
			a:          "spec:\n  inputs:\n    a:\n      type: number\n---\n" + nested + "job_a:\n  script: [a]\n",
			wantLoaded: []string{"a.yml", "b.yml", "c.yml"},
			why:        "the same shape without a fault reads the next entry and the nested include",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"a.yml": tt.a,
				"b.yml": "job_b:\n  script: [b]\n",
				"c.yml": "job_c:\n  script: [c]\n",
			})
			loader := &recordingLoader{LocalLoader: resolve.NewLocalLoader(root)}

			res, diags := runWith(t, root, rootFile, tt.src+"job:\n  script: [make]\n", includeOptions{Loader: loader})

			got := loadedNames(loader)
			slices.Sort(got)
			if !slices.Equal(got, tt.wantLoaded) {
				t.Errorf("loaded = %v, want %v (%s)", got, tt.wantLoaded, tt.why)
			}
			if res.Refused != tt.refused {
				t.Errorf("halted = %v, want %v", res.Refused, tt.refused)
			}
			if tt.refused && diags.IsEmpty() {
				t.Error("no diagnostic, want the refusal of the file")
			}
			if !tt.refused && !diags.IsEmpty() {
				t.Errorf("diagnostics = %v, want none", messages(diags))
			}
			for _, f := range res.Files {
				if tt.refused && strings.HasSuffix(f.Name, "a.yml") {
					t.Errorf("Files holds %s, want the refused file left out of the tree", f.Name)
				}
			}
			if !tt.refused && !slices.ContainsFunc(res.Files, func(f *resolve.File) bool { return strings.HasSuffix(f.Name, "a.yml") }) {
				t.Error("control: Files lacks a.yml")
			}
		})
	}
}

func TestIncludeDoesNotWalkTheEntriesOfARootWhoseInputsFail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		head       string
		wantLoaded []string
		refused    bool
	}{
		{name: "a required input nobody gave", head: "spec:\n  inputs:\n    a:\n---\n", refused: true},
		{name: "control: the input has a default", head: "spec:\n  inputs:\n    a:\n      default: x\n---\n", wantLoaded: []string{"other.yml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"other.yml": "job_o:\n  script: [o]\n"})
			loader := &recordingLoader{LocalLoader: resolve.NewLocalLoader(root)}

			res, _ := runWith(t, root, rootFile, tt.head+"include:\n  - local: other.yml\njob:\n  script: [make]\n", includeOptions{Loader: loader})

			if got := loadedNames(loader); !slices.Equal(got, tt.wantLoaded) {
				t.Errorf("loaded = %v, want %v", got, tt.wantLoaded)
			}
			if res.Refused != tt.refused {
				t.Errorf("halted = %v, want %v", res.Refused, tt.refused)
			}
		})
	}
}
