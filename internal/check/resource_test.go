package check_test

import (
	"testing"

	"github.com/kirg0/glci/internal/check"
)

func TestResourceKeyClassTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key     check.ResourceKey
		class   string
		network bool
		host    string
	}{
		{key: "runtime:ping", class: "runtime", network: false, host: ""},
		{key: "url:https://example.com/ci.yml", class: "url", network: true, host: "example.com"},
		{key: "gitlab:group/proj@main:/ci/test.yml", class: "gitlab", network: true, host: "gitlab"},
		{key: "image:golang:1.26@linux/amd64", class: "image", network: true, host: "docker.io"},
		{key: "registry:registry.gitlab.com", class: "registry", network: true, host: "registry.gitlab.com"},
		{key: "git:merge-base:HEAD..origin/main", class: "git", network: false, host: ""},
		{key: "fs:writable:/work/project/.glci/cache", class: "fs", network: false, host: ""},
		{key: `fs:writable:C:\work\project\.glci\cache`, class: "fs", network: false, host: ""},

		{key: "image:registry.example.com:5000/a/b:1", class: "image", network: true, host: "registry.example.com:5000"},
		{key: "image:localhost/x", class: "image", network: true, host: "localhost"},
		{key: "image:library/alpine:3.20", class: "image", network: true, host: "docker.io"},
		{key: "image:alpine", class: "image", network: true, host: "docker.io"},

		{key: "url:https://Example.COM:8443/ci.yml", class: "url", network: true, host: "example.com:8443"},
		{key: "registry:Registry.GitLab.com", class: "registry", network: true, host: "registry.gitlab.com"},

		{key: "ftp:files.example.com/ci.yml", class: "ftp", network: true, host: "class:ftp"},
	}

	for _, tc := range tests {
		t.Run(string(tc.key), func(t *testing.T) {
			t.Parallel()

			if got := tc.key.Class(); got != tc.class {
				t.Errorf("ResourceKey(%q).Class() = %q, want %q", tc.key, got, tc.class)
			}
			if got := tc.key.Network(); got != tc.network {
				t.Errorf("ResourceKey(%q).Network() = %t, want %t", tc.key, got, tc.network)
			}
			if got := tc.key.Host(); got != tc.host {
				t.Errorf("ResourceKey(%q).Host() = %q, want %q", tc.key, got, tc.host)
			}
		})
	}
}

func TestResourceKeyMalformed(t *testing.T) {
	t.Parallel()

	for _, key := range malformedKeys {
		t.Run(string(key), func(t *testing.T) {
			t.Parallel()

			if got := key.Class(); got != "" {
				t.Errorf("ResourceKey(%q).Class() = %q, want \"\" for a malformed key", key, got)
			}
			if !key.Network() {
				t.Errorf("ResourceKey(%q).Network() = false, want true: a key of no known class is network", key)
			}
		})
	}
}

var malformedKeys = []check.ResourceKey{"", "nocolon", ":x", "url:"}
