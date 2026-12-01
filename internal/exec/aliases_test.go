package exec

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestServiceAliases(t *testing.T) {
	t.Parallel()

	digest := "@sha256:" + strings.Repeat("a", 64)
	tests := []struct {
		name     string
		image    string
		explicit string
		want     []string
		why      string
	}{
		{"bare name", "service", "", []string{"service"}, "runner test.go: service"},
		{"name and tag", "service:version", "", []string{"service"}, "runner test.go: service:version"},
		{"name and digest", "service" + digest, "", []string{"service"}, "runner test.go: service@sha256"},
		{"name tag and digest", "service:1" + digest, "", []string{"service"}, "tag and digest are both cut"},
		{"namespace", "namespace/service:1", "", []string{"namespace__service", "namespace-service"}, "runner test.go: namespace/service:1"},
		{"registry port", "domain.tld:8080/service:1", "", []string{"domain.tld__service", "domain.tld-service"}, "runner test.go: the registry port is dropped"},
		{"registry namespace", "registry/redis", "", []string{"registry__redis", "registry-redis"}, "SPEC 14.4: registry/redis"},
		{"unparsable reference has no automatic aliases", "ZZZ/Svc:1", "", nil, "runner test.go: not a docker reference"},
		{"unparsable reference keeps explicit", "ZZZ/Svc:1", "db", []string{"db"}, "explicit aliases do not depend on the image"},
		{"explicit after automatic", "namespace/service:1", "db", []string{"namespace__service", "namespace-service", "db"}, "order: automatic, then explicit"},
		{"explicit commas", "service", "db,postgres,pg", []string{"service", "db", "postgres", "pg"}, "runner test.go: comma list"},
		{"explicit spaces", "service", "db postgres pg", []string{"service", "db", "postgres", "pg"}, "runner test.go: space list"},
		{"explicit tabs", "service", "db\tpostgres\t\tpg", []string{"service", "db", "postgres", "pg"}, "strings.Fields splits on any whitespace"},
		{"explicit mixed separators", "service", "db, postgres\tpg", []string{"service", "db", "postgres", "pg"}, "commas become spaces"},
		{"explicit duplicate stays a candidate", "service", "db postgres db", []string{"service", "db", "postgres", "db"}, "runner test.go: the duplicate is dropped later by claim"},
		{"explicit empty items", "service", "a,,b", []string{"service", "a", "b"}, "runner test.go: a,,b"},
		{"explicit only a space", "service", " ", []string{"service"}, "runner test.go: whitespace gives nothing"},
		{"explicit empty", "service", "", []string{"service"}, "no alias key"},
		{"explicit equals automatic stays a candidate", "service", "service", []string{"service", "service"}, "claim drops the repeat"},
		{"unparsable and empty explicit", "ZZZ/Svc:1", " , ", nil, "nothing at all"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := ServiceAliases(tc.image, tc.explicit)
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("ServiceAliases(%q, %q) (-want +got) (%s):\n%s", tc.image, tc.explicit, tc.why, diff)
			}
		})
	}
}

func TestServiceAliasesIsDeterministic(t *testing.T) {
	t.Parallel()

	first := ServiceAliases("namespace/service:1", "b,a,c")
	second := ServiceAliases("namespace/service:1", "b,a,c")
	if diff := cmp.Diff(first, second); diff != "" {
		t.Errorf("two runs differ (-first +second):\n%s", diff)
	}
}
