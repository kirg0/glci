package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestJUnitReportsHandsOutTheOpenedFileOnceAndDiscardClosesIt(t *testing.T) {
	t.Parallel()

	cmd, _, err := NewRootCommand().Find([]string{"check"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.ParseFlags([]string{"--junit", filepath.Join(testfs.TempDir(t), "r.xml")}); err != nil {
		t.Fatal(err)
	}
	opened, err := junitReport(cmd, "check")
	if err != nil {
		t.Fatal(err)
	}
	next := junitReports(cmd, "check", opened)
	first, err := next()
	if err != nil || first != opened {
		t.Fatalf("the first run takes %p, %v; want the file already open %p", first, err, opened)
	}
	second, err := next()
	if err != nil || second == opened {
		t.Fatalf("why: each recheck writes the report anew\nsecond = %p, %v", second, err)
	}
	for _, j := range []*junitFile{opened, second} {
		j.discard()
		if _, err := j.file.f.Write(nil); !errors.Is(err, os.ErrClosed) {
			t.Errorf("after discard Write = %v, want the file closed", err)
		}
	}
}
