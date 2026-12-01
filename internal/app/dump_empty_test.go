package app_test

import (
	"context"
	"slices"
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/resolve"
)

type resolvingRun struct {
	name           string
	run            func(t *testing.T, root string) (failed bool, document []byte, diags errs.List, streamCodes []string)
	reachesPhase8  bool
	printsDocument bool
}

func resolvingRuns() []resolvingRun {
	opts := func(root string) app.LintOptions {
		return app.LintOptions{File: ".gitlab-ci.yml", Root: root, GitLabVersion: pinnedVersion}
	}
	dump := func(form app.DumpForm) func(t *testing.T, root string) (bool, []byte, errs.List, []string) {
		return func(t *testing.T, root string) (bool, []byte, errs.List, []string) {
			t.Helper()

			rec := &recorder{}
			res, err := app.Dump(context.Background(), app.DumpOptions{LintOptions: opts(root), Form: form}, emitter(rec))
			if err != nil {
				t.Fatalf("Dump returned an environment error, want the configuration judged (exit 2 or 0, not 3): %v", err)
			}
			switch {
			case form == app.FormMerged && res.Pipeline != nil:
				t.Errorf("pipeline = %+v, want nil: the merged form stops before phase 8, which builds the model", res.Pipeline)
			case form != app.FormMerged && (res.Pipeline != nil) != (res.Document != nil):
				t.Errorf("pipeline present %t, typed document present %t; both are what phase 8 leaves, so they come together or not at all", res.Pipeline != nil, res.Document != nil)
			}

			return res.Failed(), res.Document, res.Diags, errorEventCodes(t, rec)
		}
	}

	return []resolvingRun{
		{name: "lint", run: func(t *testing.T, root string) (bool, []byte, errs.List, []string) {
			t.Helper()

			rec := &recorder{}
			res, err := app.Lint(context.Background(), opts(root), emitter(rec))
			if err != nil {
				t.Fatalf("Lint returned an environment error, want the configuration judged (exit 2 or 0, not 3): %v", err)
			}
			if ran := res.Reached >= resolve.PhaseTyped; (res.Pipeline != nil) != ran {
				t.Errorf("pipeline present %t with phase %v reached; the model exists exactly when phase 8 ran", res.Pipeline != nil, res.Reached)
			}

			return res.Failed(), nil, res.Diags, errorEventCodes(t, rec)
		}, reachesPhase8: true},
		{name: "dump_merged", run: dump(app.FormMerged), printsDocument: true},
		{name: "dump_typed", run: dump(app.FormTyped), reachesPhase8: true, printsDocument: true},
	}
}

func TestAFileOfWhitespaceIsRefusedByEveryCommand(t *testing.T) {
	t.Parallel()

	sources := []struct {
		name string
		src  []byte
	}{
		{"zero_bytes", []byte{}},
		{"two_newlines", []byte("\n\n")},
		{"space_and_tab", []byte(" \t")},
		{"crlf", []byte("\r\n")},
		{"vertical_tab_and_form_feed", []byte("\v\f")},
		{"all_six", []byte(" \t\n\v\f\r")},
	}

	for _, run := range resolvingRuns() {
		for _, s := range sources {
			t.Run(run.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				root := writeRepo(t, map[string]string{".gitlab-ci.yml": string(s.src)})

				failed, doc, diags, stream := run.run(t, root)
				if !failed {
					t.Fatal("the run succeeded, want a blocking cfg.file (exit 2)")
				}
				if codes, want := codesOf(diags), []string{"cfg.file"}; !slices.Equal(codes, want) {
					t.Errorf("diagnostics = %v, want %v", codes, want)
				}
				if want := []string{"cfg.file"}; !slices.Equal(stream, want) {
					t.Errorf("error events = %v, want %v", stream, want)
				}
				if doc != nil {
					t.Errorf("document = %q, want nil; nothing was resolved, so there is no snapshot", doc)
				}
			})
		}
	}
}

func TestDumpPrintsABlankDocumentAsAnEmptyMapping(t *testing.T) {
	t.Parallel()

	sources := []struct {
		name  string
		src   []byte
		notes []string
	}{
		{name: "null", src: []byte("null\n")},
		{name: "null_without_a_final_newline", src: []byte("null")},
		{name: "tilde", src: []byte("~\n")},
		{name: "false", src: []byte("false\n")},
		{name: "empty_quoted_string", src: []byte("''\n")},
		{name: "empty_flow_mapping", src: []byte("{}\n")},
		{name: "empty_flow_sequence", src: []byte("[]\n")},
		{name: "comment", src: []byte("# nothing\n")},
		{name: "comment_crlf_without_a_final_newline", src: []byte("# nothing\r\n# more"), notes: []string{"cfg.crlf"}},
		{name: "bare_divider", src: []byte("---\n")},
		{name: "two_bare_dividers", src: []byte("---\n---\n")},
		{name: "bom_alone", src: []byte{0xEF, 0xBB, 0xBF}, notes: []string{"cfg.bom"}},
		{name: "bom_and_a_comment", src: append([]byte{0xEF, 0xBB, 0xBF}, "# c\n"...), notes: []string{"cfg.bom"}},
		{name: "plain_no", src: []byte("no\n")},
		{name: "plain_off_uppercase", src: []byte("OFF\n")},
	}

	for _, run := range resolvingRuns() {
		for _, s := range sources {
			t.Run(run.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				root := writeRepo(t, map[string]string{".gitlab-ci.yml": string(s.src)})

				failed, doc, diags, stream := run.run(t, root)

				var want []string
				if run.reachesPhase8 {
					want = []string{"cfg.jobs"}
				}
				if got := codesOf(diags); !slices.Equal(got, want) {
					t.Errorf("diagnostics = %v, want %v: a blank document is the empty mapping, and the empty "+
						"mapping declares no visible job (SPEC §23 item 24)", got, want)
				}
				if got := failed; got != (len(want) > 0) {
					t.Errorf("failed = %v, want %v (diagnostics %v)", got, len(want) > 0, codesOf(diags))
				}
				if wantStream := slices.Concat(s.notes, want); !slices.Equal(stream, wantStream) {
					t.Errorf("error events = %v, want %v", stream, wantStream)
				}

				if !run.printsDocument {
					if doc != nil {
						t.Errorf("document = %q, want nil: lint judges and prints no tree", doc)
					}

					return
				}
				if got, want := string(doc), "{}\n"; got != want {
					t.Errorf("document = %q, want %q; the tree came together, so it is printed whatever the verdict", got, want)
				}
			})
		}
	}
}

func TestARootThatIsNotAMappingIsReportedOnce(t *testing.T) {
	t.Parallel()

	sources := []struct {
		name string
		src  []byte
	}{
		{"plain_scalar", []byte("foo\n")},
		{"no_break_space", []byte{0xC2, 0xA0}},
		{"ideographic_space", []byte{0xE3, 0x80, 0x80}},
		{"quoted_no", []byte("'no'\n")},
		{"plain_yes", []byte("yes\n")},
	}

	for _, run := range resolvingRuns() {
		for _, s := range sources {
			t.Run(run.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				root := writeRepo(t, map[string]string{".gitlab-ci.yml": string(s.src)})

				failed, _, diags, stream := run.run(t, root)
				if !failed {
					t.Fatal("the run succeeded, want cfg.schema (exit 2)")
				}
				if codes, want := codesOf(diags), []string{"cfg.schema"}; !slices.Equal(codes, want) {
					t.Fatalf("diagnostics = %v, want exactly %v", codes, want)
				}
				if got, want := diags.Errs[0].Msg, "Invalid configuration format"; got != want {
					t.Errorf("message = %q, want %q", got, want)
				}
				if want := []string{"cfg.schema"}; !slices.Equal(stream, want) {
					t.Errorf("error events = %v, want exactly %v", stream, want)
				}
			})
		}
	}
}

func TestAnEmptyIncludedFileRefusesTheConfiguration(t *testing.T) {
	t.Parallel()

	sources := []struct {
		name string
		body string
		code string
	}{
		{"zero_bytes", "", "inc.local"},
		{"whitespace", " \t\n\v\f\r\n", "inc.local"},
		{"false", "false\n", "cfg.schema"},
		{"comment", "# nothing here any more\n", "cfg.schema"},
		{"empty_mapping", "{}\n", "cfg.schema"},
	}

	for _, run := range resolvingRuns() {
		for _, s := range sources {
			t.Run(run.name+"/"+s.name, func(t *testing.T) {
				t.Parallel()

				root := writeRepo(t, map[string]string{
					".gitlab-ci.yml": "include:\n  - local: /ci/a.yml\nroot:\n  script: echo root\n",
					"ci/a.yml":       s.body,
				})

				failed, doc, diags, stream := run.run(t, root)
				if !failed {
					t.Fatal("the run succeeded; an empty included file refuses the configuration (exit 2)")
				}
				if codes, want := codesOf(diags), []string{s.code}; !slices.Equal(codes, want) {
					t.Errorf("diagnostics = %v, want exactly %v", codes, want)
				}
				if want := []string{s.code}; !slices.Equal(stream, want) {
					t.Errorf("error events = %v, want exactly %v", stream, want)
				}
				if doc != nil {
					t.Errorf("document = %q, want nil; the server sends no merged_yaml for this configuration", doc)
				}
			})
		}
	}
}

func TestAnEmptyIncludedFileDoesNotSilenceTheRestOfTheBlock(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n" +
			"  - local: /ci/a.yml\n" +
			"  - local: /ci/nosuch.yml\n" +
			"root:\n  script: echo root\n",
		"ci/a.yml": "",
	})

	for _, run := range resolvingRuns() {
		t.Run(run.name, func(t *testing.T) {
			t.Parallel()

			failed, doc, diags, stream := run.run(t, root)
			if !failed {
				t.Fatal("the run succeeded, want both include diagnostics (exit 2)")
			}
			if codes, want := codesOf(diags), []string{"inc.local", "inc.local"}; !slices.Equal(codes, want) {
				t.Fatalf("diagnostics = %v, want the empty file and the missing one, both in one run", codes)
			}
			if got, want := diags.Errs[1].Msg, `local file "ci/nosuch.yml" does not exist`; got != want {
				t.Errorf("second diagnostic = %q, want %q", got, want)
			}
			if len(stream) != 2 {
				t.Errorf("error events = %v, want both diagnostics on the stream", stream)
			}
			if doc != nil {
				t.Errorf("document = %q, want nil", doc)
			}
		})
	}
}
