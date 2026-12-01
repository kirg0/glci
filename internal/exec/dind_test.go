package exec

import "testing"

func TestIsDindImage(t *testing.T) {
	t.Parallel()

	digest := "@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tests := []struct {
		ref  string
		want bool
		why  string
	}{
		{"docker:dind", true, "ADR-0301 D3: repository docker, tag with dind"},
		{"docker:27-dind", true, "the tag only contains dind"},
		{"docker:27.3-dind-rootless", true, "rootless variant is still dind by the tag"},
		{"docker:dind" + digest, true, "the digest is dropped"},
		{"docker:27-dind" + digest, true, "the digest is dropped after a versioned tag"},
		{"registry.example.com:5000/library/docker:dind", true, "the repository is the component after the last slash"},
		{"docker", false, "no tag"},
		{"docker:27", false, "tag without dind"},
		{"docker" + digest, false, "a digest without a tag has no tag to hold dind"},
		{"registry.example.com:5000/docker", false, "a registry port is not a tag"},
		{"registry.example.com:5000/dind/docker", false, "dind in a path component is not a tag"},
		{"mydocker:dind", false, "repository is not docker"},
		{"docker-dind:latest", false, "dind in the repository, not the tag"},
		{"docker/dind:x", false, "last component is dind, not docker"},
		{"zzz/svc:dind", false, "dind tag on another repository"},
		{"", false, "empty reference"},
	}
	for _, tc := range tests {
		t.Run(tc.ref, func(t *testing.T) {
			t.Parallel()

			if got := IsDindImage(tc.ref); got != tc.want {
				t.Errorf("IsDindImage(%q) = %v, want %v (%s)", tc.ref, got, tc.want, tc.why)
			}
		})
	}
}
