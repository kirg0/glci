package report_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

var initConfigProfiles = []events.ProfileSuggested{
	{Name: "suggested-1", Description: "covers: workflow no rule", Source: "push"},
	{Name: "suggested-2", Description: "covers: build rule 1", Source: "merge_request_event", Variables: []events.SuggestedVariable{{Name: "DEPLOY_ENV", Value: "prod"}}},
}

func TestNewConfigDocument(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		in   report.InitConfig
		want []string
	}{
		{
			name: "nothing known",
			why:  "a project without a URL, a token and a pipeline still gets a loadable config.yml",
			in:   report.InitConfig{},
			want: []string{".version = uint64 1"},
		},
		{
			name: "url only",
			why:  "gitlab: carries only what is known; an empty token_secret and empty limits print no key",
			in:   report.InitConfig{URL: "https://gitlab.example.com"},
			want: []string{".version = uint64 1", ".gitlab.url = string https://gitlab.example.com"},
		},
		{
			name: "url and token",
			why:  "the secrets list names the token the gitlab block points at",
			in:   report.InitConfig{URL: "https://gitlab.example.com", TokenSecret: "GITLAB_TOKEN"},
			want: []string{
				".version = uint64 1",
				".gitlab.url = string https://gitlab.example.com",
				".gitlab.token_secret = string GITLAB_TOKEN",
				".secrets[0].name = string GITLAB_TOKEN",
			},
		},
		{
			name: "token without a url",
			why:  "a token alone still opens gitlab: and still lands in secrets:",
			in:   report.InitConfig{TokenSecret: "GITLAB_TOKEN"},
			want: []string{
				".version = uint64 1",
				".gitlab.token_secret = string GITLAB_TOKEN",
				".secrets[0].name = string GITLAB_TOKEN",
			},
		},
		{
			name: "limits keep the order given",
			why:  "the order of limits is the caller's, the document does not sort them",
			in: report.InitConfig{URL: "https://g.example.com", Limits: []report.ConfigLimit{
				{Key: "ci_needs_size_limit", Value: 50},
				{Key: "ci_max_includes", Value: 150},
				{Key: "ci_max_total_yaml_size_bytes", Value: 314572800},
			}},
			want: []string{
				".version = uint64 1",
				".gitlab.url = string https://g.example.com",
				".gitlab.limits.ci_needs_size_limit = uint64 50",
				".gitlab.limits.ci_max_includes = uint64 150",
				".gitlab.limits.ci_max_total_yaml_size_bytes = uint64 314572800",
			},
		},
		{
			name: "limits without a url",
			why:  "limits are printed whatever else is missing",
			in:   report.InitConfig{Limits: []report.ConfigLimit{{Key: "ci_max_includes", Value: 150}}},
			want: []string{".version = uint64 1", ".gitlab.limits.ci_max_includes = uint64 150"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			doc, err := report.NewConfig(tc.in)
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			if diff := cmp.Diff(tc.want, documentLines(t, doc)); diff != "" {
				t.Errorf("why: %s\ndocument (-want +got):\n%s\n%s", tc.why, diff, doc)
			}
			again, err := report.NewConfig(tc.in)
			if err != nil || !bytes.Equal(doc, again) {
				t.Errorf("why: %s\na second call differs from the first (err %v)", tc.why, err)
			}
		})
	}
}

func TestNewConfigTopLevelOrder(t *testing.T) {
	t.Parallel()

	doc, err := report.NewConfig(report.InitConfig{
		URL:         "https://gitlab.example.com",
		TokenSecret: "GITLAB_TOKEN",
		Limits:      []report.ConfigLimit{{Key: "ci_max_includes", Value: 150}},
		Profiles:    initConfigProfiles,
	})
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	var keys []string
	for line := range strings.Lines(string(doc)) {
		if line == "" || line[0] == ' ' || line[0] == '-' || line[0] == '#' {
			continue
		}
		key, _, _ := strings.Cut(line, ":")
		keys = append(keys, key)
	}
	want := []string{"version", "gitlab", "secrets", "profiles"}
	if diff := cmp.Diff(want, keys); diff != "" {
		t.Errorf("top-level keys of the document (-want +got):\n%s\n%s", diff, doc)
	}
}

func TestNewConfigProfilesAreThoseOfProfilesSuggest(t *testing.T) {
	t.Parallel()

	suggested, err := report.SuggestedProfiles(initConfigProfiles)
	if err != nil {
		t.Fatalf("SuggestedProfiles: %v", err)
	}
	want := documentLines(t, suggested)
	if len(want) < 4 {
		t.Fatalf("the control document holds %d lines: %q; the comparison below would prove nothing", len(want), want)
	}

	doc, err := report.NewConfig(report.InitConfig{URL: "https://gitlab.example.com", Profiles: initConfigProfiles})
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	var got []string
	for _, line := range documentLines(t, doc) {
		if strings.HasPrefix(line, ".profiles.") {
			got = append(got, line)
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("profiles of config.yml against the output of profiles suggest (-suggest +config):\n%s", diff)
	}
	if !slices.Contains(want, ".profiles.suggested-2.variables.DEPLOY_ENV = string prod") {
		t.Errorf("the control document lacks the variable of suggested-2: %q", want)
	}
}

func TestNewConfigWithoutProfilesPrintsNoProfilesKey(t *testing.T) {
	t.Parallel()

	with, err := report.NewConfig(report.InitConfig{Profiles: initConfigProfiles})
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if !strings.Contains(string(with), "\nprofiles:") {
		t.Fatalf("control document has no profiles key:\n%s", with)
	}
	for _, empty := range [][]events.ProfileSuggested{nil, {}} {
		without, err := report.NewConfig(report.InitConfig{Profiles: empty})
		if err != nil {
			t.Fatalf("NewConfig: %v", err)
		}
		if strings.Contains(string(without), "profiles") {
			t.Errorf("Profiles = %#v printed a profiles key:\n%s", empty, without)
		}
	}
}
