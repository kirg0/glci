package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

func parseOK(t *testing.T, file, src string) *yamlutil.ParseResult {
	t.Helper()

	r, list := yamlutil.Parse(file, []byte(src))
	if !list.IsEmpty() {
		t.Fatalf("Parse(%q, ...) = %v, want it parsed; the source is\n%s", file, list.Errs, src)
	}
	if r == nil {
		t.Fatalf("Parse(%q, ...) returned no result and no error", file)
	}

	return r
}

func jobNames(t *testing.T, r *yamlutil.ParseResult) []string {
	t.Helper()

	entries, ok := yamlutil.Mapping(r.File, r.Body)
	if !ok {
		t.Fatalf("the body of %s is not a mapping: %v", r.File, r.Body)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Key)
	}

	return out
}

func warningsOf(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Code+"@"+e.Pos.String()+": "+e.Msg)
	}

	return out
}

func hasCode(list errs.List, code string) bool {
	for _, e := range list.Errs {
		if e.Code == code {
			return true
		}
	}

	return false
}

func valueAt(t *testing.T, r *yamlutil.ParseResult, path string) string {
	t.Helper()

	node := r.Body
	for key := range strings.SplitSeq(path, ".") {
		entries, ok := yamlutil.Mapping(r.File, node)
		if !ok {
			t.Fatalf("%s: %q is not a mapping", path, key)
		}
		found := false
		for _, e := range entries {
			if e.Key == key {
				node, found = e.Value, true

				break
			}
		}
		if !found {
			t.Fatalf("%s: no key %q in the tree", path, key)
		}
	}
	s, ok := yamlutil.Scalar(node)
	if !ok {
		t.Fatalf("%s does not hold a scalar: %v", path, node)
	}

	return s
}

func TestParseDocumentStream(t *testing.T) {
	t.Parallel()

	const header = "spec:\n  inputs:\n    stage:\n      default: test\n"

	cases := []struct {
		name     string
		src      string
		wantJobs []string
		wantSpec bool
		wantWarn int
	}{{
		name:     "one_document_is_the_body",
		src:      "build:\n  script: [make]\n",
		wantJobs: []string{"build"},
	}, {
		name:     "a_header_makes_the_last_document_the_body",
		src:      header + "---\nscan:\n  script: [scan]\n",
		wantJobs: []string{"scan"},
		wantSpec: true,
	}, {
		name:     "without_spec_the_first_document_is_the_body",
		src:      "build:\n  script: [make]\n---\nscan:\n  script: [scan]\n",
		wantJobs: []string{"build"},
		wantWarn: 1,
	}, {
		name:     "three_documents_with_a_header_lose_the_middle",
		src:      header + "---\nmiddle:\n  script: [nope]\n---\nscan:\n  script: [scan]\n",
		wantJobs: []string{"scan"},
		wantSpec: true,
		wantWarn: 1,
	}, {
		name:     "a_leading_marker_costs_a_document",
		src:      "---\n" + header + "---\nmiddle:\n  script: [middle]\n---\nlast:\n  script: [last]\n",
		wantJobs: []string{"middle"},
		wantSpec: true,
		wantWarn: 1,
	}, {
		name:     "three_documents_without_a_header_lose_the_tail",
		src:      "build:\n  script: [make]\n---\nmiddle:\n  script: [nope]\n---\nscan:\n  script: [scan]\n",
		wantJobs: []string{"build"},
		wantWarn: 2,
	}, {
		name:     "a_leading_marker_changes_nothing",
		src:      "---\n" + header + "---\nscan:\n  script: [scan]\n",
		wantJobs: []string{"scan"},
		wantSpec: true,
	}, {
		name:     "spec_alone_in_one_document_is_not_a_header",
		src:      header,
		wantJobs: []string{"spec"},
		wantWarn: 0,
	}, {
		name:     "a_first_document_that_is_not_a_mapping_is_no_header",
		src:      "- one\n- two\n---\nscan:\n  script: [scan]\n",
		wantWarn: 1,
	}}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			r := parseOK(t, "ci.yml", c.src)

			if c.wantJobs != nil {
				got := jobNames(t, r)
				if strings.Join(got, ",") != strings.Join(c.wantJobs, ",") {
					t.Errorf("the body holds %v, want %v", got, c.wantJobs)
				}
			}
			if got := r.Specs != nil; got != c.wantSpec {
				t.Errorf("a header was recognised: %v, want %v", got, c.wantSpec)
			}
			if got := r.Warnings.Len(); got != c.wantWarn {
				t.Errorf("Parse warned %d times, want %d: %v", got, c.wantWarn, warningsOf(r.Warnings))
			}
		})
	}
}

func TestParseNamesDroppedDocumentsByPosition(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs: {}\n---\nmiddle:\n  script: [nope]\n---\nscan:\n  script: [scan]\n"

	r := parseOK(t, "ci.yml", src)
	if r.Warnings.Len() != 1 {
		t.Fatalf("Parse warned %v, want one dropped document", warningsOf(r.Warnings))
	}
	w := r.Warnings.Errs[0]
	if w.Code != "cfg.spec" {
		t.Errorf("the dropped document is reported as %q, want cfg.spec", w.Code)
	}
	if w.Pos.File != "ci.yml" || w.Pos.Line != 4 {
		t.Errorf("the dropped document is reported at %s, want ci.yml:4 - where \"middle\" stands", w.Pos)
	}
	if strings.Contains(w.Msg, "#") || strings.Contains(w.Msg, "second document") {
		t.Errorf("the message %q addresses a document by number; GitLab has none", w.Msg)
	}
}

func TestParseLeavesSpecInTheBodyToPhase8(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    a:\n      default: x\n---\nspec:\n  inputs: {}\nscan:\n  script: [scan]\n"

	r := parseOK(t, "ci.yml", src)
	if r.Specs == nil {
		t.Fatal("the header was not recognised, so the case is not about the body")
	}
	for _, w := range r.Warnings.Errs {
		if w.Pos.Line == 6 {
			t.Errorf("Parse reported spec: in the body as %s %q; that answer is phase 8's", w.Code, w.Msg)
		}
	}
}

func TestParseCollapsesDuplicateKeys(t *testing.T) {
	t.Parallel()

	const src = "build:\n  stage: one\n  stage: two\n  script: [make]\n" +
		"test:\n  script: [t]\n" +
		"test:\n  image: again\n"

	r := parseOK(t, "ci.yml", src)

	if got := jobNames(t, r); strings.Join(got, ",") != "build,test" {
		t.Fatalf("the body holds %v, want one build and one test", got)
	}
	if got := valueAt(t, r, "build.stage"); got != "two" {
		t.Errorf("build.stage is %q, want the last occurrence to have won", got)
	}
	if got := valueAt(t, r, "test.image"); got != "again" {
		t.Errorf("test.image is %q, want the last test: to have replaced the first", got)
	}

	var dupes []errs.Error
	for _, w := range r.Warnings.Errs {
		if w.Code == "cfg.dupes" {
			dupes = append(dupes, w)
		}
	}
	if len(dupes) != 2 {
		t.Fatalf("Parse reported %d duplicates, want the stage: and the test:: %v",
			len(dupes), warningsOf(r.Warnings))
	}
	if dupes[0].Pos.Line != 2 || !strings.Contains(dupes[0].Msg, "ci.yml:3") {
		t.Errorf("the dropped stage: is reported at %s saying %q, want ci.yml:2 naming ci.yml:3",
			dupes[0].Pos, dupes[0].Msg)
	}
	if dupes[1].Pos.Line != 5 || !strings.Contains(dupes[1].Msg, "ci.yml:7") {
		t.Errorf("the dropped test: is reported at %s saying %q, want ci.yml:5 naming ci.yml:7",
			dupes[1].Pos, dupes[1].Msg)
	}
}

func TestParseDropsWhatTheLosingDuplicateHeld(t *testing.T) {
	t.Parallel()

	const src = "build:\n  stage: one\n  stage: two\nbuild:\n  image: alpine\n"

	r := parseOK(t, "ci.yml", src)
	if got := r.Warnings.Len(); got != 1 {
		t.Fatalf("Parse warned %d times, want only the dropped build:: %v", got, warningsOf(r.Warnings))
	}
	if got := r.Warnings.Errs[0].Pos.Line; got != 1 {
		t.Errorf("the one warning points at line %d, want line 1 - the build: that lost", got)
	}
}

func TestParseCollapsesDuplicatesInTheHeader(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    first:\n      default: a\n" +
		"spec:\n  inputs:\n    second:\n      default: b\n" +
		"---\nscan:\n  script: [scan]\n"

	r := parseOK(t, "ci.yml", src)
	if r.Specs == nil {
		t.Fatal("no header was recognised, want the collapsed spec: to be one")
	}
	if got := inputNames(t, r.Specs); len(got) != 1 || got[0] != "second" {
		t.Errorf("the header declares %v, want the last spec: to have won", got)
	}
	if !hasCode(r.Warnings, "cfg.dupes") {
		t.Errorf("the duplicate spec: was collapsed silently: %v", warningsOf(r.Warnings))
	}
}

func TestParseLeavesTheDroppedDocumentsAlone(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs: {}\n---\nmiddle:\n  stage: one\n  stage: two\n---\nscan:\n  script: [scan]\n"

	r := parseOK(t, "ci.yml", src)
	if hasCode(r.Warnings, "cfg.dupes") {
		t.Errorf("Parse reported a duplicate of a dropped document: %v", warningsOf(r.Warnings))
	}
}

func TestParseWarningsAreOrderedByPosition(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs: {}\nspec:\n  inputs: {}\n" +
		"---\nmiddle:\n  script: [nope]\n" +
		"---\nscan:\n  stage: one\n  stage: two\n"

	r := parseOK(t, "ci.yml", src)
	if r.Warnings.Len() < 3 {
		t.Fatalf("Parse warned %v, want the header dupe, the dropped document and the body dupe",
			warningsOf(r.Warnings))
	}
	last := 0
	for _, w := range r.Warnings.Errs {
		if w.Pos.Line < last {
			t.Fatalf("warning at line %d follows one at line %d: %v", w.Pos.Line, last, warningsOf(r.Warnings))
		}
		last = w.Pos.Line
	}
}

func TestParseNormalisesTheSource(t *testing.T) {
	t.Parallel()

	const src = "build:\n  script: [make]\n"

	for _, c := range []struct {
		name string
		src  []byte
	}{
		{"bom", append(append([]byte{}, utf8BOM...), src...)},
		{"crlf", []byte(crlf(src))},
		{"both", append(append([]byte{}, utf8BOM...), []byte(crlf(src))...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			r := parseOK(t, "ci.yml", string(c.src))
			if got := jobNames(t, r); len(got) != 1 || got[0] != "build" {
				t.Errorf("the body holds %v, want the one job named build with nothing glued to it", got)
			}
		})
	}
}

func TestParseSyntaxErrorIsTheOnlyFailure(t *testing.T) {
	t.Parallel()

	r, list := yamlutil.Parse("ci.yml", []byte("build:\n  script: [make\n"))
	if list.IsEmpty() {
		t.Fatalf("Parse accepted an unterminated flow sequence, result %v", r)
	}
	if r != nil {
		t.Errorf("Parse returned a result alongside a syntax error: %v", r)
	}
	e := list.Errs[0]
	if e.Code != "cfg.yaml" {
		t.Errorf("the syntax error is reported as %q, want cfg.yaml", e.Code)
	}
	if e.Pos.File != "ci.yml" || e.Pos.Line == 0 {
		t.Errorf("the syntax error is at %s, want a file and a line", e.Pos)
	}
	if strings.Contains(e.Msg, "\n") {
		t.Errorf("the message spans lines, want one line (ADR-0007):\n%s", e.Msg)
	}
}

func TestParseReadsABlankDocumentAsAnEmptyMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  []byte
	}{
		{"null", []byte("null\n")},
		{"null_without_a_final_newline", []byte("null")},
		{"tilde", []byte("~\n")},
		{"false", []byte("false\n")},
		{"empty_quoted_string", []byte("''\n")},
		{"empty_flow_mapping", []byte("{}\n")},
		{"empty_flow_sequence", []byte("[]\n")},
		{"comment", []byte("# nothing\n")},
		{"comment_crlf", []byte("# nothing\r\n")},
		{"bare_divider", []byte("---\n")},
		{"two_bare_dividers", []byte("---\n---\n")},
		{"bom_alone", []byte{0xEF, 0xBB, 0xBF}},
		{"bom_and_a_comment", append([]byte{0xEF, 0xBB, 0xBF}, "# c\n"...)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			r, list := yamlutil.Parse("ci.yml", c.src)
			if !list.IsEmpty() {
				t.Fatalf("Parse(%q) = %v, want a blank document accepted", c.src, warningsOf(list))
			}
			if r == nil {
				t.Fatalf("Parse(%q) returned no result and no error", c.src)
			}
			if r.Body == nil {
				t.Fatalf("Parse(%q) left the body nil, want the empty mapping GitLab reads a blank document as", c.src)
			}
			entries, ok := yamlutil.Mapping(r.File, r.Body)
			if !ok {
				t.Fatalf("Parse(%q) body is %T, want a mapping", c.src, r.Body)
			}
			if len(entries) != 0 {
				t.Errorf("Parse(%q) body holds %d keys, want none", c.src, len(entries))
			}
			if r.Specs != nil {
				t.Errorf("Parse(%q) found a header in a blank file", c.src)
			}
			if !r.Warnings.IsEmpty() {
				t.Errorf("Parse(%q) warned: %v", c.src, warningsOf(r.Warnings))
			}
		})
	}
}

func TestParseDoesNotCountABlankDocument(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		src      []byte
		wantJobs []string
	}{
		{"a_comment_document_before_the_body", []byte("# c\n---\njob:\n  script: x\n"), []string{"job"}},
		{"a_comment_document_before_the_body_crlf", []byte("# c\r\n---\r\njob:\r\n  script: x\r\n"), []string{"job"}},
		{"spec_before_a_blank_document", []byte("spec:\n  inputs: {}\n---\n"), []string{"spec"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			r := parseOK(t, "ci.yml", string(c.src))
			if got := jobNames(t, r); strings.Join(got, ",") != strings.Join(c.wantJobs, ",") {
				t.Errorf("the body holds %v, want %v", got, c.wantJobs)
			}
			if r.Specs != nil {
				t.Error("a header was recognised, want none: the only document with content is the body")
			}
			if !r.Warnings.IsEmpty() {
				t.Errorf("Parse warned: %v, want nothing; no content was dropped", warningsOf(r.Warnings))
			}
		})
	}
}

func TestParseCarriesTheHeaderSubtree(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    stage:\n" +
		"      default: test\n" +
		"      description: where the job runs\n" +
		"    level:\n" +
		"      type: string\n" +
		"      options: [low, high]\n" +
		"      regex: ^(low|high)$\n" +
		"    bare:\n" +
		"---\nscan:\n  script: [scan]\n"

	r := parseOK(t, "ci.yml", src)
	if r.Specs == nil {
		t.Fatal("no header was recognised")
	}
	want := []string{"stage", "level", "bare"}
	got := inputNames(t, r.Specs)
	if len(got) != len(want) {
		t.Fatalf("the header declares %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("input %d is %q, want %q", i, got[i], want[i])
		}
	}
	if r.Specs.Position.Line != 1 {
		t.Errorf("the header is placed at %s, want line 1", r.Specs.Position)
	}
}

func inputNames(t *testing.T, h *yamlutil.SpecHeader) []string {
	t.Helper()

	entries, ok := yamlutil.Mapping(h.Position.File, h.Node)
	if !ok {
		t.Fatalf("spec: holds %v, want a mapping", h.Node)
	}
	var names []string
	for _, entry := range entries {
		if entry.Key != "inputs" {
			continue
		}
		inputs, isMapping := yamlutil.Mapping(h.Position.File, entry.Value)
		if !isMapping {
			t.Fatalf("spec:inputs holds %v, want a mapping", entry.Value)
		}
		for _, input := range inputs {
			names = append(names, input.Key)
		}
	}

	return names
}
