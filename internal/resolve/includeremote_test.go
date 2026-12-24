package resolve_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const remoteURL = "https://zzz.example/ci/a.yml"

type fakeRemote struct {
	t       *testing.T
	answers map[string]fakeAnswer
	asked   []string
}

type fakeAnswer struct {
	body string
	hops []resolve.RemoteHop
	err  error
}

func (f *fakeRemote) Get(_ context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	url := req.URL
	f.asked = append(f.asked, url)
	a, ok := f.answers[url]
	if !ok {
		f.t.Fatalf("remote asked for %q, which the fixture does not declare", url)
	}
	hops := a.hops
	if hops == nil {
		hops = []resolve.RemoteHop{{Scheme: "https", Host: "zzz.example"}}
	}

	return resolve.RemoteResponse{Body: []byte(a.body), Hops: hops}, a.err
}

func remoteOf(t *testing.T, answers map[string]fakeAnswer) *fakeRemote {
	t.Helper()

	return &fakeRemote{t: t, answers: answers}
}

func TestIncludeRemoteMergesTheFetchedFile(t *testing.T) {
	t.Parallel()

	port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: "zzz_job:\n  script: echo zzz\n"}})
	sink := provenance.NewBuilder()

	res, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: "+remoteURL+"\n", includeOptions{Remote: port, Sink: sink})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{remoteURL}, port.asked); diff != "" {
		t.Errorf("URLs asked of the port (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{remoteURL}, names(res)); diff != "" {
		t.Errorf("fetched files (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"zzz_job"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
	entries := sink.Entries()
	if len(entries) == 0 {
		t.Fatalf("no origin recorded for the merged file")
	}
	for _, e := range entries {
		if e.Origin.Kind != model.OriginIncludeRemote {
			t.Errorf("origin kind of %q = %v, want %v", e.Key, e.Origin.Kind, model.OriginIncludeRemote)
		}
		if e.Origin.Position.File != remoteURL {
			t.Errorf("origin of %q names %q, want %q", e.Key, e.Origin.Position.File, remoteURL)
		}
	}
}

func TestIncludeRemoteAcceptsEverySpelling(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
	}{
		{"a string", "include: " + remoteURL + "\n"},
		{"a list of strings", "include:\n  - " + remoteURL + "\n"},
		{"a single mapping", "include:\n  remote: " + remoteURL + "\n"},
		{"a list of mappings", "include:\n  - remote: " + remoteURL + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: "zzz_job:\n  script: echo zzz\n"}})

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, includeOptions{Remote: port})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 over %q = %v, want no diagnostics", tt.src, diags)
			}
			if diff := cmp.Diff([]string{remoteURL}, port.asked); diff != "" {
				t.Errorf("URLs asked (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeRemoteReportsEveryFailureWithTheServersWords(t *testing.T) {
	t.Parallel()

	const refusal = "GitLab refuses the pipeline: Remote file `" + remoteURL + "` could not be fetched after "
	cause := errors.New("zzz cause")
	tests := []struct {
		name string
		err  error
		msg  string
		hint string
	}{
		{
			name: "a 4xx after one attempt",
			err:  &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 404, Attempts: 1},
			msg:  `remote file "` + remoteURL + `" answered HTTP 404`,
			hint: refusal + "1 attempt because of HTTP code `404` error!",
		},
		{
			name: "a 5xx after three attempts",
			err:  &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 503, Attempts: 3},
			msg:  `remote file "` + remoteURL + `" answered HTTP 503 after 3 attempts`,
			hint: refusal + "3 attempts because of HTTP code `503` error!",
		},
		{
			name: "a timeout",
			err:  &resolve.RemoteError{Failure: resolve.RemoteTimeout, Attempts: 3, Err: cause},
			msg:  `remote file "` + remoteURL + `" timed out after 3 attempts: zzz cause`,
		},
		{
			name: "a socket error",
			err:  &resolve.RemoteError{Failure: resolve.RemoteSocket, Attempts: 3, Err: cause},
			msg:  `remote file "` + remoteURL + `" failed on a socket error after 3 attempts: zzz cause`,
			hint: refusal + "3 attempts because of a socket error!",
		},
		{
			name: "an HTTP error",
			err:  &resolve.RemoteError{Failure: resolve.RemoteProtocol, Attempts: 3, Err: cause},
			msg:  `remote file "` + remoteURL + `" failed on an HTTP error after 3 attempts: zzz cause`,
			hint: refusal + "3 attempts because of HTTP error!",
		},
		{
			name: "a refused connection",
			err:  &resolve.RemoteError{Failure: resolve.RemoteRefused, Attempts: 1, Err: cause},
			msg:  `remote file "` + remoteURL + `" refused the connection: zzz cause`,
			hint: "GitLab refuses the pipeline too, with the text of its own connection error",
		},
		{
			name: "a TLS failure",
			err:  &resolve.RemoteError{Failure: resolve.RemoteTLS, Attempts: 1, Err: cause},
			msg:  `remote file "` + remoteURL + `" failed the TLS handshake: zzz cause`,
			hint: "GitLab refuses the pipeline too, with the text of its own connection error",
		},
		{
			name: "too many redirects",
			err:  &resolve.RemoteError{Failure: resolve.RemoteTooManyRedirects, Attempts: 1, Err: cause},
			msg:  `remote file "` + remoteURL + `" redirects too many times`,
		},
		{
			name: "a body over the limit",
			err:  &resolve.RemoteError{Failure: resolve.RemoteTooLarge, Attempts: 1, Limit: 100, Err: cause},
			msg:  `remote file "` + remoteURL + `" answered more than 100 bytes, ci_max_total_yaml_size_bytes`,
		},
		{
			name: "a canceled fetch",
			err:  &resolve.RemoteError{Failure: resolve.RemoteCanceled, Attempts: 1, Err: cause},
			msg:  `remote file "` + remoteURL + `" canceled`,
		},
		{
			name: "a blocked address",
			err:  &resolve.RemoteError{Failure: resolve.RemoteBlocked, Blocked: "Requests to the local network are not allowed", Advisable: true},
			msg:  `remote file "` + remoteURL + `" could not be fetched because URL is blocked: Requests to the local network are not allowed; set allow_local_network: true in .glci/local.yml to fetch it with glci anyway`,
			hint: "GitLab refuses the pipeline: Remote file could not be fetched because URL is blocked: Requests to the local network are not allowed!",
		},
		{
			name: "a blocked address where the key is not read",
			err:  &resolve.RemoteError{Failure: resolve.RemoteBlocked, Blocked: "Requests to the local network are not allowed"},
			msg:  `remote file "` + remoteURL + `" could not be fetched because URL is blocked: Requests to the local network are not allowed`,
			hint: "GitLab refuses the pipeline: Remote file could not be fetched because URL is blocked: Requests to the local network are not allowed!",
		},
		{
			name: "a failure the port did not classify",
			err:  &resolve.RemoteError{Failure: resolve.RemoteFailureUnknown, Attempts: 1},
			msg:  `remote file "` + remoteURL + `" could not be fetched`,
		},
		{
			name: "an error that is not a RemoteError",
			err:  cause,
			msg:  `remote file "` + remoteURL + `" could not be fetched: zzz cause`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := remoteOf(t, map[string]fakeAnswer{remoteURL: {err: tt.err}})
			src := "include:\n  - remote: " + remoteURL + "\n"

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Remote: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.remote" {
				t.Errorf("code = %q, want inc.remote", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			if got.Pos.File != rootFile || got.Pos.Line != 2 {
				t.Fatalf("position = %+v, want line 2 of %s", got.Pos, rootFile)
			}
			if line := strings.Split(src, "\n")[got.Pos.Line-1]; !strings.HasPrefix(line[got.Pos.Col-1:], "remote:") {
				t.Errorf("column %d of %q does not stand on the remote key", got.Pos.Col, line)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none after a failure", names(res))
			}
		})
	}
}

func TestIncludeRemoteReportsWhatIsNotAYAMLFile(t *testing.T) {
	t.Parallel()

	const noExtension = "GitLab refuses the pipeline: Included file `"
	const empty = " is empty or does not exist!"
	tests := []struct {
		name string
		url  string
		body string
		code string
		msg  string
		hint string
		asks int
	}{
		{
			name: "an empty body",
			url:  remoteURL,
			code: "inc.remote",
			msg:  `remote file "` + remoteURL + `" is empty`,
			hint: "GitLab refuses the pipeline: Included file `" + remoteURL + "`" + empty,
			asks: 1,
		},
		{
			name: "a body of whitespace only",
			url:  remoteURL,
			body: " \t\n\r\n",
			code: "inc.remote",
			msg:  `remote file "` + remoteURL + `" is empty`,
			hint: "GitLab refuses the pipeline: Included file `" + remoteURL + "`" + empty,
			asks: 1,
		},
		{
			name: "a body of comments only",
			url:  remoteURL,
			body: "# zzz\n",
			code: "cfg.schema",
			msg:  `included file "` + remoteURL + `" holds no document: every document in it is blank`,
			hint: "GitLab refuses the pipeline: Included file `" + remoteURL + "` does not have valid YAML syntax!",
			asks: 1,
		},
		{
			name: "a query after the extension",
			url:  "https://zzz.example/a.yml?x=1",
			code: "inc.remote",
			msg:  `remote file "https://zzz.example/a.yml?x=1" does not have a .yml or .yaml extension`,
			hint: noExtension + "https://zzz.example/a.yml?x=1` does not have YAML extension!",
		},
		{
			name: "a fragment after the extension",
			url:  "https://zzz.example/a.yml#top",
			code: "inc.remote",
			msg:  `remote file "https://zzz.example/a.yml#top" does not have a .yml or .yaml extension`,
			hint: noExtension + "https://zzz.example/a.yml#top` does not have YAML extension!",
		},
		{
			name: "no extension at all",
			url:  "https://zzz.example/ci",
			code: "inc.remote",
			msg:  `remote file "https://zzz.example/ci" does not have a .yml or .yaml extension`,
			hint: noExtension + "https://zzz.example/ci` does not have YAML extension!",
		},
		{
			name: "a bad extension wins over an unusable address",
			url:  "ftp://zzz.example/a.txt",
			code: "inc.remote",
			msg:  `remote file "ftp://zzz.example/a.txt" does not have a .yml or .yaml extension`,
			hint: noExtension + "ftp://zzz.example/a.txt` does not have YAML extension!",
		},
		{
			name: "a YAML name with an unusable address keeps inc.form",
			url:  "ftp://zzz.example/a.yml",
			code: "inc.form",
		},
		{
			name: "a body that is not YAML",
			url:  remoteURL,
			body: "zzz:\n  script: [unclosed\n",
			code: "cfg.yaml",
			asks: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := remoteOf(t, map[string]fakeAnswer{tt.url: {body: tt.body}})

			_, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: '"+tt.url+"'\n", includeOptions{Remote: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != tt.code {
				t.Errorf("code = %q, want %q (message %q)", got.Code, tt.code, got.Msg)
			}
			if tt.msg != "" && got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if tt.hint != "" && got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			if len(port.asked) != tt.asks {
				t.Errorf("port asked %d times (%v), want %d", len(port.asked), port.asked, tt.asks)
			}
		})
	}
}

func TestIncludeRemoteFileResolvesItsOwnLocalFromTheRepositoryRoot(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/zzz.yml": "zzz_local:\n  script: echo local\n"})
	port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: "include:\n  - local: /ci/zzz.yml\nzzz_remote:\n  script: echo remote\n"}})

	res, diags := runWith(t, root, rootFile, "include:\n  - remote: "+remoteURL+"\n", includeOptions{Remote: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{"ci/zzz.yml", remoteURL}, names(res)); diff != "" {
		t.Errorf("fetched files (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"zzz_local", "zzz_remote"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
}

func TestIncludeRemoteNestedFileSeesNoVariables(t *testing.T) {
	t.Parallel()

	const nested = "https://zzz.example/$ZZZ_DIR/b.yml"
	const expanded = "https://zzz.example//b.yml"
	port := remoteOf(t, map[string]fakeAnswer{
		remoteURL: {body: "include:\n  - remote: '" + nested + "'\n"},
		expanded:  {body: "zzz_b:\n  script: echo b\n"},
	})
	v := newIncludeVars(predefined("ZZZ_DIR", "dir"))

	res, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: "+remoteURL+"\n",
		includeOptions{Remote: port, Variables: v.producer()})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{remoteURL, expanded}, port.asked); diff != "" {
		t.Errorf("URLs asked (-want +got):\n%s", diff)
	}
	if len(res.Files) != 2 {
		t.Errorf("files = %v, want both remote files", names(res))
	}
}

func TestIncludeRemoteWarnsWhereARedirectLeavesTheHost(t *testing.T) {
	t.Parallel()

	const body = "zzz_job:\n  script: echo zzz\n"
	https := func(host string) resolve.RemoteHop { return resolve.RemoteHop{Scheme: "https", Host: host} }
	http := func(host string) resolve.RemoteHop { return resolve.RemoteHop{Scheme: "http", Host: host} }
	tests := []struct {
		name string
		hops []resolve.RemoteHop
		want string
	}{
		{"another host", []resolve.RemoteHop{https("a.example"), https("b.example")}, "redirects to another host: a.example -> b.example"},
		{"a downgrade on the same host", []resolve.RemoteHop{https("a.example"), http("a.example")}, "redirects from https to http: https://a.example -> http://a.example"},
		{"both at once", []resolve.RemoteHop{https("a.example"), http("b.example")}, "redirects to another host and from https to http: https://a.example -> http://b.example"},
		{"there and back", []resolve.RemoteHop{https("a.example"), https("b.example"), https("a.example")}, "redirects to another host: a.example -> b.example -> a.example"},
		{"several changes", []resolve.RemoteHop{https("a.example"), https("b.example"), https("c.example"), https("d.example")}, "redirects to another host: a.example -> b.example -> c.example -> d.example"},
		{"another host after a same-host hop", []resolve.RemoteHop{https("a.example"), https("a.example"), https("b.example")}, "redirects to another host: a.example -> a.example -> b.example"},
		{"no redirect", []resolve.RemoteHop{https("a.example")}, ""},
		{"only the port changed", []resolve.RemoteHop{https("a.example"), https("a.example")}, ""},
		{"an upgrade on the same host", []resolve.RemoteHop{http("a.example"), https("a.example")}, ""},
		{"plain http throughout", []resolve.RemoteHop{http("a.example"), http("a.example")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: body, hops: tt.hops}})
			src := "include:\n  - remote: " + remoteURL + "\n"

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Remote: port})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no blocking diagnostics: a redirect is followed", diags)
			}
			if diff := cmp.Diff([]string{remoteURL}, names(res)); diff != "" {
				t.Errorf("merged files (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{"zzz_job"}, keysOf(t, res.Body)); diff != "" {
				t.Errorf("merged keys (-want +got):\n%s", diff)
			}
			if tt.want == "" {
				if res.Warnings.Len() != 0 {
					t.Fatalf("warnings = %v, want none", res.Warnings)
				}

				return
			}
			if res.Warnings.Len() != 1 {
				t.Fatalf("warnings = %v, want exactly one", res.Warnings)
			}
			got := res.Warnings.Errs[0]
			if got.Code != "inc.remote" {
				t.Errorf("code = %q, want inc.remote", got.Code)
			}
			if !strings.Contains(got.Msg, remoteURL) || !strings.HasSuffix(got.Msg, " "+tt.want) {
				t.Errorf("message = %q, want the address and the suffix %q", got.Msg, tt.want)
			}
			if got.Pos.File != rootFile || got.Pos.Line != 2 {
				t.Fatalf("position = %+v, want line 2 of %s", got.Pos, rootFile)
			}
			if line := strings.Split(src, "\n")[got.Pos.Line-1]; !strings.HasPrefix(line[got.Pos.Col-1:], "remote:") {
				t.Errorf("column %d of %q does not stand on the remote key", got.Pos.Col, line)
			}
		})
	}
}

func TestIncludeRemoteWarnsOncePerFetchedFile(t *testing.T) {
	t.Parallel()

	const other = "https://zzz.example/ci/b.yml"
	hops := []resolve.RemoteHop{{Scheme: "https", Host: "a.example"}, {Scheme: "https", Host: "b.example"}}
	port := remoteOf(t, map[string]fakeAnswer{
		remoteURL: {body: "zzz_a:\n  script: echo zzz\n", hops: hops},
		other:     {body: "zzz_b:\n  script: echo zzz\n"},
	})
	src := "include:\n  - remote: " + remoteURL + "\n  - remote: " + other + "\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Remote: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
	}
	if res.Warnings.Len() != 1 {
		t.Fatalf("warnings = %v, want one: only the redirected file warns", res.Warnings)
	}
	if got := res.Warnings.Errs[0]; got.Pos.Line != 2 || !strings.Contains(got.Msg, remoteURL) {
		t.Errorf("warning %q at line %d, want the one of the first entry", got.Msg, got.Pos.Line)
	}
}

func TestIncludeRemoteNeverPrintsAMaskedValueOfTheAddress(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-zzz"
	const written = "https://zzz.example/$SEC/a.yml"
	const raw = "https://zzz.example/" + secret + "/a.yml"
	const shown = "https://zzz.example/[MASKED]/a.yml"
	defs := []vars.Var{{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret}}

	tests := []struct {
		name   string
		answer fakeAnswer
		code   string
	}{
		{"a fetched file", fakeAnswer{body: "zzz_job:\n  script: echo zzz\n"}, ""},
		{"a redirected file", fakeAnswer{body: "zzz_job:\n  script: echo zzz\n", hops: []resolve.RemoteHop{{Scheme: "https", Host: "a.example"}, {Scheme: "http", Host: "b.example"}}}, ""},
		{"a failure that quotes the address", fakeAnswer{err: &resolve.RemoteError{Failure: resolve.RemoteSocket, Attempts: 3, Err: errors.New("dial " + raw)}}, "inc.remote"},
		{"an unclassified error that quotes the address", fakeAnswer{err: errors.New("get " + raw)}, "inc.remote"},
		{"an HTTP status", fakeAnswer{err: &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 404, Attempts: 1}}, "inc.remote"},
		{"an empty body", fakeAnswer{}, "inc.remote"},
		{"a broken body", fakeAnswer{body: "zzz: [unclosed\n"}, "cfg.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := remoteOf(t, map[string]fakeAnswer{raw: tt.answer})
			sink := provenance.NewBuilder()
			v := newIncludeVars(defs...)

			res, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: "+written+"\n",
				includeOptions{Remote: port, Variables: v.producer(), Sink: sink})

			if diff := cmp.Diff([]string{raw}, port.asked); diff != "" {
				t.Fatalf("the port must receive the expanded address, which proves the marker is in play (-want +got):\n%s", diff)
			}
			var seen []string
			for _, e := range diags.Errs {
				seen = append(seen, e.Code, e.Msg, e.Hint, e.Pos.File)
			}
			for _, f := range res.Files {
				seen = append(seen, f.Name, f.IncludedAt.File)
			}
			for _, e := range sink.Entries() {
				seen = append(seen, e.Key, e.Origin.Position.File)
			}
			for _, w := range res.Warnings.Errs {
				seen = append(seen, w.Msg, w.Hint, w.Pos.File)
			}
			for _, text := range seen {
				if strings.Contains(text, secret) {
					t.Errorf("%q holds the masked value", text)
				}
			}
			if tt.code == "" {
				if diff := cmp.Diff([]string{shown}, names(res)); diff != "" {
					t.Errorf("file names (-want +got):\n%s", diff)
				}

				return
			}
			if got := codesOf(diags); len(got) != 1 || got[0] != tt.code {
				t.Fatalf("codes = %v, want [%s]", got, tt.code)
			}
		})
	}
}

func TestIncludeRemoteCountsADuplicateAddressInTheLimit(t *testing.T) {
	t.Parallel()

	port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: "zzz_job:\n  script: echo zzz\n"}})
	src := "include:\n  - remote: " + remoteURL + "\n  - remote: " + remoteURL + "\n  - remote: " + remoteURL + "\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Remote: port, MaxIncludes: 2})

	if got := codesOf(diags); len(got) != 1 || got[0] != "inc.limits" {
		t.Fatalf("codes = %v, want [inc.limits]; the third entry is include 3 of 2 however it repeats the first", got)
	}
	if !res.Refused {
		t.Errorf("Refused = false, want the pipeline refused as GitLab refuses it")
	}
	if len(port.asked) > 2 {
		t.Errorf("port asked %d times (%v), want at most 2: nothing past the limit is fetched", len(port.asked), port.asked)
	}
}

func TestIncludeWithoutAPortSkipsAndMasksTheTarget(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-zzz"
	defs := []vars.Var{{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret}}
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"a remote", "include:\n  - remote: https://zzz.example/$SEC/a.yml\n", `include: remote is not fetched in this release; the pipeline is resolved without "https://zzz.example/[MASKED]/a.yml"`},
		{"a project", "include:\n  - project: g/$SEC\n    file: /a.yml\n", `include: project "g/[MASKED]" is not fetched: gitlab.url is not set; the pipeline is resolved without "a.yml"`},
		{"a template", "include:\n  - template: $SEC.gitlab-ci.yml\n", `include: template is not fetched in this release; the pipeline is resolved without "[MASKED].gitlab-ci.yml"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			v := newIncludeVars(defs...)

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, includeOptions{Variables: v.producer()})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
			}
			if res.Warnings.Len() != 1 {
				t.Fatalf("warnings = %v, want one", res.Warnings)
			}
			got := res.Warnings.Errs[0]
			if got.Code != "inc.skipped" {
				t.Errorf("code = %q, want inc.skipped", got.Code)
			}
			if got.Msg != tt.want {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.want)
			}
		})
	}
}

func TestIncludeRemoteIsSkippedOnlyWithoutAPort(t *testing.T) {
	t.Parallel()

	src := "include:\n  - remote: " + remoteURL + "\n"
	port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: "zzz_job:\n  script: echo zzz\n"}})

	without, _ := runWith(t, repo(t, nil), rootFile, src, includeOptions{})
	with, _ := runWith(t, repo(t, nil), rootFile, src, includeOptions{Remote: port})

	if without.Warnings.Len() != 1 || len(without.Files) != 0 {
		t.Errorf("without a port: warnings %v, files %v, want one skip and no file", without.Warnings, names(without))
	}
	if with.Warnings.Len() != 0 || len(with.Files) != 1 {
		t.Errorf("with a port: warnings %v, files %v, want no skip and one file", with.Warnings, names(with))
	}
}

type ctxKey struct{}

type ctxRemote struct {
	got any
}

func (c *ctxRemote) Get(ctx context.Context, _ resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	c.got = ctx.Value(ctxKey{})

	return resolve.RemoteResponse{
		Body: []byte("zzz_job:\n  script: echo zzz\n"),
		Hops: []resolve.RemoteHop{{Scheme: "https", Host: "zzz.example"}},
	}, nil
}

func TestIncludeRemoteHandsThePhaseContextToThePort(t *testing.T) {
	t.Parallel()

	port := &ctxRemote{}
	parsed, diags := resolve.Parse(rootFile, []byte("include:\n  - remote: "+remoteURL+"\n"))
	if !diags.IsEmpty() {
		t.Fatalf("Parse = %v", diags)
	}
	st := stateOver(rootFile, parsed.Body, nil)
	ph := resolve.NewIncludePhase(resolve.NewLocalLoader(repo(t, nil)), nil, resolve.IncludeVariables{}, resolve.WithRemote(port))

	out := ph.Run(context.WithValue(context.Background(), ctxKey{}, "zzz-marker"), st)

	if !out.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", out)
	}
	if port.got != "zzz-marker" {
		t.Errorf("the port saw context value %v, want the one the phase was run with", port.got)
	}
}
