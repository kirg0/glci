package parser_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/testfs"
)

func TestReadFileLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		content  []byte
		limit    int64
		missing  bool
		tooLarge bool
		failure  bool
		reason   string
	}{
		{name: "empty file", content: []byte{}, limit: 4},
		{name: "below the limit", content: []byte("abc"), limit: 4},
		{name: "exactly the limit", content: []byte("abcd"), limit: 4},
		{name: "one byte over", content: []byte("abcde"), limit: 4, tooLarge: true, failure: true, reason: "file is larger than 4 bytes"},
		{name: "far over", content: bytes.Repeat([]byte{0xff}, 1000), limit: 4, tooLarge: true, failure: true, reason: "file is larger than 4 bytes"},
		{name: "binary content at the limit", content: []byte{0, '\r', '\n', 0xff}, limit: 4},
		{name: "a limit of zero and an empty file", content: []byte{}, limit: 0},
		{name: "a limit of zero and one byte", content: []byte{'x'}, limit: 0, tooLarge: true, failure: true, reason: "file is larger than 0 bytes"},
		{name: "no such file", limit: 4, missing: true, failure: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "in.bin")
			if !tc.missing {
				if err := os.WriteFile(path, tc.content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := parser.ReadFileLimit(path, tc.limit)

			if !tc.failure {
				if err != nil {
					t.Fatalf("ReadFileLimit: %v", err)
				}
				if !bytes.Equal(got, tc.content) {
					t.Errorf("content = %x, want %x", got, tc.content)
				}

				return
			}
			if err == nil {
				t.Fatalf("ReadFileLimit succeeded with %d bytes", len(got))
			}
			if got != nil {
				t.Errorf("content = %x on a failure, want none", got)
			}
			var read *parser.ReadError
			if !errors.As(err, &read) {
				t.Fatalf("error = %T %v, want a *parser.ReadError", err, err)
			}
			if read.Path != path {
				t.Errorf("ReadError.Path = %q, want %q", read.Path, path)
			}
			if errors.Is(err, parser.ErrTooLarge) != tc.tooLarge {
				t.Errorf("errors.Is(err, ErrTooLarge) = %v, want %v", !tc.tooLarge, tc.tooLarge)
			}
			if tc.reason != "" && read.Reason != tc.reason {
				t.Errorf("Reason = %q, want %q", read.Reason, tc.reason)
			}
			if tc.missing && read.Reason == "" {
				t.Error("Reason of a missing file is empty")
			}
		})
	}
}
