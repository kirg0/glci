package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/testfs"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()

	src, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("reading fixture %s: %v", name, err)
	}

	return src
}

func repoWith(t *testing.T, files map[string]string) string {
	t.Helper()

	root := filepath.Join(testfs.TempDir(t), "repo")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatalf("creating the repository root: %v", err)
	}
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", name, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o666); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}

	return root
}

func repoWithLocal(t *testing.T) string {
	t.Helper()

	return repoWith(t, map[string]string{".glci/local.yml": string(fixture(t, "local/full.yml"))})
}

const (
	markerDefaultBranch = "local-marker-default-branch"
	markerPassword      = "local-marker-password"
	markerHost          = "local-marker-host"
)

type fakeTracker struct {
	state config.TrackState
	err   error

	calls atomic.Int32
	root  atomic.Value
	path  atomic.Value
}

func (f *fakeTracker) Tracked(root, path string) (config.TrackState, error) {
	f.calls.Add(1)
	f.root.Store(root)
	f.path.Store(path)

	return f.state, f.err
}

func (f *fakeTracker) askedPath() string {
	p, _ := f.path.Load().(string)

	return p
}

func env(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := vars[name]

		return v, ok
	}
}

func noEnv() func(string) (string, bool) {
	return env(nil)
}

func messages(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Error())
	}

	return out
}

func report(label string, list errs.List) string {
	if list.IsEmpty() {
		return label + ": (none)\n"
	}
	var b strings.Builder
	b.WriteString(label + ":\n")
	for _, e := range list.Errs {
		b.WriteString("  " + e.Error() + "\n")
	}

	return b.String()
}

func wantNoDiagnostics(t *testing.T, label string, list errs.List) {
	t.Helper()

	if !list.IsEmpty() {
		t.Errorf("%s: want none\n%s", label, report(label, list))
	}
}

func only(t *testing.T, label string, list errs.List) errs.Error {
	t.Helper()

	if list.Len() != 1 {
		t.Fatalf("%s: %d diagnostics, want exactly 1\n%s", label, list.Len(), report(label, list))
	}

	return list.Errs[0]
}

func findMessage(list errs.List, substr string) (errs.Error, bool) {
	for _, e := range list.Errs {
		if strings.Contains(e.Error(), substr) {
			return e, true
		}
	}

	return errs.Error{}, false
}

func wantMessage(t *testing.T, label string, list errs.List, substr string) errs.Error {
	t.Helper()

	e, ok := findMessage(list, substr)
	if !ok {
		t.Errorf("%s: no diagnostic holds %q\n%s", label, substr, report(label, list))
	}

	return e
}

func wantNoMessage(t *testing.T, label string, list errs.List, substr string) {
	t.Helper()

	if e, ok := findMessage(list, substr); ok {
		t.Errorf("%s: %q was reported and must not be: %s", label, substr, e.Error())
	}
}

func pointsAt(t *testing.T, label string, src []byte, pos errs.Position, want string) {
	t.Helper()

	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		t.Errorf("%s: position %s names line %d, and the file has %d lines", label, pos, pos.Line, len(lines))

		return
	}
	line := lines[pos.Line-1]
	if pos.Col < 1 || pos.Col > len(line)+1 {
		t.Errorf("%s: position %s names column %d, and line %d is %d characters long: %q", label, pos, pos.Col, pos.Line, len(line), line)

		return
	}
	if got := line[pos.Col-1:]; !strings.HasPrefix(got, want) {
		t.Errorf("%s: position %s points at %q, want it to point at %q\nthe line is %q", label, pos, got, want, line)
	}
}

func pointsAtLineHolding(t *testing.T, label string, src []byte, pos errs.Position, want string) {
	t.Helper()

	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		t.Errorf("%s: position %s names line %d, and the file has %d lines", label, pos, pos.Line, len(lines))

		return
	}
	if line := lines[pos.Line-1]; !strings.Contains(line, want) {
		t.Errorf("%s: position %s names line %d, which is %q; want a line holding %q", label, pos, pos.Line, line, want)
	}
}
