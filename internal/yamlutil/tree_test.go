package yamlutil_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/yamlutil"
)

func TestDecodeDuplicateKeyLastWins(t *testing.T) {
	t.Parallel()

	t.Run("nested_mapping", func(t *testing.T) {
		t.Parallel()

		const src = "checks:\n" +
			"  fail_on: block\n" +
			"  fail_on: warn\n"

		var out doc
		d := decodeOK(t, "config.yml", []byte(src), &out)

		if out.Checks.FailOn != "warn" {
			t.Errorf("checks.fail_on = %q, want %q: the last occurrence wins, as GitLab's loader resolves it", out.Checks.FailOn, "warn")
		}
		wantMsgs := []string{`duplicate key "fail_on" is dropped, the one at config.yml:3:3 wins`}
		if diff := cmp.Diff(wantMsgs, messagesOf(d.Dupes)); diff != "" {
			t.Errorf("Dupes messages (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"config.yml:2:3"}, positionsOf(d.Dupes)); diff != "" {
			t.Errorf("Dupes positions (-want +got): the diagnostic points at the occurrence that was dropped\n%s", diff)
		}
		if got, want := d.Pos("checks.fail_on").String(), "config.yml:3:3"; got != want {
			t.Errorf("Pos(\"checks.fail_on\") = %q, want %q: the surviving occupant of the key is the one at the end", got, want)
		}
	})

	t.Run("top_level_and_three_occurrences", func(t *testing.T) {
		t.Parallel()

		const src = "version: 1\n" +
			"version: 2\n" +
			"version: 3\n"

		var out doc
		d := decodeOK(t, "config.yml", []byte(src), &out)

		if out.Version != 3 {
			t.Errorf("version = %d, want 3", out.Version)
		}
		if diff := cmp.Diff([]string{"config.yml:1:1", "config.yml:2:1"}, positionsOf(d.Dupes)); diff != "" {
			t.Errorf("Dupes positions (-want +got): three occurrences drop two\n%s", diff)
		}
	})

	t.Run("quoting_does_not_make_a_second_key", func(t *testing.T) {
		t.Parallel()

		const src = "checks:\n" +
			"  \"fail_on\": block\n" +
			"  'fail_on': warn\n"

		var out doc
		d := decodeOK(t, "config.yml", []byte(src), &out)

		if out.Checks.FailOn != "warn" {
			t.Errorf("checks.fail_on = %q, want %q", out.Checks.FailOn, "warn")
		}
		if len(d.Dupes) != 1 {
			t.Errorf("Dupes = %v, want exactly one: quoting is not part of the name of a key", d.Dupes)
		}
	})

	t.Run("inside_a_sequence_element", func(t *testing.T) {
		t.Parallel()

		const src = "items:\n" +
			"  - name: a\n" +
			"    path: first\n" +
			"    path: second\n"

		var out doc
		d := decodeOK(t, "config.yml", []byte(src), &out)

		want := []item{{Name: "a", Path: "second"}}
		if diff := cmp.Diff(want, out.Items); diff != "" {
			t.Errorf("items (-want +got): collapsing reaches inside sequence elements\n%s", diff)
		}
		if diff := cmp.Diff([]string{"config.yml:3:5"}, positionsOf(d.Dupes)); diff != "" {
			t.Errorf("Dupes positions (-want +got):\n%s", diff)
		}
	})

	t.Run("a_document_without_duplicates_reports_none", func(t *testing.T) {
		t.Parallel()

		const src = "version: 1\nchecks:\n  fail_on: warn\n"

		var out doc
		d := decodeOK(t, "config.yml", []byte(src), &out)

		if len(d.Dupes) != 0 {
			t.Errorf("Dupes = %v, want empty; a warning on a clean file is noise that teaches readers to ignore the channel", d.Dupes)
		}
	})
}

func TestDecodePosIndexesEveryKey(t *testing.T) {
	t.Parallel()

	const src = "version: 1\n" +
		"gitlab:\n" +
		"  url: https://gitlab.example.com\n" +
		"  limits:\n" +
		"    ci_max_includes: 150\n" +
		"variables:\n" +
		"  DEPLOY_HOST: staging.local\n" +
		"checks:\n" +
		"  skip:\n" +
		"    - cfg.crlf\n" +
		"    - cfg.bom\n" +
		"items:\n" +
		"  - name: a\n" +
		"    path: fixtures/a.yml\n"

	var out doc
	d := decodeOK(t, "config.yml", []byte(src), &out)

	cases := []struct{ path, want string }{
		{path: "version", want: "config.yml:1:1"},
		{path: "gitlab", want: "config.yml:2:1"},
		{path: "gitlab.url", want: "config.yml:3:3"},
		{path: "gitlab.limits.ci_max_includes", want: "config.yml:5:5"},
		{path: "variables.DEPLOY_HOST", want: "config.yml:7:3"},
		{path: "checks.skip[0]", want: "config.yml:10:7"},
		{path: "checks.skip[1]", want: "config.yml:11:7"},
		{path: "items[0].path", want: "config.yml:14:5"},
		{path: "checks.fail_on", want: ""},
		{path: "checks.skip[2]", want: ""},
		{path: "version.nested", want: ""},
		{path: "", want: ""},
	}

	for _, tc := range cases {
		if got := d.Pos(tc.path).String(); got != tc.want {
			t.Errorf("Pos(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestDecodePosSurvivesAnchorsAndTags(t *testing.T) {
	t.Parallel()

	const src = "gitlab: &instance\n" +
		"  url: https://gitlab.example.com\n" +
		"checks:\n" +
		"  fail_on: !!str warn\n"

	var out doc
	d := decodeOK(t, "config.yml", []byte(src), &out)

	if out.GitLab.URL != "https://gitlab.example.com" {
		t.Errorf("gitlab.url = %q, want the anchored value to be decoded", out.GitLab.URL)
	}
	if out.Checks.FailOn != "warn" {
		t.Errorf("checks.fail_on = %q, want %q", out.Checks.FailOn, "warn")
	}
	if got, want := d.Pos("gitlab.url").String(), "config.yml:2:3"; got != want {
		t.Errorf("Pos(\"gitlab.url\") = %q, want %q: the index descends through an anchor", got, want)
	}
	if got, want := d.Pos("checks.fail_on").String(), "config.yml:4:3"; got != want {
		t.Errorf("Pos(\"checks.fail_on\") = %q, want %q: the index descends through a tag", got, want)
	}
}

func TestDecodeSingleEntryMappingIsIndexed(t *testing.T) {
	t.Parallel()

	var out doc
	d := decodeOK(t, "config.yml", []byte("version: 1\n"), &out)

	if out.Version != 1 {
		t.Errorf("version = %d, want 1", out.Version)
	}
	if got, want := d.Pos("version").String(), "config.yml:1:1"; got != want {
		t.Errorf("Pos(\"version\") = %q, want %q", got, want)
	}
}

func TestDecodeUnknownKeyInASingleEntryMapping(t *testing.T) {
	t.Parallel()

	var out doc
	d := decodeOK(t, "config.yml", []byte("verison: 1\n"), &out) //nolint:misspell // a deliberate typo

	wantMsgs := []string{`unknown key "verison"`} //nolint:misspell // a deliberate typo
	if diff := cmp.Diff(wantMsgs, messagesOf(d.Unknown)); diff != "" {
		t.Errorf("Unknown messages (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"config.yml:1:1"}, positionsOf(d.Unknown)); diff != "" {
		t.Errorf("Unknown positions (-want +got):\n%s", diff)
	}
}

func TestDiagIsAValueWithAPublicShape(t *testing.T) {
	t.Parallel()

	d := yamlutil.Diag{Pos: yamlutil.Pos{File: "config.yml", Line: 2, Col: 3}, Msg: "unknown key \"nope\""}
	if got, want := d.Pos.String()+": "+d.Msg, `config.yml:2:3: unknown key "nope"`; got != want {
		t.Errorf("rendered diagnostic = %q, want %q", got, want)
	}
}
