package resolve_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const offlineHint = "run glci once without --offline to fetch it into the cache"

type offlineRemote struct {
	asked []string
	reply func(url string) (resolve.RemoteResponse, error)
}

func (o *offlineRemote) Get(_ context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	url := req.URL
	o.asked = append(o.asked, url)

	return o.reply(url)
}

type offlineProject struct {
	asked []resolve.ProjectRequest
	reply func(req resolve.ProjectRequest) (resolve.ProjectAnswer, error)
}

func (o *offlineProject) Get(_ context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	o.asked = append(o.asked, req)

	return o.reply(req)
}

type offlineTemplate struct {
	asked int
	reply func() (resolve.TemplateAnswer, error)
}

func (o *offlineTemplate) Get(context.Context, resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	o.asked++

	return o.reply()
}

func notCached[T any]() (T, error) {
	var zero T

	return zero, resolve.ErrNotCached
}

func TestIncludeOfflineRefusesAFormWithNoCopyInTheCache(t *testing.T) {
	t.Parallel()

	const secret = "zzz-secret-token"
	masked := newIncludeVars(vars.Var{Name: "ZZZ_TOKEN", Value: secret, Masked: true, Level: vars.LevelSecret}).producer()

	tests := []struct {
		name   string
		src    string
		opts   func(*offlineRemote, *offlineProject, *offlineTemplate) includeOptions
		code   string
		msg    string
		marker string
		key    string
		asked  func(*offlineRemote, *offlineProject, *offlineTemplate) []string
	}{
		{
			name: "remote",
			src:  "include:\n  - remote: " + remoteURL + "\n",
			opts: func(r *offlineRemote, _ *offlineProject, _ *offlineTemplate) includeOptions {
				return includeOptions{Remote: r}
			},
			code: "inc.remote",
			msg:  `remote file "https://zzz.example/ci/a.yml" has no copy in the include cache, and --offline forbids fetching it`,
			key:  "remote:",
		},
		{
			name: "remote with a masked value in the address",
			src:  "include:\n  - remote: https://zzz.example/ci/$ZZZ_TOKEN.yml\n",
			opts: func(r *offlineRemote, _ *offlineProject, _ *offlineTemplate) includeOptions {
				return includeOptions{Remote: r, Variables: masked}
			},
			code:   "inc.remote",
			msg:    `remote file "https://zzz.example/ci/[MASKED].yml" has no copy in the include cache, and --offline forbids fetching it`,
			marker: secret,
			key:    "remote:",
		},
		{
			name: "project with a ref",
			src:  "include:\n  - project: g/p\n    ref: main\n    file: /ci/a.yml\n",
			opts: func(_ *offlineRemote, p *offlineProject, _ *offlineTemplate) includeOptions {
				return includeOptions{Project: p}
			},
			code: "inc.project",
			msg:  `project file "g/p@main:ci/a.yml" has no copy in the include cache, and --offline forbids fetching it`,
			key:  "project:",
		},
		{
			name: "project without a ref",
			src:  "include:\n  - project: g/p\n    file: /ci/a.yml\n",
			opts: func(_ *offlineRemote, p *offlineProject, _ *offlineTemplate) includeOptions {
				return includeOptions{Project: p}
			},
			code: "inc.project",
			msg:  `project file "g/p@HEAD:ci/a.yml" has no copy in the include cache, and --offline forbids fetching it`,
			key:  "project:",
		},
		{
			name: "template",
			src:  "include:\n  - template: Zzz.gitlab-ci.yml\n",
			opts: func(_ *offlineRemote, _ *offlineProject, t *offlineTemplate) includeOptions {
				return includeOptions{Template: t}
			},
			code: "inc.template",
			msg:  `template "Zzz.gitlab-ci.yml" has no copy in the include cache, and --offline forbids fetching it`,
			key:  "template:",
		},
		{
			name: "component with both candidates uncached",
			src:  componentSrc(zzzFQDN + "/g/p/scan@1.0.0"),
			opts: func(_ *offlineRemote, p *offlineProject, _ *offlineTemplate) includeOptions {
				return includeOptions{Project: p, FQDN: zzzFQDN}
			},
			code: "inc.component",
			msg:  `component "gitlab.zzz.example/g/p/scan@1.0.0" has no copy in the include cache, and --offline forbids fetching it`,
			key:  "component:",
			asked: func(_ *offlineRemote, p *offlineProject, _ *offlineTemplate) []string {
				var out []string
				for _, r := range p.asked {
					out = append(out, r.File)
				}

				return out
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			remote := &offlineRemote{reply: func(string) (resolve.RemoteResponse, error) { return notCached[resolve.RemoteResponse]() }}
			project := &offlineProject{reply: func(resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
				return notCached[resolve.ProjectAnswer]()
			}}
			template := &offlineTemplate{reply: func() (resolve.TemplateAnswer, error) { return notCached[resolve.TemplateAnswer]() }}

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, tt.opts(remote, project, template))

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != tt.code {
				t.Errorf("code = %q, want %q", got.Code, tt.code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != offlineHint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, offlineHint)
			}
			if got.Pos.File != rootFile || got.Pos.Line < 2 {
				t.Fatalf("position = %+v, want a line of the include of %s", got.Pos, rootFile)
			}
			if line := fixtureLine(tt.src, got.Pos.Line); !strings.HasPrefix(line[got.Pos.Col-1:], tt.key) {
				t.Errorf("column %d of %q does not stand on the %s key", got.Pos.Col, line, tt.key)
			}
			if !res.Warnings.IsEmpty() {
				t.Errorf("warnings = %v, want none", res.Warnings)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none after a refusal", names(res))
			}
			if tt.marker != "" {
				if !slices.ContainsFunc(remote.asked, func(u string) bool { return strings.Contains(u, tt.marker) }) {
					t.Fatalf("the port asked %v, want the secret in the address it was asked: the fixture must carry the marker", remote.asked)
				}
				all := got.Msg + got.Hint + fmt.Sprint(got.Pos)
				if strings.Contains(all, tt.marker) {
					t.Errorf("the diagnostic %q leaks the masked value", all)
				}
			}
			if tt.asked != nil {
				want := []string{"templates/scan.yml", "templates/scan/template.yml"}
				if diff := cmp.Diff(want, tt.asked(remote, project, template)); diff != "" {
					t.Errorf("files asked of the port (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestIncludeOfflineComponentFallsToTheDirectoryFormOnlyOnAMiss(t *testing.T) {
	t.Parallel()

	single := projectReq("g/p", "1.0.0", "templates/scan.yml")
	dir := projectReq("g/p", "1.0.0", "templates/scan/template.yml")
	tests := []struct {
		name      string
		answers   map[resolve.ProjectRequest]projectAnswer
		wantKey   string
		wantAsked []resolve.ProjectRequest
	}{
		{
			name: "the single file is not cached and the directory form is",
			answers: map[resolve.ProjectRequest]projectAnswer{
				single: {err: resolve.ErrNotCached},
				dir:    {body: "zzz_dir:\n  script: [echo zzz]\n", sha: zzzSHA},
			},
			wantKey:   "zzz_dir",
			wantAsked: []resolve.ProjectRequest{single, dir},
		},
		{
			name: "the single file is cached: the directory form is not asked",
			answers: map[resolve.ProjectRequest]projectAnswer{
				single: {body: "zzz_single:\n  script: [echo zzz]\n", sha: zzzSHA},
				dir:    {err: resolve.ErrNotCached},
			},
			wantKey:   "zzz_single",
			wantAsked: []resolve.ProjectRequest{single},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, tt.answers)

			res, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/g/p/scan@1.0.0"), includeOptions{Project: port, FQDN: zzzFQDN})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if got := keysOf(t, res.Body); !slices.Contains(got, tt.wantKey) {
				t.Errorf("merged keys = %v, want %s in them", got, tt.wantKey)
			}
			if diff := cmp.Diff(tt.wantAsked, port.asked); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeOfflineMissOfASingleFileDoesNotHideAnotherFailure(t *testing.T) {
	t.Parallel()

	single := projectReq("g/p", "1.0.0", "templates/scan.yml")
	dir := projectReq("g/p", "1.0.0", "templates/scan/template.yml")
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		single: {err: resolve.ErrNotCached},
		dir:    {err: errNoFile},
	})

	_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/g/p/scan@1.0.0"), includeOptions{Project: port, FQDN: zzzFQDN})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	if strings.Contains(diags.Errs[0].Msg, "--offline") || diags.Errs[0].Hint == offlineHint {
		t.Errorf("diagnostic = %+v, want the refusal of the missing file: the second candidate is missing, not uncached", diags.Errs[0])
	}
}

func TestIncludeOfflineNamesTheStaleCopyOfEachForm(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 7, 27, 12, 30, 5, 0, time.FixedZone("zzz", 3*3600))
	stale := &resolve.StaleCopy{FetchedAt: at}
	const tail = " is served from a stale cache copy fetched at 2026-07-27T09:30:05Z: --offline forbids refreshing it"
	body := "zzz_job:\n  script: [echo zzz]\n"

	tests := []struct {
		name string
		src  string
		opts func() includeOptions
		key  string
		want string
	}{
		{
			name: "remote",
			src:  "include:\n  - remote: " + remoteURL + "\n",
			opts: func() includeOptions {
				return includeOptions{Remote: &offlineRemote{reply: func(string) (resolve.RemoteResponse, error) {
					return resolve.RemoteResponse{Body: []byte(body), Stale: stale}, nil
				}}}
			},
			key:  "remote:",
			want: `remote file "https://zzz.example/ci/a.yml"` + tail,
		},
		{
			name: "project",
			src:  "include:\n  - project: g/p\n    ref: main\n    file: /ci/a.yml\n",
			opts: func() includeOptions {
				return includeOptions{Project: &offlineProject{reply: func(resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
					return resolve.ProjectAnswer{Body: []byte(body), SHA: zzzSHA, Stale: stale}, nil
				}}}
			},
			key:  "project:",
			want: `project file "g/p@main:ci/a.yml"` + tail,
		},
		{
			name: "template",
			src:  "include:\n  - template: Zzz.gitlab-ci.yml\n",
			opts: func() includeOptions {
				return includeOptions{Template: &offlineTemplate{reply: func() (resolve.TemplateAnswer, error) {
					return resolve.TemplateAnswer{Body: []byte(body), Stale: stale}, nil
				}}}
			},
			key:  "template:",
			want: `template "Zzz.gitlab-ci.yml"` + tail,
		},
		{
			name: "component",
			src:  componentSrc(zzzFQDN + "/g/p/scan@1.0.0"),
			opts: func() includeOptions {
				return includeOptions{FQDN: zzzFQDN, Project: &offlineProject{reply: func(resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
					return resolve.ProjectAnswer{Body: []byte(body), SHA: zzzSHA, Stale: stale}, nil
				}}}
			},
			key:  "component:",
			want: `component "gitlab.zzz.example/g/p/scan@1.0.0"` + tail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, tt.opts())

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no blocking diagnostics: a stale copy is served", diags)
			}
			if !slices.Contains(keysOf(t, res.Body), "zzz_job") {
				t.Errorf("merged keys = %v, want the job of the stale copy", keysOf(t, res.Body))
			}
			if res.Warnings.Len() != 1 {
				t.Fatalf("warnings = %v, want exactly one", res.Warnings)
			}
			got := res.Warnings.Errs[0]
			if got.Code != "inc.cache" {
				t.Errorf("code = %q, want inc.cache", got.Code)
			}
			if got.Msg != tt.want {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.want)
			}
			if got.Pos.File != rootFile {
				t.Fatalf("position = %+v, want a line of %s", got.Pos, rootFile)
			}
			if line := fixtureLine(tt.src, got.Pos.Line); !strings.HasPrefix(line[got.Pos.Col-1:], tt.key) {
				t.Errorf("column %d of %q does not stand on the %s key", got.Pos.Col, line, tt.key)
			}
		})
	}
}

func TestIncludeServedFreshRaisesNoStaleFinding(t *testing.T) {
	t.Parallel()

	port := &offlineRemote{reply: func(string) (resolve.RemoteResponse, error) {
		return resolve.RemoteResponse{Body: []byte("zzz_job:\n  script: [echo zzz]\n")}, nil
	}}

	res, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: "+remoteURL+"\n", includeOptions{Remote: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if !res.Warnings.IsEmpty() {
		t.Errorf("warnings = %v, want none: the control of the stale cases", res.Warnings)
	}
}

func TestIncludeOfflineRefusalIsClassifiedByTheSentinel(t *testing.T) {
	t.Parallel()

	wrapped := fmt.Errorf("zzz layer: %w", resolve.ErrNotCached)
	port := &offlineRemote{reply: func(string) (resolve.RemoteResponse, error) { return resolve.RemoteResponse{}, wrapped }}

	_, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: "+remoteURL+"\n", includeOptions{Remote: port})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	if got := diags.Errs[0]; got.Hint != offlineHint {
		t.Errorf("hint = %q, want %q: a wrapped sentinel is still a cache miss", got.Hint, offlineHint)
	}
	if !errors.Is(wrapped, resolve.ErrNotCached) {
		t.Fatal("the fixture error does not wrap the sentinel")
	}
}
