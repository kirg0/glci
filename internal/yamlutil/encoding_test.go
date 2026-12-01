package yamlutil_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/yamlutil"
)

func TestEncodingNotes(t *testing.T) {
	t.Parallel()

	const file = "ci.yml"
	bom := []byte{0xEF, 0xBB, 0xBF}
	withBOM := func(s string) []byte { return append(append([]byte{}, bom...), s...) }
	bomNote := errs.New("cfg.bom", errs.At(file, 1, 1),
		"the file starts with a UTF-8 byte order mark; it was removed before parsing")
	crlfNote := func(line, col int, lines string) errs.Error {
		return errs.New("cfg.crlf", errs.At(file, line, col),
			lines+" with CRLF; the line endings were read as LF")
	}

	tests := []struct {
		name string
		src  []byte
		want []errs.Error
	}{
		{name: "empty", src: []byte{}},
		{name: "lf only", src: []byte("a: 1\nb: 2\n")},
		{name: "lf without a final newline", src: []byte("a: 1\nb: 2")},
		{name: "bom alone", src: bom, want: []errs.Error{bomNote}},
		{name: "bom", src: withBOM("a: 1\n"), want: []errs.Error{bomNote}},
		{
			name: "bom in the middle is content",
			src:  []byte("a: \xEF\xBB\xBFx\n"),
		},
		{
			name: "two boms are one note",
			src:  withBOM("\xEF\xBB\xBFa: 1\n"),
			want: []errs.Error{bomNote},
		},
		{
			name: "bom and crlf, the column does not count the bom",
			src:  withBOM("a: 1\r\nb: 2\r\n"),
			want: []errs.Error{bomNote, crlfNote(1, 5, "2 lines end")},
		},
		{name: "one crlf", src: []byte("a: 1\r\n"), want: []errs.Error{crlfNote(1, 5, "1 line ends")}},
		{name: "a lone carriage return is not crlf", src: []byte("a: 1\rb: 2\n")},
		{name: "a carriage return at the end of the file is not crlf", src: []byte("a: 1\nb: 2\r")},
		{
			name: "crlf on the last line only",
			src:  []byte("a: 1\nb: 2\r\n"),
			want: []errs.Error{crlfNote(2, 5, "1 line ends")},
		},
		{
			name: "crlf before a last line without a newline",
			src:  []byte("a: 1\r\nb: 2"),
			want: []errs.Error{crlfNote(1, 5, "1 line ends")},
		},
		{
			name: "mixed endings point at the first crlf and count them all",
			src:  []byte("a: 1\nbb: 22\r\nc: 3\n\nd: 4\r\ne: 5\r\n"),
			want: []errs.Error{crlfNote(2, 7, "3 lines end")},
		},
		{
			name: "an empty line ending in crlf",
			src:  []byte("a: 1\n\r\nb: 2\n"),
			want: []errs.Error{crlfNote(2, 1, "1 line ends")},
		},
		{
			name: "the column counts characters, not bytes",
			src:  []byte("k: βήτα\r\n"),
			want: []errs.Error{crlfNote(1, 8, "1 line ends")},
		},
		{
			name: "a carriage return before crlf is part of the line",
			src:  []byte("a\r\r\n"),
			want: []errs.Error{crlfNote(1, 3, "1 line ends")},
		},
	}

	ignoreHint := cmpopts.IgnoreFields(errs.Error{}, "Hint")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := append([]byte{}, tc.src...)
			got := yamlutil.EncodingNotes(file, src)
			if diff := cmp.Diff(tc.want, got.Errs, ignoreHint, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("EncodingNotes(%q) (-want +got):\n%s", tc.src, diff)
			}
			for _, n := range got.Errs {
				if n.Hint == "" {
					t.Errorf("%s at %s carries no hint; a note says how to make it go away", n.Code, n.Pos)
				}
			}
			if string(src) != string(tc.src) {
				t.Errorf("EncodingNotes changed its input: %q, want %q", src, tc.src)
			}
		})
	}
}
