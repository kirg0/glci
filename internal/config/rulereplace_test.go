package config_test

import (
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

const (
	replaceOther = "https://zzz.example/other.yml"
	replaceGlob  = "https://zzz.example/ci/*"
)

func replaceItem(nl, indent, match string) string {
	return indent + `- match: "` + match + `"` + nl + indent + `  strategy: "skip"` + nl
}

func TestRuleWriterReplaceDropsEveryRuleOfTheSameMatchAndKeepsTheRestByteForByte(t *testing.T) {
	t.Parallel()

	dup := func(nl, indent string) string { return replaceItem(nl, indent, ruleMatch) }
	tests := []struct {
		name   string
		before string
		want   string
		why    string
	}{
		{
			name:   "one duplicate between comments",
			before: "includes:\n  # lead\n" + dup("\n", "  ") + "  # between\n" + replaceItem("\n", "  ", replaceOther) + "# tail\n",
			want:   "includes:\n" + ruleItem("\n", "  ") + "  # lead\n  # between\n" + replaceItem("\n", "  ", replaceOther) + "# tail\n",
			why:    "ADR-0356 D3: the rule goes first, the duplicate goes, comments around it are not part of its item",
		},
		{
			name: "several duplicates around a glob and another rule",
			before: "includes:\n" + dup("\n", "  ") + replaceItem("\n", "  ", replaceGlob) + dup("\n", "  ") +
				replaceItem("\n", "  ", replaceOther) + dup("\n", "  ") + "version: 1\n",
			want: "includes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", replaceGlob) + replaceItem("\n", "  ", replaceOther) + "version: 1\n",
			why:  "ADR-0356 D3: every rule with the identical match goes, a glob that also matches stays",
		},
		{
			name:   "CRLF file",
			before: "version: 1\r\nincludes:\r\n" + dup("\r\n", "  ") + replaceItem("\r\n", "  ", replaceOther),
			want:   "version: 1\r\nincludes:\r\n" + ruleItem("\r\n", "  ") + replaceItem("\r\n", "  ", replaceOther),
			why:    "D6: the file's own line ending in every byte that is written",
		},
		{
			name:   "BOM before the key",
			before: "\xEF\xBB\xBFincludes:\n" + dup("\n", "  ") + replaceItem("\n", "  ", replaceOther),
			want:   "\xEF\xBB\xBFincludes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", replaceOther),
			why:    "D6: a BOM on the key line stays",
		},
		{
			name:   "items flush with the key",
			before: "includes:\n" + replaceItem("\n", "", replaceOther) + dup("\n", "") + "version: 1\n",
			want:   "includes:\n" + ruleItem("\n", "") + replaceItem("\n", "", replaceOther) + "version: 1\n",
			why:    "D6: an item without an indent is a valid block list element",
		},
		{
			name:   "the only item",
			before: "includes:\n" + dup("\n", "  ") + "version: 1\n",
			want:   "includes:\n" + ruleItem("\n", "  ") + "version: 1\n",
			why:    "ADR-0356 D3: a key left without items takes the new rule",
		},
		{
			name:   "the last item of a file without a final newline",
			before: "includes:\n  - match: \"" + ruleMatch + "\"\n    strategy: \"skip\"",
			want:   "includes:\n" + ruleItem("\n", "  "),
			why:    "ADR-0356 D3: the span of the last item ends at the end of the file",
		},
		{
			name: "an item with a trailing comment and more fields",
			before: "includes:\n  - match: \"" + ruleMatch + "\"   # note\n    strategy: \"skip\"\n    reason: \"zzz\"\n" +
				replaceItem("\n", "  ", replaceOther),
			want: "includes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", replaceOther),
			why:  "ADR-0356 D3: an item goes whole, its own comment with it",
		},
		{
			name:   "duplicates written plain and single-quoted",
			before: "includes:\n  - match: " + ruleMatch + "\n    strategy: skip\n  - match: '" + ruleMatch + "'\n    strategy: skip\n" + replaceItem("\n", "  ", replaceOther),
			want:   "includes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", replaceOther),
			why:    "ADR-0356 D3: the match is compared by its value, not by its quoting",
		},
		{
			name:   "a duplicate written as a flow mapping",
			before: "includes:\n  - {match: \"" + ruleMatch + "\", strategy: skip}\n" + replaceItem("\n", "  ", replaceOther),
			want:   "includes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", replaceOther),
			why:    "ADR-0356 D3: an item is a dash at the item indent, whatever its body",
		},
		{
			name:   "matches that differ by a slash or by case",
			before: "includes:\n" + replaceItem("\n", "  ", ruleMatch+"/") + replaceItem("\n", "  ", "HTTPS://zzz.example/ci/a.yml"),
			want:   "includes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", ruleMatch+"/") + replaceItem("\n", "  ", "HTTPS://zzz.example/ci/a.yml"),
			why:    "ADR-0356 D3: only an identical string is a duplicate",
		},
		{
			name:   "no duplicate at all",
			before: "# head\nincludes:\n" + replaceItem("\n", "  ", replaceOther),
			want:   "# head\nincludes:\n" + ruleItem("\n", "  ") + replaceItem("\n", "  ", replaceOther),
			why:    "ADR-0356 D3: without a duplicate Replace is Insert",
		},
		{
			name:   "no includes key",
			before: "version: 1\n",
			want:   "version: 1\nincludes:\n" + ruleItem("\n", "  "),
			why:    "ADR-0356 D3: without the key the block goes to the end",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, tt.before)

			next, err := ruleWriter(root).Replace(seen, localRule())

			if err != nil {
				t.Fatalf("Replace: %v\nwhy: %s", err, tt.why)
			}
			got := readConfig(t, root)
			if got != tt.want {
				t.Errorf("config.yml = %q\nwant         %q\nwhy: %s", got, tt.want, tt.why)
			}
			if strings.Count(got, `"`+ruleMatch+`"`)+strings.Count(got, ruleMatch+"\n") != 1 {
				t.Errorf("config.yml names the match more than once: %q", got)
			}
			if want := config.SnapshotOf(true, []byte(tt.want)); next != want {
				t.Errorf("returned snapshot = %+v, want the snapshot of the bytes written %+v", next, want)
			}
		})
	}
}

func TestRuleWriterReplaceRefusesWhatItCannotRewriteAsText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		before string
		reason string
		why    string
	}{
		{
			name:   "a flow list holding the duplicate",
			before: "includes: [{match: \"" + ruleMatch + "\", strategy: skip}]\n",
			reason: "is not a block list the rule can be inserted into as text",
			why:    "D6: a flow form is refused, not rewritten",
		},
		{
			name:   "an empty flow list",
			before: "includes: []\n",
			reason: "is not a block list the rule can be inserted into as text",
			why:    "D6: a flow form is refused, not rewritten",
		},
		{
			name:   "a file that does not load",
			before: "includes: [\n",
			reason: "does not load",
			why:    "D6: a file that fails the validator is not written into",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, tt.before)

			next, err := ruleWriter(root).Replace(seen, localRule())

			if err == nil {
				t.Fatalf("Replace = nil, want a refusal\nwhy: %s", tt.why)
			}
			if !strings.Contains(err.Error(), tt.reason) {
				t.Errorf("error = %q, want it to contain %q\nwhy: %s", err, tt.reason, tt.why)
			}
			if got := readConfig(t, root); got != tt.before {
				t.Errorf("config.yml = %q after a refusal, want it untouched %q", got, tt.before)
			}
			if next != seen {
				t.Errorf("snapshot after a refusal = %+v, want the one given %+v", next, seen)
			}
		})
	}
}

func TestRuleWriterReplaceRefusesAConfigThatChangedSinceItWasRead(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	read := "includes:\n" + replaceItem("\n", "  ", ruleMatch)
	seen := writeConfig(t, root, read)
	edited := read + "# edited\n"
	if err := os.WriteFile(config.ConfigPath(root), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	next, err := ruleWriter(root).Replace(seen, localRule())

	if err == nil || !strings.Contains(err.Error(), "changed on disk since this run read it") {
		t.Fatalf("Replace error = %v, want the changed-on-disk refusal", err)
	}
	if got := readConfig(t, root); got != edited {
		t.Errorf("config.yml = %q, want it untouched %q", got, edited)
	}
	if next != seen {
		t.Errorf("snapshot after a refusal = %+v, want the one given %+v", next, seen)
	}
}

func TestRuleWriterReplaceIsRepeatable(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	seen := writeConfig(t, root, "includes:\n"+replaceItem("\n", "  ", ruleMatch)+replaceItem("\n", "  ", replaceOther))
	w := ruleWriter(root)

	first, err := w.Replace(seen, localRule())
	if err != nil {
		t.Fatalf("first Replace: %v", err)
	}
	afterFirst := readConfig(t, root)
	if _, err := w.Replace(first, localRule()); err != nil {
		t.Fatalf("second Replace: %v", err)
	}

	if diff := cmp.Diff(afterFirst, readConfig(t, root)); diff != "" {
		t.Errorf("a second Replace of the same rule changed the file (-first +second):\n%s", diff)
	}
}
