package check_test

import (
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestImageKey(t *testing.T) {
	t.Parallel()

	digest := "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name     string
		image    string
		platform string
		key      check.ResourceKey
		host     string
		why      string
	}{
		{"no platform", "alpine:3", "", "image:alpine:3", "docker.io", "empty platform adds no suffix"},
		{"platform", "alpine:3", "linux/amd64", "image:alpine:3@linux/amd64", "docker.io", "platform is appended after @"},
		{"variant", "alpine:3", "linux/arm/v7", "image:alpine:3@linux/arm/v7", "docker.io", "variant stays in the suffix"},
		{"platform is not normalised", "alpine:3", "Linux/AMD64", "image:alpine:3@Linux/AMD64", "docker.io", "the platform is taken verbatim"},
		{"digest no platform", "alpine@" + digest, "", check.ResourceKey("image:alpine@" + digest), "docker.io", "digest name without platform"},
		{"digest with platform", "alpine@" + digest, "linux/amd64", check.ResourceKey("image:alpine@" + digest + "@linux/amd64"), "docker.io", "the second @ must not hide the host"},
		{"registry port no platform", "registry.example.com:5000/x", "", "image:registry.example.com:5000/x", "registry.example.com:5000", "port belongs to the host"},
		{"registry port with platform", "registry.example.com:5000/x", "linux/arm64", "image:registry.example.com:5000/x@linux/arm64", "registry.example.com:5000", "platform does not change the host"},
		{"localhost with platform", "localhost/x", "linux/amd64", "image:localhost/x@linux/amd64", "localhost", "localhost is a registry host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := check.ImageKey(tt.image, tt.platform)
			if got != tt.key {
				t.Errorf("ImageKey(%q, %q) = %q, want %q (%s)", tt.image, tt.platform, got, tt.key, tt.why)
			}
			if h := got.Host(); h != tt.host {
				t.Errorf("ImageKey(%q, %q).Host() = %q, want %q (%s)", tt.image, tt.platform, h, tt.host, tt.why)
			}
			if c := got.Class(); c != "image" {
				t.Errorf("ImageKey(%q, %q).Class() = %q, want %q (%s)", tt.image, tt.platform, c, "image", tt.why)
			}
			if !got.Network() {
				t.Errorf("ImageKey(%q, %q).Network() = false, want true (%s)", tt.image, tt.platform, tt.why)
			}
		})
	}
}
