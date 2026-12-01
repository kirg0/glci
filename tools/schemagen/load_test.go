package main

import (
	"strings"
	"testing"
)

func TestGeneratorRefusesAnUntrustworthyDictionary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "duplicate path",
			src: `
keys:
  - path: job.script
    state: supported
    forms: [scalar]
  - path: job.script
    state: supported
    forms: [seq]
`,
			want: "duplicate path",
		},
		{
			name: "child filed under another parent",
			src: `
keys:
  - path: job.image
    state: supported
    forms: [map]
    children:
      - path: job.services.name
        state: supported
        forms: [scalar]
`,
			want: "must be that path plus one segment",
		},
		{
			name: "grandchild written as a child",
			src: `
keys:
  - path: job.image
    state: supported
    forms: [map]
    children:
      - path: job.image.docker.user
        state: supported
        forms: [scalar]
`,
			want: "must be that path plus one segment",
		},
		{
			name: "the third state written down",
			src: `
keys:
  - path: job.script
    state: unknown
    forms: [scalar]
`,
			want: "is not one of accepted, supported",
		},
		{
			name: "no state at all",
			src: `
keys:
  - path: job.script
    forms: [scalar]
`,
			want: "has no state",
		},
		{
			name: "no forms at all",
			src: `
keys:
  - path: job.script
    state: supported
`,
			want: "has no forms",
		},
		{
			name: "a form outside the three",
			src: `
keys:
  - path: job.script
    state: supported
    forms: [string]
`,
			want: "is not one of map, scalar, seq",
		},
		{
			name: "a section nobody has",
			src: `
keys:
  - path: pipeline.script
    state: supported
    forms: [scalar]
`,
			want: "is not one of top, job",
		},
		{
			name: "a version with no source",
			src: `
keys:
  - path: job.run
    state: supported
    forms: [seq]
    since: "17.4"
`,
			want: "with no note saying where the number comes from",
		},
		{
			name: "a version carrying an edition suffix",
			src: `
keys:
  - path: job.run
    state: supported
    forms: [seq]
    since: "17.4.0-ee"
    note: "copied from an instance footer"
`,
			want: "carries an edition suffix",
		},
		{
			name: "a version that is not one",
			src: `
keys:
  - path: job.run
    state: supported
    forms: [seq]
    since: "17.x"
    note: "remembered"
`,
			want: "is not a GitLab version",
		},
		{
			name: "values on a key that can only be a map",
			src: `
keys:
  - path: job.variables
    state: supported
    forms: [map]
    values: [always, never]
`,
			want: "takes neither a scalar nor a sequence",
		},
		{
			name: "a field nobody declared",
			src: `
keys:
  - path: job.run
    state: supported
    forms: [seq]
    release: "17.4"
`,
			want: "release",
		},
		{
			name: "an empty dictionary",
			src: `
keys: []
`,
			want: "the dictionary is empty",
		},
		{
			name: "a doc line that is not one line",
			src: `
keys:
  - path: job.script
    state: supported
    forms: [scalar]
    doc: "first line\nsecond line"
`,
			want: "doc spans more than one line",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := loadAndFlatten(c.src)
			if err == nil {
				t.Fatalf("the generator accepted the document; it must refuse it with a message about %q:\n%s", c.want, c.src)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the generator refused the document with\n  %v\nand the message does not mention %q", err, c.want)
			}
		})
	}
}

func TestGeneratorReportsEveryProblemAtOnce(t *testing.T) {
	t.Parallel()

	err := loadAndFlatten(`
keys:
  - path: job.script
    state: supported
  - path: job.run
    state: sometimes
    forms: [seq]
  - path: job.image
    state: supported
    forms: [map]
    since: "17.4"
`)
	if err == nil {
		t.Fatal("the generator accepted a document with three mistakes in it")
	}

	for _, want := range []string{"has no forms", "is not one of accepted, supported", "with no note saying where the number comes from"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message does not mention %q; every problem is reported, not the first:\n%v", want, err)
		}
	}
}

func TestGeneratorAcceptsAWellFormedDictionary(t *testing.T) {
	t.Parallel()

	nodes, err := loadNodes(t, `
keys:
  - path: top.image
    state: supported
    forms: [scalar, map]
    doc: "default container image"
    children:
      - path: top.image.docker
        state: supported
        forms: [map]
        doc: "docker executor options"
        children:
          - path: top.image.docker.user
            state: supported
            forms: [scalar]
            since: "16.8"
            doc: "user the container runs as"
            note: "introduced in GitLab 16.8"
  - path: job.secrets
    state: accepted
    forms: [map]
    doc: "secrets fetched by the instance"
    note: "no local semantics"
`)
	if err != nil {
		t.Fatalf("the generator refused a well-formed dictionary: %v", err)
	}
	if len(nodes) != 4 {
		t.Fatalf("the generator produced %d entries, want 4 in pre-order", len(nodes))
	}

	wantPaths := []string{"top.image", "top.image.docker", "top.image.docker.user", "job.secrets"}
	for i, want := range wantPaths {
		if nodes[i].src.Path != want {
			t.Errorf("entry %d is %q, want %q; the flat layout is the pre-order of the file, and Keys() walks it (ARCHITECTURE §5.4)", i, nodes[i].src.Path, want)
		}
	}
	if got := nodes[0].root; !got {
		t.Error("top.image is not marked as a root")
	}
	if got := nodes[2].root; got {
		t.Error("top.image.docker.user is marked as a root")
	}
	if got := nodes[2].since; got != "gitlabver.New(16, 8, 0)" {
		t.Errorf("since of top.image.docker.user renders as %q", got)
	}
	if got := nodes[3].state; got != "StateAccepted" {
		t.Errorf("state of job.secrets renders as %q", got)
	}

	code, err := emit("schema", "keys.yaml", nodes)
	if err != nil {
		t.Fatalf("emitting the dictionary: %v", err)
	}
	if !strings.HasPrefix(string(code), "// Code generated by tools/schemagen. DO NOT EDIT.\n") {
		t.Errorf("the generated file does not open with the generated-code marker:\n%s", firstLine(string(code)))
	}
	if strings.Contains(string(code), "gitlabver.Version{}") {
		t.Error("the generated file spells out the zero version; entries with no boundary leave the field out, so that the ones that carry a boundary are visible")
	}
}

func loadAndFlatten(src string) error {
	entries, err := load("keys.yaml", []byte(src))
	if err != nil {
		return err
	}
	_, err = flatten(entries)

	return err
}

func loadNodes(t *testing.T, src string) ([]*node, error) {
	t.Helper()

	entries, err := load("keys.yaml", []byte(src))
	if err != nil {
		return nil, err
	}

	return flatten(entries)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")

	return line
}
