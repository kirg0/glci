package resolve_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/vars"
)

const dirSecret = "zzzsecretvalue"

func TestIncludeLocalOnADirectoryIsAnEmptyFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/dir.yml/inner.yml": "a:\n  script: echo a\n"})

	_, diags := run(t, root, "include: ci/dir.yml\n")

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Code != "inc.local" || !strings.Contains(got.Msg, "is empty") {
		t.Errorf("diagnostic = %+v, want inc.local saying the file is empty: GitLab reads a directory as an empty file", got)
	}
	for _, osText := range []string{"Incorrect function", "is a directory", "read "} {
		if strings.Contains(got.Msg+got.Hint, osText) {
			t.Errorf("diagnostic = %+v, carries the operating system text %q", got, osText)
		}
	}
}

func TestIncludeLocalDiagnosticsMaskTheValueInThePath(t *testing.T) {
	t.Parallel()

	secret := newIncludeVars(vars.Var{Name: "SEC", Value: dirSecret, Masked: true, Level: vars.LevelSecret})
	plain := newIncludeVars(vars.Var{Name: "SEC", Value: dirSecret, Level: vars.LevelProfile})

	tests := []struct {
		name  string
		files map[string]string
		src   string
	}{
		{
			name:  "a directory",
			files: map[string]string{"ci/" + dirSecret + ".yml/inner.yml": "a:\n  script: echo a\n"},
			src:   "include: ci/$SEC.yml\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, tc.files)

			_, control := runVars(t, root, tc.src, plain, false)
			if control.Len() != 1 || !strings.Contains(control.Errs[0].Msg+control.Errs[0].Hint, dirSecret) {
				t.Fatalf("control: phase 3 = %v, want one diagnostic naming %s: the fixture must carry the marker into the text", control, dirSecret)
			}

			_, diags := runVars(t, root, tc.src, secret, false)
			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.local" {
				t.Errorf("code = %q, want inc.local", got.Code)
			}
			if strings.Contains(got.Msg+got.Hint, dirSecret) {
				t.Errorf("diagnostic = %+v, carries the masked value", got)
			}
			if !strings.Contains(got.Msg+got.Hint, "[MASKED]") {
				t.Errorf("diagnostic = %+v, want [MASKED] in place of the value", got)
			}
		})
	}
}

type failingLoader struct{ err error }

func (l failingLoader) Load(string, string) (string, []byte, error) { return "", nil, l.err }

func TestIncludeLocalLoaderErrorMasksTheValueInThePath(t *testing.T) {
	t.Parallel()

	loaderErr := errors.New("zzz-read failure at ci/" + dirSecret + ".yml")
	src := "include: ci/$SEC.yml\n"
	root := repo(t, nil)

	run := func(v *includeVars) errs.List {
		_, diags := runWith(t, root, rootFile, src, includeOptions{Loader: failingLoader{err: loaderErr}, Variables: v.producer()})

		return diags
	}

	control := run(newIncludeVars(vars.Var{Name: "SEC", Value: dirSecret, Level: vars.LevelProfile}))
	if control.Len() != 1 || !strings.Contains(control.Errs[0].Msg, dirSecret) {
		t.Fatalf("control: phase 3 = %v, want one diagnostic naming %s: the loader error must carry the marker", control, dirSecret)
	}

	diags := run(newIncludeVars(vars.Var{Name: "SEC", Value: dirSecret, Masked: true, Level: vars.LevelSecret}))
	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Code != "inc.local" || strings.Contains(got.Msg+got.Hint, dirSecret) || !strings.Contains(got.Msg, "zzz-read failure at ci/[MASKED].yml") {
		t.Errorf("diagnostic = %+v, want inc.local with [MASKED] for the value in the loader error", got)
	}
}
