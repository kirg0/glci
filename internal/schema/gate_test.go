package schema_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/schema"
)

func TestGateHandsEveryBoundaryToGitlabver(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	gated := 0

	for _, k := range d.Keys() {
		want := gitlabver.Key{
			Name:         k.Name(),
			Since:        k.Since,
			DeprecatedIn: k.DeprecatedIn,
			RemovedIn:    k.RemovedIn,
		}
		if diff := cmp.Diff(want, k.Gate(), versionComparer()); diff != "" {
			t.Errorf("%s.Gate() mismatch (-want +got):\n%s", k.Path, diff)
		}
		if !k.Since.IsZero() || !k.DeprecatedIn.IsZero() || !k.RemovedIn.IsZero() {
			gated++
		}
	}

	t.Logf("version gate: %d of %d entries hand a boundary to gitlabver", gated, len(d.Keys()))
}

func TestGateWordsTheDiagnostic(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		path   string
		target string
		state  gitlabver.KeyState
		want   string
	}{
		{
			name:   "key newer than the target",
			path:   "job.image.docker.user",
			target: "16.7",
			state:  gitlabver.KeyTooNew,
			want:   "image:docker:user is available since GitLab 16.8, target version is 16.7",
		},
		{
			name:   "the same key in the other section",
			path:   "top.image.docker.user",
			target: "16.7",
			state:  gitlabver.KeyTooNew,
			want:   "image:docker:user is available since GitLab 16.8, target version is 16.7",
		},
		{
			name:   "the key on the release it appeared in",
			path:   "job.image.docker.user",
			target: "16.8",
			state:  gitlabver.KeyAvailable,
		},
		{
			name:   "the neighbouring key one release older",
			path:   "job.image.docker.platform",
			target: "16.7",
			state:  gitlabver.KeyAvailable,
		},
		{
			name:   "run before 17.4",
			path:   "job.run",
			target: "17.3",
			state:  gitlabver.KeyTooNew,
			want:   "run is available since GitLab 17.4, target version is 17.3",
		},
		{
			name:   "run on 17.4",
			path:   "job.run",
			target: "17.4",
			state:  gitlabver.KeyAvailable,
		},
		{
			name:   "a removed key on a modern target",
			path:   "job.type",
			target: "19.2",
			state:  gitlabver.KeyRemoved,
			want:   "type was removed in GitLab 15.0, target version is 19.2",
		},
		{
			name:   "the removed top-level key on a modern target",
			path:   "top.types",
			target: "19.2",
			state:  gitlabver.KeyRemoved,
			want:   "types was removed in GitLab 15.0, target version is 19.2",
		},
		{
			name:   "the same key while it was only deprecated",
			path:   "job.type",
			target: "14.6",
			state:  gitlabver.KeyDeprecated,
			want:   "type is deprecated since GitLab 14.6, target version is 14.6",
		},
		{
			name:   "the same key before it was deprecated",
			path:   "job.type",
			target: "14.5",
			state:  gitlabver.KeyAvailable,
		},
		{
			name:   "a root image before it was deprecated",
			path:   "top.image",
			target: "12.0",
			state:  gitlabver.KeyAvailable,
		},
		{
			name:   "a root image on the release that deprecated it",
			path:   "top.image",
			target: "12.1",
			state:  gitlabver.KeyDeprecated,
			want:   "image is deprecated since GitLab 12.1, target version is 12.1",
		},
		{
			name:   "a key with no boundary on an ancient target",
			path:   "job.script",
			target: "8.0",
			state:  gitlabver.KeyAvailable,
		},
		{
			name:   "a key with no boundary on a target from the future",
			path:   "job.script",
			target: "99.0",
			state:  gitlabver.KeyAvailable,
		},
	}

	d := newDict(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			k := mustLookup(t, d, c.path)
			target := targetAt(t, c.target)

			if got := target.State(k.Gate()); got != c.state {
				t.Errorf("target %s on %s: state %v, want %v", c.target, c.path, got, c.state)
			}

			err := target.CheckKey(k.Gate())
			switch {
			case c.want == "" && err != nil:
				t.Errorf("target %s on %s: %q, want the key to pass", c.target, c.path, err.Error())
			case c.want != "" && err == nil:
				t.Errorf("target %s on %s: the key passed, want %q", c.target, c.path, c.want)
			case c.want != "" && err.Error() != c.want:
				t.Errorf("target %s on %s:\n got %q\nwant %q\nthe sentence is the one of SPEC §9.9 and is built by gitlabver alone", c.target, c.path, err.Error(), c.want)
			}
		})
	}
}

func TestKeysWithNoBoundaryNeverGate(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	unbounded := 0

	for _, target := range []string{"1.0", "16.11", "99.0"} {
		at := targetAt(t, target)
		for _, k := range d.Keys() {
			if !k.Since.IsZero() || !k.DeprecatedIn.IsZero() || !k.RemovedIn.IsZero() {
				continue
			}
			if target == "1.0" {
				unbounded++
			}
			if err := at.CheckKey(k.Gate()); err != nil {
				t.Errorf("target %s on %s: %q; the entry states no boundary, so there is nothing to gate on", target, k.Path, err.Error())
			}
		}
	}

	t.Logf("unbounded entries: %d of %d pass on every target", unbounded, len(d.Keys()))
}

func TestOnlyRemovedKeysAreRefusedByTheLatestVersion(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	latest := gitlabver.Target{Version: gitlabver.LatestKnown(), Limits: gitlabver.DefaultLimits(), Source: gitlabver.SourceLatestKnown}

	var removed, tooNew, deprecated []string
	for _, k := range d.Keys() {
		switch latest.State(k.Gate()) {
		case gitlabver.KeyRemoved:
			removed = append(removed, k.Path+": "+latest.CheckKey(k.Gate()).Error())
		case gitlabver.KeyTooNew:
			tooNew = append(tooNew, k.Path+": "+latest.CheckKey(k.Gate()).Error())
		case gitlabver.KeyDeprecated:
			deprecated = append(deprecated, k.Path)
		case gitlabver.KeyAvailable:
		}
	}

	if diff := cmp.Diff([]string(nil), tooNew); diff != "" {
		t.Errorf("GitLab %s refuses these entries as too new (-want +got):\n%s", gitlabver.LatestKnown(), diff)
	}

	want := []string{
		"top.types: types was removed in GitLab 15.0, target version is 19.2",
		"job.type: type was removed in GitLab 15.0, target version is 19.2",
	}
	if diff := cmp.Diff(want, removed); diff != "" {
		t.Errorf("the entries GitLab %s no longer accepts (-want +got):\n%s", gitlabver.LatestKnown(), diff)
	}

	t.Logf("against GitLab %s: %d entries removed, %d deprecated, %d too new", gitlabver.LatestKnown(), len(removed), len(deprecated), len(tooNew))
}

func TestMandatoryKeysGateOnTheReleaseBeforeTheirs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		before string
		at     string
	}{
		{name: "image:pull_policy", before: "15.3", at: "15.4"},
		{name: "image:entrypoint", before: "9.3", at: "9.4"},
		{name: "image:docker:user", before: "16.7", at: "16.8"},
		{name: "image:docker:platform", before: "16.6", at: "16.7"},
		{name: "rules:needs", before: "16.1", at: "16.2"},
		{name: "rules:allow_failure", before: "12.7", at: "12.8"},
		{name: "rules:interruptible", before: "16.9", at: "16.10"},
		{name: "run", before: "17.3", at: "17.4"},
		{name: "manual_confirmation", before: "16.11", at: "17.0"},
		{name: "cache:key:files_commits", before: "18.3", at: "18.4"},
		{name: "default:cache:key:files_commits", before: "18.3", at: "18.4"},
	}

	d := newDict(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			for _, section := range sectionsOf(t, d, c.name) {
				path := dotted(section, c.name)
				k := mustLookup(t, d, path)

				before := targetAt(t, c.before)
				err := before.CheckKey(k.Gate())
				if err == nil {
					t.Errorf("target %s accepts %s, which appeared in %s", c.before, path, c.at)

					continue
				}
				want := c.name + " is available since GitLab " + c.at + ", target version is " + c.before
				if err.Error() != want {
					t.Errorf("target %s on %s:\n got %q\nwant %q", c.before, path, err.Error(), want)
				}

				if err := targetAt(t, c.at).CheckKey(k.Gate()); err != nil {
					t.Errorf("target %s refuses %s on the very release it appeared in: %q", c.at, path, err.Error())
				}
			}
		})
	}
}

func TestTheDictionaryAndTheFeatureTableAgree(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path    string
		feature gitlabver.Feature
	}{
		{path: "job.run", feature: gitlabver.FeatRunKeyword},
		{path: "job.rules.needs", feature: gitlabver.FeatRulesNeeds},
		{path: "job.manual_confirmation", feature: gitlabver.FeatManualConfirmation},
		{path: "top.spec.inputs.rules", feature: gitlabver.FeatInputsRules},
	}

	d := newDict(t)

	for _, c := range cases {
		k := mustLookup(t, d, c.path)
		info := c.feature.Info()
		if !k.Since.Equal(info.Since) {
			t.Errorf("%s appeared in GitLab %q according to the dictionary and in %q according to the feature table of internal/gitlabver; one document, two answers",
				c.path, k.Since, info.Since)
		}
		if info.Note == "" {
			t.Errorf("the feature table states %q for %v with no source; the dictionary is held to the same rule (SPEC §9.9)", info.Since, c.feature)
		}
	}

	t.Logf("gate tables: %d pieces of syntax gated both as a key and as a feature", len(cases))
}

func sectionsOf(t *testing.T, d *schema.Dict, name string) []string {
	t.Helper()

	var out []string
	for _, section := range []string{schema.SectionTop, schema.SectionJob} {
		if _, ok := d.Lookup(dotted(section, name)); ok {
			out = append(out, section)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no section of the dictionary carries %q; the gate case would assert nothing", name)
	}

	return out
}
