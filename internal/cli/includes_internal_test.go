package cli

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
)

func TestIncludeTableAlignsDoubleCellRunes(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	writeIncludeTable(&out, []app.IncludeEntry{
		{Depth: 1, Form: "local", Addr: "构建.yml", Status: "read"},
		{Depth: 2, Form: "local", Addr: "zzz.yml", Status: "read"},
	})

	want := "INCLUDE          STRATEGY  STATUS  CACHED\n" +
		"local 构建.yml   -         read    -\n" +
		"  local zzz.yml  -         read    -\n"
	if diff := cmp.Diff(want, out.String()); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
}
