package docker

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func skipWarning(name string, index int, alias string) string {
	return `Skipping alias "` + alias + `" for service "` + name + `" (services[` + string(rune('0'+index)) + `]): alias is already in use by another service.`
}

func TestAliasClaims(t *testing.T) {
	t.Parallel()

	type step struct {
		service    string
		index      int
		candidates []string
		free       []string
		skipped    []string
	}
	tests := []struct {
		name  string
		taken []string
		steps []step
		why   string
	}{
		{
			name:  "free aliases pass in order",
			steps: []step{{"a", 0, []string{"x", "y"}, []string{"x", "y"}, nil}},
			why:   "control: nothing is taken",
		},
		{
			name: "duplicate between services",
			steps: []step{
				{"a", 0, []string{"db"}, []string{"db"}, nil},
				{"b", 1, []string{"db", "pg"}, []string{"pg"}, []string{"db"}},
			},
			why: "runner: aliases of previous services are busy",
		},
		{
			name:  "duplicate inside one service",
			steps: []step{{"a", 0, []string{"db", "pg", "db"}, []string{"db", "pg"}, []string{"db"}}},
			why:   "runner: duplicates within one service are busy",
		},
		{
			name:  "automatic equals explicit",
			steps: []step{{"a", 0, []string{"svc", "db", "svc"}, []string{"svc", "db"}, []string{"svc"}}},
			why:   "the automatic alias and the same explicit one are one name",
		},
		{
			name:  "equal to a container id prefix",
			taken: []string{"0123456789ab"},
			steps: []step{{"a", 0, []string{"0123456789ab", "db"}, []string{"db"}, []string{"0123456789ab"}}},
			why:   "runner: the 12 character ID prefix of a created service is busy",
		},
		{
			name: "case matters",
			steps: []step{
				{"a", 0, []string{"db"}, []string{"db"}, nil},
				{"b", 1, []string{"DB"}, []string{"DB"}, nil},
			},
			why: "runner: the check is case sensitive",
		},
		{
			name: "all busy leaves nothing free",
			steps: []step{
				{"a", 0, []string{"db", "pg"}, []string{"db", "pg"}, nil},
				{"b", 3, []string{"pg", "db"}, nil, []string{"pg", "db"}},
			},
			why: "a service without a free alias is not created",
		},
		{
			name:  "no candidates",
			steps: []step{{"a", 0, nil, nil, nil}},
			why:   "nothing to claim is not a warning",
		},
		{
			name: "a service claims what it got and only that",
			steps: []step{
				{"a", 0, []string{"db"}, []string{"db"}, nil},
				{"b", 1, []string{"db", "x"}, []string{"x"}, []string{"db"}},
				{"c", 2, []string{"x", "db"}, nil, []string{"x", "db"}},
			},
			why: "x is claimed by b, db by a",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := newAliasClaims()
			for _, name := range tc.taken {
				c.take(name)
			}
			for i, s := range tc.steps {
				free, warns := c.claim(s.service, s.index, s.candidates)
				if diff := cmp.Diff(s.free, free, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("step %d free (-want +got) (%s):\n%s", i, tc.why, diff)
				}
				var want, got []string
				for _, alias := range s.skipped {
					want = append(want, skipWarning(s.service, s.index, alias))
				}
				for _, w := range warns {
					got = append(got, w.Error())
				}
				if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("step %d warnings (-want +got) (%s):\n%s", i, tc.why, diff)
				}
			}
		})
	}
}

func TestAliasClaimsWarningTextIsVerbatim(t *testing.T) {
	t.Parallel()

	c := newAliasClaims()
	c.take("zzz")
	_, warns := c.claim("zzz/svc:1", 4, []string{"zzz"})
	if len(warns) != 1 {
		t.Fatalf("warnings = %v, want 1", warns)
	}
	want := `Skipping alias "zzz" for service "zzz/svc:1" (services[4]): alias is already in use by another service.`
	if warns[0].Error() != want {
		t.Errorf("warning = %q, want %q", warns[0].Error(), want)
	}
}
