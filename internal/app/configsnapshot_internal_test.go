package app

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/testfs"
)

func TestLoadConfigDoesNotShareTheListsOfASnapshot(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	spare := func() errs.List {
		list := errs.List{Errs: make([]errs.Error, 0, 8)}
		list.Add(errs.New("zzz.broken", errs.Position{}, "zzz from the snapshot"))

		return list
	}
	snap := &ConfigSnapshot{root: root, diags: spare()}
	snap.loaded.Warnings = spare()

	first, _, firstDiags := loadConfig(context.Background(), root, LintOptions{Config: snap, ProfileInput: ProfileInput{Profile: "zzz-first"}})
	first.Warnings.Add(errs.New("zzz.first", errs.Position{}, "zzz first"))
	second, _, secondDiags := loadConfig(context.Background(), root, LintOptions{Config: snap, ProfileInput: ProfileInput{Profile: "zzz-second"}})
	second.Warnings.Add(errs.New("zzz.second", errs.Position{}, "zzz second"))

	for _, c := range []struct {
		name string
		list errs.List
		want string
	}{
		{"diagnostics of the first run", firstDiags, "zzz-first"},
		{"diagnostics of the second run", secondDiags, "zzz-second"},
		{"warnings of the first run", first.Warnings, "zzz first"},
		{"warnings of the second run", second.Warnings, "zzz second"},
	} {
		if len(c.list.Errs) != 2 || !strings.Contains(c.list.Errs[len(c.list.Errs)-1].Msg, c.want) {
			t.Errorf("why: two runs over one snapshot append to their own lists\n%s = %v, want the snapshot's entry and one naming %q", c.name, c.list.Errs, c.want)
		}
	}
	if len(snap.diags.Errs) != 1 || len(snap.loaded.Warnings.Errs) != 1 {
		t.Errorf("the snapshot grew: diags %v, warnings %v", snap.diags.Errs, snap.loaded.Warnings.Errs)
	}
}
