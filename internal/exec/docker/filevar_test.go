//go:build docker

package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/testfs"
)

const (
	fileVarMarker = "zzz-docker-secret-4f2"
	fileVarValue  = "a: $X " + fileVarMarker + " it's\nline2"
	fileVarTail   = "t: \"$(echo pwned)\"\n"
)

func sumCheck(value, pathVar string) string {
	return `echo "` + fmt.Sprintf("%x", sha256.Sum256([]byte(value))) + `  $` + pathVar + `" | sha256sum -c -`
}

func fileVarSpec(t *testing.T, ws string) JobContainer {
	t.Helper()

	spec := newSpec(t, ws)
	spec.FileVars = []exec.FileVar{
		{Name: "KUBECONFIG", Value: fileVarValue},
		{Name: "TAILED", Value: fileVarTail},
	}

	return spec
}

func TestFileVarsInContainer(t *testing.T) {
	t.Parallel()

	if !strings.Contains(fileVarValue, fileVarMarker) || !strings.Contains(fileVarValue, "$X") || !strings.Contains(fileVarValue, "'") || !strings.Contains(fileVarValue, "\n") {
		t.Fatalf("fixture value %q lacks a marker, a dollar, a quote or a newline", fileVarValue)
	}
	if !strings.HasSuffix(fileVarTail, "\n") || strings.HasSuffix(fileVarValue, "\n") {
		t.Fatalf("fixture values must cover a value with and one without a trailing newline")
	}

	c := testClient(t)
	ws := testfs.TempDir(t)
	var stdout, stderr bytes.Buffer
	spec := fileVarSpec(t, ws)
	spec.Stdout, spec.Stderr = &stdout, &stderr
	spec.Env = append(spec.Env, "X=/builds/proj.tmp/KUBECONFIG")
	s := createJob(t, c, spec)

	script := []string{
		`[ "$KUBECONFIG" = "/builds/proj.tmp/KUBECONFIG" ]`,
		`[ "$X" = "$KUBECONFIG" ]`,
		sumCheck(fileVarValue, "X"),
		`[ "$TAILED" = "/builds/proj.tmp/TAILED" ]`,
		sumCheck(fileVarValue, "KUBECONFIG"),
		sumCheck(fileVarTail, "TAILED"),
		`echo spoiled > "$KUBECONFIG"`,
		`echo spoiled > "$TAILED"`,
		`! ` + sumCheck(fileVarValue, "KUBECONFIG"),
	}
	after := []string{
		sumCheck(fileVarValue, "KUBECONFIG"),
		sumCheck(fileVarTail, "TAILED"),
		`[ "$KUBECONFIG" = "/builds/proj.tmp/KUBECONFIG" ]`,
	}
	got, err := exec.RunStages(context.Background(), s, exec.Stages{Script: script, AfterScript: after})
	if err != nil {
		t.Fatalf("RunStages: %v", err)
	}
	if got.Failed || got.ScriptCode != 0 || !got.AfterRan || got.AfterCode != 0 {
		t.Errorf("Outcome = %+v, stdout %q, stderr %q, want a clean run of both phases", got, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Running after script...") || !strings.Contains(stdout.String(), "$ [ \"$KUBECONFIG\" = ") {
		t.Errorf("stdout = %q, want the command echo and the after_script notice", stdout.String())
	}

	all := stdout.String() + stderr.String()
	if strings.Contains(all, fileVarMarker) {
		t.Errorf("the file value leaks into the stage log: %q", all)
	}

	var walked int
	err = filepath.WalkDir(ws, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		walked++
		if d.Name() == "KUBECONFIG" || d.Name() == "TAILED" {
			t.Errorf("file variable %s was written into the host workspace", p)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk the workspace: %v", err)
	}
	if walked == 0 {
		t.Fatalf("the walk saw nothing, not even the workspace root")
	}
}

func TestFileVarsLeakControl(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	var stdout bytes.Buffer
	spec := fileVarSpec(t, testfs.TempDir(t))
	spec.Stdout = &stdout
	s := createJob(t, c, spec)

	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{`cat "$KUBECONFIG"`}); err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
	}
	if !strings.Contains(stdout.String(), fileVarMarker) {
		t.Errorf("control: stdout %q lacks the marker though the script printed the file", stdout.String())
	}
}

func TestFileVarsEmptyListIsInert(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))

	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{`[ ! -e /builds/proj.tmp ]`}); err != nil || code != 0 {
		t.Errorf("Run = (%d, %v), want (0, nil): no file variables must create no .tmp directory", code, err)
	}
}
