//go:build windows

package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/kirg0/glci/internal/config"
)

func TestMakeOwnerOnlyDirCreatesAnInheritableOwnerEntry(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(socketDir(t), "parent", "glci")
	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	wantSingleOwnerACE(t, dir)
	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		t.Errorf("the directory it made is refused the second time: %v", err)
	}

	sock, file := filepath.Join(dir, "s"), filepath.Join(dir, "f")
	listenAt(t, sock)
	if err := writeBytes(file); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sock, file} {
		_, null, aces := readDACL(t, path)
		want := aceView{aceType: windows.ACCESS_ALLOWED_ACE_TYPE, sid: currentUserSID(t).String()}
		if null || len(aces) != 1 || aces[0] != want {
			t.Errorf("why: ADR-0478 D5, the DACL of the socket itself decides who connects\n%s: DACL = %+v, want %+v", filepath.Base(path), aces, want)
		}
	}
}

func TestMakeOwnerOnlyDirRefuses(t *testing.T) {
	t.Parallel()

	for name, sid := range map[string]string{"everyone": sidEveryone, "users": sidUsers} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(socketDir(t), "glci")
			if err := config.MakeOwnerOnlyDir(dir); err != nil {
				t.Fatal(err)
			}
			addACE(t, dir, mustSID(t, sid), windows.GRANT_ACCESS, windows.GENERIC_READ)
			_, _, before := readDACL(t, dir)
			err := config.MakeOwnerOnlyDir(dir)
			if err == nil || !strings.Contains(err.Error(), "is open to other users") || !strings.Contains(err.Error(), dir) {
				t.Errorf("error = %v, want a refusal that names the directory", err)
			}
			if _, _, after := readDACL(t, dir); len(after) != len(before) {
				t.Errorf("why: SPEC §6.7, the rights are not repaired\nDACL = %+v, was %+v", after, before)
			}
		})
	}

	t.Run("a link to a good directory", func(t *testing.T) {
		t.Parallel()

		base := socketDir(t)
		target, link := filepath.Join(base, "real"), filepath.Join(base, "glci")
		if err := config.MakeOwnerOnlyDir(target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("os.Symlink: %v", err)
		}
		if err := config.MakeOwnerOnlyDir(link); err == nil || !strings.Contains(err.Error(), "it is a file or a link, not a directory") {
			t.Errorf("error = %v, want a refusal of the link", err)
		}
	})

	t.Run("a file", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(socketDir(t), "glci")
		if err := writeBytes(path); err != nil {
			t.Fatal(err)
		}
		if err := config.MakeOwnerOnlyDir(path); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Errorf("error = %v, want a refusal of the file", err)
		}
	})
}
