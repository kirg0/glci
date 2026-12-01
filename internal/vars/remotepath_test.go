package vars_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/vars"
)

func TestRemoteProjectPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		remote string
		want   string
	}{
		{"git@example.invalid:group/project.git", "group/project"},
		{"git@example.invalid:group/sub/project.git", "group/sub/project"},
		{"ssh://git@example.invalid:2222/group/project.git", "group/project"},
		{"https://example.invalid/group/project.git", "group/project"},
		{"https://example.invalid/group/project", "group/project"},
		{"https://example.invalid/group/project/", "group/project"},
		{"https://user:tok@example.invalid/g/p.git", "g/p"},
		{"https://oauth2:tok@example.invalid:8443/a/b/c.git", "a/b/c"},
		{"https://example.invalid/project.git", ""},
		{"https://user:tok@example.invalid/project.git", ""},
		{"git@example.invalid:project.git", ""},
		{"user:tok@example.invalid:g/p.git", "g/p"},
		{"git@[::1]:g/p.git", "g/p"},
		{"/srv/git/group/project.git", ""},
		{`C:\repos\group\project.git`, ""},
		{"C:/repos/group/project.git", ""},
		{"file:///srv/git/group/project.git", ""},
		{"", ""},
	}
	for _, tc := range tests {
		if got := vars.RemoteProjectPath(tc.remote); got != tc.want {
			t.Errorf("RemoteProjectPath(%q) = %q, want %q", tc.remote, got, tc.want)
		}
	}
}

func TestRemoteProjectPathNeverCarriesACredential(t *testing.T) {
	t.Parallel()

	const token = "zzz-tok"
	tests := []struct {
		remote string
		want   string
		why    string
	}{
		{"https://zzz-user:" + token + "@example.invalid/g/p.git", "g/p", "control: userinfo of an https remote is dropped"},
		{"zzz-user:" + token + "@example.invalid:g/p.git", "g/p", "control: userinfo of an scp remote is dropped"},
		{"https://example.invalid/oauth2:" + token + "@example.invalid/g/p.git", "", "token written into the path of an https remote"},
		{"https://example.invalid/g/p@" + token + ".git", "", "at sign in the last segment"},
		{"example.invalid:g/p:" + token + ".git", "", "colon in the path of an scp remote"},
		{"example.invalid:g/p@" + token + ".git", "", "at sign in the path of an scp remote"},
		{"ssh://git@example.invalid/g/sub:" + token + "/p.git", "", "colon in a middle segment"},
	}
	for _, tc := range tests {
		got := vars.RemoteProjectPath(tc.remote)
		if got != tc.want {
			t.Errorf("RemoteProjectPath(%q) = %q, want %q (%s)", tc.remote, got, tc.want, tc.why)
		}
		if strings.Contains(got, token) {
			t.Errorf("RemoteProjectPath(%q) = %q holds the token", tc.remote, got)
		}
	}
}

func TestRemoteHost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		remote string
		want   string
	}{
		{"https", "https://example.invalid/g/p.git", "example.invalid"},
		{"https with a port", "https://example.invalid:8443/g/p.git", "example.invalid"},
		{"https with userinfo", "https://user:tok@example.invalid/g/p.git", "example.invalid"},
		{"https with userinfo and a port", "https://oauth2:tok@example.invalid:8443/a/b/c.git", "example.invalid"},
		{"ssh URL with a port", "ssh://git@example.invalid:2222/g/p.git", "example.invalid"},
		{"scp form", "git@example.invalid:g/p.git", "example.invalid"},
		{"scp form with a password", "user:tok@example.invalid:g/p.git", "example.invalid"},
		{"scp form without a project", "git@example.invalid:p.git", "example.invalid"},
		{"scp form keeps the case", "git@Example.Invalid:g/p.git", "Example.Invalid"},
		{"scp IPv6 in brackets", "git@[::1]:g/p.git", "::1"},
		{"ssh URL IPv6 in brackets with a port", "ssh://git@[2001:db8::1]:2222/g/p.git", "2001:db8::1"},
		{"https IPv6 in brackets", "https://[::1]:8443/g/p.git", "::1"},
		{"scp host missing", "git@:g/p.git", ""},
		{"scp IPv6 bracket never closed", "git@[::1:g/p.git", ""},
		{"absolute path", "/srv/git/g/p.git", ""},
		{"Windows path with a backslash", `C:\repos\g\p.git`, ""},
		{"Windows path with a slash", "C:/repos/g/p.git", ""},
		{"file URL has no host", "file:///srv/git/g/p.git", ""},
		{"URL that does not parse", "https://%zz/g/p.git", ""},
		{"bare scheme", "://", ""},
		{"empty", "", ""},
		{"garbage", "not a remote", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := vars.RemoteHost(tc.remote); got != tc.want {
				t.Errorf("RemoteHost(%q) = %q, want %q", tc.remote, got, tc.want)
			}
		})
	}
}

func TestRemoteHostNeverCarriesACredential(t *testing.T) {
	t.Parallel()

	for _, remote := range []string{
		"https://oauth2:zzz-secret@example.invalid/g/p.git",
		"user:zzz-secret@example.invalid:g/p.git",
		"ssh://git:zzz-secret@example.invalid:22/g/p.git",
	} {
		if got := vars.RemoteHost(remote); strings.Contains(got, "zzz-secret") || got != "example.invalid" {
			t.Errorf("RemoteHost(%q) = %q, want the bare host", remote, got)
		}
	}
}
