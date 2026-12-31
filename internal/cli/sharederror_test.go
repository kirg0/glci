package cli_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

func TestMatrixStreamOfASharedChildError(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{
		".glci/config.yml": "profiles:\n  web:\n    source: web\n    ref: main\n",
		".gitlab-ci.yml":   "down:\n  trigger:\n    include: child.yml\n",
		"child.yml":        "inner:\n  extends: .zzz-missing\n  script: [x]\n",
	})
	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, profileScreenArgs("matrix", dir), true, rec.run)
	if got.code != 2 || rec.calls != 1 {
		t.Fatalf("code %d, calls %d, want 2 and 1\nstderr: %s", got.code, rec.calls, got.stderr)
	}

	type recorded struct {
		Type    string      `json:"type"`
		Profile string      `json:"profile"`
		Resolve string      `json:"resolve,omitempty"`
		Code    string      `json:"code,omitempty"`
		Message string      `json:"message,omitempty"`
		Pos     *events.Pos `json:"pos,omitempty"`
	}
	var stream []recorded
	for _, ev := range rec.got {
		switch d := ev.Data.(type) {
		case events.ProfileStarted:
			stream = append(stream, recorded{Type: string(ev.Type), Profile: d.Profile, Resolve: d.Resolve})
		case events.Error:
			stream = append(stream, recorded{Type: string(ev.Type), Profile: d.Profile, Code: d.Code, Message: d.Message, Pos: d.Pos})
		}
	}
	text, err := json.MarshalIndent(stream, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../testdata/tui/shared-child-error.json")
	if err != nil {
		t.Logf("got:\n%s", text)
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(want), string(text)+"\n"); diff != "" {
		t.Errorf("the fixture of the Checks screen is not the stream of this project (-fixture +run):\n%s", diff)
	}
}
