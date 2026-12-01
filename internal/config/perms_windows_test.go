//go:build windows

package config_test

import (
	"os"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	sidEveryone = "S-1-1-0"
	sidUsers    = "S-1-5-32-545"
)

func mustSID(t *testing.T, s string) *windows.SID {
	t.Helper()

	sid, err := windows.StringToSid(s)
	if err != nil {
		t.Fatalf("StringToSid(%s): %v", s, err)
	}

	return sid
}

func currentUserSID(t *testing.T) *windows.SID {
	t.Helper()

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}

	return user.User.Sid
}

func addACE(t *testing.T, path string, sid *windows.SID, mode windows.ACCESS_MODE, mask windows.ACCESS_MASK) {
	t.Helper()

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("DACL: %v", err)
	}
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask,
		AccessMode:        mode,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}
	next, err := windows.ACLFromEntries(entries, old)
	if err != nil {
		t.Fatalf("ACLFromEntries: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, next, nil); err != nil {
		t.Fatalf("SetNamedSecurityInfo: %v", err)
	}
}

func widen(t *testing.T, path string) {
	t.Helper()

	addACE(t, path, mustSID(t, sidEveryone), windows.GRANT_ACCESS, windows.GENERIC_READ)
}

type aceView struct {
	aceType byte
	sid     string
}

func readDACL(t *testing.T, path string) (control windows.SECURITY_DESCRIPTOR_CONTROL, null bool, aces []aceView) {
	t.Helper()

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	control, _, err = sd.Control()
	if err != nil {
		t.Fatalf("Control: %v", err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("DACL: %v", err)
	}
	if acl == nil {
		return control, true, nil
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatalf("GetAce(%d): %v", i, err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		aces = append(aces, aceView{aceType: ace.Header.AceType, sid: sid.String()})
	}

	return control, false, aces
}

func wantSingleOwnerACE(t *testing.T, path string) {
	t.Helper()

	control, null, aces := readDACL(t, path)
	if null {
		t.Fatal("DACL is null")
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Errorf("control %#x lacks SE_DACL_PROTECTED", control)
	}
	want := []aceView{{aceType: windows.ACCESS_ALLOWED_ACE_TYPE, sid: currentUserSID(t).String()}}
	if len(aces) != len(want) || aces[0] != want[0] {
		t.Errorf("DACL = %+v, want %+v", aces, want)
	}
}

func TestOwnerOnlyDefaultInheritedACL(t *testing.T) {
	t.Parallel()

	path := testfs.TempDir(t) + `\secrets.enc`
	if err := writeBytes(path); err != nil {
		t.Fatal(err)
	}
	ok, detail, err := config.OwnerOnly(path)
	if err != nil {
		t.Fatalf("OwnerOnly: %v", err)
	}
	t.Logf("inherited ACL of a fresh file under TempDir: ok=%v detail=%q (machine dependent)", ok, detail)
}

func TestOwnerOnlyForeignAllowACE(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		sid  string
	}{
		{"Everyone", sidEveryone},
		{"BUILTIN Users", sidUsers},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := testfs.TempDir(t) + `\secrets.enc`
			if err := config.WriteOwnerOnly(path, []byte("zzz")); err != nil {
				t.Fatal(err)
			}
			ownerOnlyOK(t, path)

			addACE(t, path, mustSID(t, tc.sid), windows.GRANT_ACCESS, windows.GENERIC_READ)

			ok, detail, err := config.OwnerOnly(path)
			if err != nil {
				t.Fatalf("OwnerOnly: %v", err)
			}
			if ok {
				t.Fatal("ok = true with a foreign allow ACE")
			}
			if !strings.Contains(detail, tc.sid) && !strings.Contains(strings.ToLower(detail), strings.ToLower(tc.name[strings.LastIndex(tc.name, " ")+1:])) {
				t.Errorf("detail %q names neither %s nor its account name", detail, tc.sid)
			}

			if err := config.RestrictToOwner(path); err != nil {
				t.Fatalf("RestrictToOwner: %v", err)
			}
			ownerOnlyOK(t, path)
			wantSingleOwnerACE(t, path)
		})
	}
}

func TestWriteOwnerOnlyDACLShape(t *testing.T) {
	t.Parallel()

	path := testfs.TempDir(t) + `\secrets.enc`
	if err := config.WriteOwnerOnly(path, []byte("zzz")); err != nil {
		t.Fatal(err)
	}
	wantSingleOwnerACE(t, path)
}

func TestRestrictToOwnerDACLShape(t *testing.T) {
	t.Parallel()

	path := testfs.TempDir(t) + `\secrets.enc`
	if err := writeBytes(path); err != nil {
		t.Fatal(err)
	}
	if err := config.RestrictToOwner(path); err != nil {
		t.Fatal(err)
	}
	wantSingleOwnerACE(t, path)
}

func TestOwnerOnlyNullDACL(t *testing.T) {
	t.Parallel()

	path := testfs.TempDir(t) + `\secrets.enc`
	if err := config.WriteOwnerOnly(path, []byte("zzz")); err != nil {
		t.Fatal(err)
	}
	err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("setting null DACL: %v", err)
	}
	if _, null, _ := readDACL(t, path); !null {
		t.Fatal("precondition: DACL is not null")
	}

	ok, detail, err := config.OwnerOnly(path)
	if err != nil {
		t.Fatalf("OwnerOnly: %v", err)
	}
	if ok {
		t.Error("ok = true for a null DACL")
	}
	if detail == "" {
		t.Error("detail is empty for a null DACL")
	}

	if err := config.RestrictToOwner(path); err != nil {
		t.Fatalf("RestrictToOwner: %v", err)
	}
	ownerOnlyOK(t, path)
}

func TestOwnerOnlyIgnoresDenyACE(t *testing.T) {
	t.Parallel()

	path := testfs.TempDir(t) + `\secrets.enc`
	if err := config.WriteOwnerOnly(path, []byte("zzz")); err != nil {
		t.Fatal(err)
	}
	addACE(t, path, mustSID(t, sidEveryone), windows.DENY_ACCESS, windows.FILE_READ_DATA)

	if _, _, aces := readDACL(t, path); len(aces) != 2 || aces[0].aceType != windows.ACCESS_DENIED_ACE_TYPE {
		t.Fatalf("precondition: DACL = %+v, want a deny ACE first and the owner allow ACE", aces)
	}
	ownerOnlyOK(t, path)
}

func TestOwnerOnlyEmptyProtectedDACL(t *testing.T) {
	t.Parallel()

	path := testfs.TempDir(t) + `\secrets.enc`
	if err := config.WriteOwnerOnly(path, []byte("zzz")); err != nil {
		t.Fatal(err)
	}
	header := []byte{2, 0, 8, 0, 0, 0, 0, 0}
	empty := (*windows.ACL)(unsafe.Pointer(&header[0]))
	err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, empty, nil)
	if err != nil {
		t.Fatalf("setting empty DACL: %v", err)
	}
	control, null, aces := readDACL(t, path)
	if null || len(aces) != 0 || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("precondition: null=%v aces=%+v control=%#x; want empty protected DACL", null, aces, control)
	}

	ok, detail, err := config.OwnerOnly(path)
	if err != nil {
		t.Fatalf("OwnerOnly: %v", err)
	}
	if !ok || detail != "" {
		t.Errorf("OwnerOnly = %v, %q; want true, empty detail", ok, detail)
	}

	if err := config.RestrictToOwner(path); err != nil {
		t.Fatalf("RestrictToOwner: %v", err)
	}
	wantSingleOwnerACE(t, path)
}

func writeBytes(path string) error {
	return os.WriteFile(path, []byte("zzz"), 0o600)
}
