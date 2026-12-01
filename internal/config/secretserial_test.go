//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows

package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func serialRoot(t *testing.T) string {
	t.Helper()

	root := testfs.TempDir(t)
	if err := os.MkdirAll(filepath.Join(root, ".glci"), 0o755); err != nil {
		t.Fatal(err)
	}

	return root
}

func TestSecretsSerialPath(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	want := filepath.Join(root, ".glci", "secrets.serial")
	if got := config.SecretsSerialPath(root); got != want {
		t.Errorf("SecretsSerialPath = %q, want %q", got, want)
	}
	if config.SecretsSerialFileName != "secrets.serial" {
		t.Errorf("SecretsSerialFileName = %q, want secrets.serial", config.SecretsSerialFileName)
	}
}

func TestSecretsSerialRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		serial uint64
		bytes  string
	}{
		{0, "0\n"},
		{1, "1\n"},
		{42, "42\n"},
		{18446744073709551615, "18446744073709551615\n"},
	}
	for _, tc := range tests {
		t.Run(strings.TrimSpace(tc.bytes), func(t *testing.T) {
			t.Parallel()

			root := serialRoot(t)
			if err := config.WriteSecretsSerial(root, tc.serial); err != nil {
				t.Fatalf("WriteSecretsSerial = %v", err)
			}
			raw, err := os.ReadFile(config.SecretsSerialPath(root))
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tc.bytes {
				t.Errorf("file = %q, want %q", raw, tc.bytes)
			}
			got, err := config.ReadSecretsSerial(root)
			if err != nil || got != tc.serial {
				t.Errorf("ReadSecretsSerial = %d, %v, want %d, nil", got, err, tc.serial)
			}
		})
	}
}

func TestReadSecretsSerialWithoutAFileIsZero(t *testing.T) {
	t.Parallel()

	for name, root := range map[string]string{"no .glci directory": testfs.TempDir(t), "empty .glci directory": serialRoot(t)} {
		got, err := config.ReadSecretsSerial(root)
		if err != nil || got != 0 {
			t.Errorf("%s: ReadSecretsSerial = %d, %v, want 0, nil", name, got, err)
		}
	}
}

func TestReadSecretsSerialRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		body string
	}{
		{"empty file", "a zero-length mark is damage, not serial 0", ""},
		{"newline only", "no digits", "\n"},
		{"text", "not a decimal", "zzz\n"},
		{"no final newline", "the format is a decimal and a newline", "12"},
		{"two newlines", "one line only", "12\n\n"},
		{"carriage return", "CRLF is not the format", "12\r\n"},
		{"leading space", "no padding", " 12\n"},
		{"trailing space", "no padding", "12 \n"},
		{"minus", "unsigned", "-1\n"},
		{"plus", "ParseUint takes no sign", "+5\n"},
		{"hexadecimal", "decimal only", "0x10\n"},
		{"overflow of uint64", "one past the maximum", "18446744073709551616\n"},
		{"33 bytes that would parse", "only 32 bytes are read, so the line is cut and has no newline", strings.Repeat("0", 31) + "1\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := serialRoot(t)
			path := config.SecretsSerialPath(root)
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := config.ReadSecretsSerial(root)

			if !errors.Is(err, config.ErrSecretsSerial) {
				t.Fatalf("why: %s\nReadSecretsSerial error = %v, want one wrapping ErrSecretsSerial", tc.why, err)
			}
			for _, want := range []string{path, "delete it"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("why: %s\nerror %q does not hold %q", tc.why, err, want)
				}
			}
		})
	}
}

func TestReadSecretsSerialAcceptsTheLongestLine(t *testing.T) {
	t.Parallel()

	root := serialRoot(t)
	if err := os.WriteFile(config.SecretsSerialPath(root), []byte(strings.Repeat("0", 30)+"1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := config.ReadSecretsSerial(root)

	if err != nil || got != 1 {
		t.Errorf("ReadSecretsSerial of 32 bytes = %d, %v, want 1, nil: the control of the 33-byte refusal", got, err)
	}
}

func TestReadSecretsSerialRefusesADirectory(t *testing.T) {
	t.Parallel()

	root := serialRoot(t)
	if err := os.Mkdir(config.SecretsSerialPath(root), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := config.ReadSecretsSerial(root)

	if !errors.Is(err, config.ErrSecretsSerial) {
		t.Errorf("ReadSecretsSerial error = %v, want one wrapping ErrSecretsSerial", err)
	}
}

func TestWriteSecretsSerialIsOwnerOnlyAndReplacesAWideFile(t *testing.T) {
	t.Parallel()

	root := serialRoot(t)
	path := config.SecretsSerialPath(root)
	if err := os.WriteFile(path, []byte("1\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	if err := config.WriteSecretsSerial(root, 7); err != nil {
		t.Fatalf("WriteSecretsSerial = %v", err)
	}

	ownerOnlyOK(t, path)
	if got, err := config.ReadSecretsSerial(root); err != nil || got != 7 {
		t.Errorf("ReadSecretsSerial = %d, %v, want 7, nil", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if diff := cmp.Diff([]string{"secrets.serial"}, names); diff != "" {
		t.Errorf("entries of .glci after the write (-want +got):\n%s", diff)
	}
}

func TestWriteSecretsSerialInAMissingDirectoryWritesNothing(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)

	if err := config.WriteSecretsSerial(root, 1); err == nil {
		t.Error("WriteSecretsSerial = nil, want an error: .glci is not there")
	}
	if _, err := os.Lstat(filepath.Join(root, ".glci")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Lstat(.glci) error = %v, want it absent", err)
	}
}
