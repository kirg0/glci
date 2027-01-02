//go:build windows

package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const createTempAttempts = 10000

// The descriptor is given at creation: a handle opened while the inherited ACL still applied would keep its access after a later SetSecurityInfo.
func createOwnerOnlyTemp(dir, pattern string) (*os.File, error) {
	sd, err := ownerOnlyDescriptor()
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	prefix, suffix, _ := strings.Cut(pattern, "*")
	for range createTempAttempts {
		name := filepath.Join(dir, prefix+strconv.FormatUint(uint64(rand.Uint32()), 10)+suffix)
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, &fs.PathError{Op: "createtemp", Path: name, Err: err}
		}
		h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if errors.Is(err, windows.ERROR_FILE_EXISTS) {
			continue
		}
		if err != nil {
			return nil, &fs.PathError{Op: "createtemp", Path: name, Err: err}
		}

		return os.NewFile(uintptr(h), name), nil
	}

	return nil, &fs.PathError{Op: "createtemp", Path: filepath.Join(dir, pattern), Err: fs.ErrExist}
}

func OwnerOnly(path string) (ok bool, detail string, err error) {
	if _, err := lstatRegular(path); err != nil {
		return false, "", err
	}
	owner, err := ownerSID()
	if err != nil {
		return false, "", fmt.Errorf("perms %s: %w", path, err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, "", fmt.Errorf("perms %s: %w", path, err)
	}
	detail, err = foreignAccess(sd, owner)
	if err != nil {
		return false, "", fmt.Errorf("perms %s: %w", path, err)
	}

	return detail == "", detail, nil
}

func foreignAccess(sd *windows.SECURITY_DESCRIPTOR, owner *windows.SID) (detail string, err error) {
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && dacl == nil {
		return "null DACL grants access to everyone", nil
	}
	if err != nil {
		return "", err
	}

	var others []string
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return "", err
		}
		var who string
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if sid.Equals(owner) {
				continue
			}
			who = describeSID(sid)
		default:
			who = fmt.Sprintf("ACE type 0x%02x", ace.Header.AceType)
		}
		if !slices.Contains(others, who) {
			others = append(others, who)
		}
	}
	if len(others) == 0 {
		return "", nil
	}

	return "access granted to " + strings.Join(others, ", "), nil
}

// The entry is inheritable for the socket inside: its own DACL, not that of the directory, decides who connects.
// The owner is named because an elevated process would leave the directory to the Administrators group
func makeOwnerOnlyDir(path string) error {
	sid, err := ownerSID()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;OICI;FA;;;" + sid.String() + ")")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}
	if err := windows.CreateDirectory(name, &sa); err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}

	return nil
}

func dirAccess(path string, _ fs.FileInfo) (wide string, err error) {
	me, err := ownerSID()
	if err != nil {
		return "", err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", err
	}
	if !owner.Equals(me) {
		return "", errForeignOwner
	}

	return foreignAccess(sd, me)
}

func RestrictToOwner(path string) error {
	if _, err := lstatRegular(path); err != nil {
		return err
	}
	sd, err := ownerOnlyDescriptor()
	if err != nil {
		return fmt.Errorf("restrict %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("restrict %s: %w", path, err)
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	if err != nil {
		return fmt.Errorf("restrict %s: %w", path, err)
	}

	return nil
}

func ownerSID() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("current user: %w", err)
	}

	return u.User.Sid, nil
}

func ownerOnlyDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	sid, err := ownerSID()
	if err != nil {
		return nil, err
	}

	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + sid.String() + ")")
}

func describeSID(sid *windows.SID) string {
	s := sid.String()
	account, domain, _, err := sid.LookupAccount("")
	if err != nil || account == "" {
		return s
	}
	if domain != "" {
		account = domain + `\` + account
	}

	return s + " (" + account + ")"
}
