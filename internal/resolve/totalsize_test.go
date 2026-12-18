package resolve_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const (
	totalLimit = 120
	totalHint  = "GitLab refuses the pipeline: Total size of combined CI/CD configuration is too big"
	smallFile  = "job:\n  script: [x]\n"
)

func totalOpts(t *testing.T, total int64, includes int) includeOptions {
	t.Helper()

	target := targetWith(t, gitlabver.Limits{CIMaxTotalYAMLSizeBytes: total})

	return includeOptions{Target: &target, MaxIncludes: includes}
}

func localList(names ...string) string {
	var b strings.Builder
	b.WriteString("include:\n")
	for _, n := range names {
		b.WriteString("  - local: " + n + "\n")
	}

	return b.String()
}

func smallFiles(names ...string) map[string]string {
	files := make(map[string]string, len(names))
	for _, n := range names {
		files[n] = smallFile
	}

	return files
}

func totalRefusals(diags errs.List) []errs.Error {
	var out []errs.Error
	for _, e := range diags.Errs {
		if e.Code == "inc.limits" && strings.Contains(e.Msg, "ci_max_total_yaml_size_bytes") {
			out = append(out, e)
		}
	}

	return out
}

func totalMsg(form, target string, n int) string {
	return fmt.Sprintf("include: %s %q brings this include list to %d files, which GitLab counts as at least %d bytes, and ci_max_total_yaml_size_bytes is %d",
		form, target, n, 40*n, totalLimit)
}

func TestTheTotalSizeOfAnIncludeListIsFortyBytesPerFile(t *testing.T) {
	t.Parallel()

	t.Run("three neighbours of 5000 bytes pass: bytes are not added up", func(t *testing.T) {
		t.Parallel()

		big := padded(smallFile, 5000)
		root := repo(t, map[string]string{"a.yml": big, "b.yml": big, "c.yml": big})
		res, diags := runWith(t, root, rootFile, localList("a.yml", "b.yml", "c.yml"), totalOpts(t, totalLimit, 0))
		if !diags.IsEmpty() || res.Refused {
			t.Errorf("diagnostics = %v, refused = %v, want a pass: 3 x 40 = 120 is not over 120", messages(diags), res.Refused)
		}
	})

	t.Run("four neighbours give one refusal on the fourth entry", func(t *testing.T) {
		t.Parallel()

		src := localList("a.yml", "b.yml", "c.yml", "d.yml")
		root := repo(t, smallFiles("a.yml", "b.yml", "c.yml", "d.yml"))
		res, diags := runWith(t, root, rootFile, src, totalOpts(t, totalLimit, 0))
		if diags.Len() != 1 {
			t.Fatalf("diagnostics = %v, want exactly one", messages(diags))
		}
		got := diags.Errs[0]
		want := "include: local \"d.yml\" brings this include list to 4 files, which GitLab counts as at least 160 bytes, and ci_max_total_yaml_size_bytes is 120"
		if got.Code != "inc.limits" || got.Msg != want || got.Hint != totalHint {
			t.Errorf("diagnostic = %s %q hint %q, want inc.limits %q hint %q", got.Code, got.Msg, got.Hint, want, totalHint)
		}
		if line := lineAt(src, got.Pos); got.Pos.File != rootFile || line != "  - local: d.yml" {
			t.Errorf("position = %v on %q, want the fourth entry", got.Pos, line)
		}
		if !res.Refused {
			t.Error("phase 3 did not stop")
		}
	})

	t.Run("a nested list is a list of its own", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{
			"a.yml": localList("c.yml", "d.yml", "e.yml") + smallFile,
			"b.yml": smallFile, "c.yml": smallFile, "d.yml": smallFile, "e.yml": smallFile,
		})
		res, diags := runWith(t, root, rootFile, localList("a.yml", "b.yml"), totalOpts(t, totalLimit, 0))
		if !diags.IsEmpty() || res.Refused {
			t.Errorf("diagnostics = %v, want a pass: the root list holds 2 files, a.yml's list 3", messages(diags))
		}
	})

	t.Run("four in a nested list are refused at the fourth of it", func(t *testing.T) {
		t.Parallel()

		nested := localList("b.yml", "c.yml", "d.yml", "e.yml") + smallFile
		root := repo(t, map[string]string{"a.yml": nested, "b.yml": smallFile, "c.yml": smallFile, "d.yml": smallFile, "e.yml": smallFile})
		_, diags := runWith(t, root, rootFile, localList("a.yml"), totalOpts(t, totalLimit, 0))
		got := totalRefusals(diags)
		if len(got) != 1 || diags.Len() != 1 {
			t.Fatalf("diagnostics = %v, want exactly one total refusal", messages(diags))
		}
		if got[0].Msg != totalMsg("local", "e.yml", 4) || got[0].Pos.File != "a.yml" || lineAt(nested, got[0].Pos) != "  - local: e.yml" {
			t.Errorf("refusal = %q at %v, want e.yml in a.yml", got[0].Msg, got[0].Pos)
		}
	})

	t.Run("a nested list of four wins over the fourth of the root", func(t *testing.T) {
		t.Parallel()

		nested := localList("w.yml", "x.yml", "y.yml", "z.yml") + smallFile
		files := smallFiles("b.yml", "c.yml", "d.yml", "w.yml", "x.yml", "y.yml", "z.yml")
		files["a.yml"] = nested
		_, diags := runWith(t, repo(t, files), rootFile, localList("a.yml", "b.yml", "c.yml", "d.yml"), totalOpts(t, totalLimit, 0))
		got := totalRefusals(diags)
		if len(got) != 1 || diags.Len() != 1 || got[0].Pos.File != "a.yml" || got[0].Msg != totalMsg("local", "z.yml", 4) {
			t.Errorf("diagnostics = %v, want the one refusal on z.yml in a.yml: a nested list is walked before its entry is counted", messages(diags))
		}
	})

	t.Run("a root of 6000 bytes is not counted", func(t *testing.T) {
		t.Parallel()

		src := padded(localList("a.yml", "b.yml", "c.yml"), 6000)
		res, diags := runWith(t, repo(t, smallFiles("a.yml", "b.yml", "c.yml")), rootFile, src, totalOpts(t, totalLimit, 0))
		if !diags.IsEmpty() || res.Refused {
			t.Errorf("diagnostics = %v, want a pass: the root file is outside the sum", messages(diags))
		}
	})

	t.Run("the same file four times is refused at the fourth", func(t *testing.T) {
		t.Parallel()

		src := localList("a.yml", "a.yml", "a.yml", "a.yml")
		_, diags := runWith(t, repo(t, smallFiles("a.yml")), rootFile, src, totalOpts(t, totalLimit, 0))
		got := totalRefusals(diags)
		if len(got) != 1 || got[0].Msg != totalMsg("local", "a.yml", 4) || got[0].Pos.Line != 5 {
			t.Errorf("diagnostics = %v, want one refusal on the 4th entry at line 5: a repeat counts again", messages(diags))
		}
		three := localList("a.yml", "a.yml", "a.yml")
		if _, diags := runWith(t, repo(t, smallFiles("a.yml")), rootFile, three, totalOpts(t, totalLimit, 0)); !diags.IsEmpty() {
			t.Errorf("three repeats = %v, want a pass: the control of the row above", messages(diags))
		}
	})

	t.Run("a glob counts every file it matches, at the glob", func(t *testing.T) {
		t.Parallel()

		files := smallFiles("parts/a.yml", "parts/b.yml", "parts/c.yml", "parts/d.yml")
		const src = "include:\n  - local: parts/*.yml\n"
		res, diags := runWith(t, repo(t, files), rootFile, src, totalOpts(t, totalLimit, 0))
		got := totalRefusals(diags)
		if len(got) != 1 || diags.Len() != 1 || got[0].Msg != totalMsg("local", "parts/d.yml", 4) {
			t.Fatalf("diagnostics = %v, want one refusal on the fourth file of the glob", messages(diags))
		}
		if got[0].Pos.Line != 2 || !res.Refused {
			t.Errorf("position = %v, refused = %v, want the glob line 2 and a stop", got[0].Pos, res.Refused)
		}
		delete(files, "parts/d.yml")
		if res, diags := runWith(t, repo(t, files), rootFile, src, totalOpts(t, totalLimit, 0)); !diags.IsEmpty() || res.Refused {
			t.Errorf("three files = %v, want a pass: the control of the row above", messages(diags))
		}
	})

	t.Run("project files are counted one by one", func(t *testing.T) {
		t.Parallel()

		answers := map[resolve.ProjectRequest]projectAnswer{}
		for _, f := range []string{"a", "b", "c", "d"} {
			answers[projectReq("g/p", "main", "ci/"+f+".yml")] = projectAnswer{body: smallFile, sha: "0123456789abcdef0123456789abcdef01234567"}
		}
		src := "include:\n  - project: g/p\n    ref: main\n    file: [ci/a.yml, ci/b.yml, ci/c.yml, ci/d.yml]\n"
		opts := totalOpts(t, totalLimit, 0)
		opts.Project = projectOf(t, answers)
		_, diags := runWith(t, repo(t, nil), rootFile, src, opts)
		got := totalRefusals(diags)
		if len(got) != 1 || diags.Len() != 1 || !strings.Contains(got[0].Msg, "brings this include list to 4 files") || !strings.HasPrefix(got[0].Msg, "include: project ") {
			t.Errorf("diagnostics = %v, want one refusal on the fourth file of the project entry", messages(diags))
		}
	})
}

func TestAnEntryWithAnErrorUnderItIsNotCounted(t *testing.T) {
	t.Parallel()

	t.Run("a missing file", func(t *testing.T) {
		t.Parallel()

		_, diags := runWith(t, repo(t, smallFiles("a.yml", "b.yml", "c.yml")), rootFile, localList("a.yml", "missing.yml", "b.yml", "c.yml"), totalOpts(t, totalLimit, 0))
		if got := codesOfDiags(diags); !slices.Equal(got, []string{"inc.local"}) {
			t.Errorf("codes = %v (%v), want only inc.local: the missing file is not counted, so 3 files stay within the limit", got, messages(diags))
		}
	})

	t.Run("an error inside a nested list", func(t *testing.T) {
		t.Parallel()

		files := smallFiles("a.yml", "b.yml", "c.yml")
		files["d.yml"] = localList("nowhere.yml") + smallFile
		_, diags := runWith(t, repo(t, files), rootFile, localList("a.yml", "b.yml", "c.yml", "d.yml"), totalOpts(t, totalLimit, 0))
		if got := codesOfDiags(diags); !slices.Equal(got, []string{"inc.local"}) {
			t.Errorf("codes = %v (%v), want only the nested inc.local: d.yml has an error under it and is not counted", got, messages(diags))
		}
		if len(diags.Errs) == 1 && diags.Errs[0].Pos.File != "d.yml" {
			t.Errorf("the error stands in %q, want d.yml", diags.Errs[0].Pos.File)
		}
	})
}

func TestTheIncludeCountLimitIsReportedAloneWhenItComesFirst(t *testing.T) {
	t.Parallel()

	files := smallFiles("a.yml", "b.yml", "c.yml", "d.yml")
	_, diags := runWith(t, repo(t, files), rootFile, localList("a.yml", "b.yml", "c.yml", "d.yml"), totalOpts(t, 80, 3))
	if diags.Len() != 1 {
		t.Fatalf("diagnostics = %v, want exactly one", messages(diags))
	}
	if got := diags.Errs[0]; got.Code != "inc.limits" || strings.Contains(got.Msg, "ci_max_total_yaml_size_bytes") || !strings.Contains(got.Hint, "Maximum of 3 nested includes are allowed!") {
		t.Errorf("diagnostic = %s %q hint %q, want the ci_max_includes refusal", got.Code, got.Msg, got.Hint)
	}
}

func TestAZeroTotalLimitMeansTheDefault(t *testing.T) {
	t.Parallel()

	names := make([]string, 0, 30)
	for i := range 30 {
		names = append(names, fmt.Sprintf("f%02d.yml", i))
	}
	res, diags := runWith(t, repo(t, smallFiles(names...)), rootFile, localList(names...), totalOpts(t, 0, 0))
	if !diags.IsEmpty() || res.Refused {
		t.Errorf("diagnostics = %v, want a pass: the default of 314572800 bytes is far above 40 x 30", messages(diags))
	}
}
