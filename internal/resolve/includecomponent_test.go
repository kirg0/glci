package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const zzzFQDN = "gitlab.zzz.example"

var errNoFile = &resolve.ProjectError{Failure: resolve.ProjectFileMissing}

func componentSrc(address string) string {
	return "include:\n  - component: " + address + "\n"
}

func TestIncludeComponentIsSkippedWithoutAPortOrAnFQDN(t *testing.T) {
	t.Parallel()

	const address = zzzFQDN + "/g/p/scan@1.0.0"
	tests := []struct {
		name string
		opts func(port resolve.Project) includeOptions
	}{
		{"no port", func(resolve.Project) includeOptions { return includeOptions{FQDN: zzzFQDN} }},
		{"no fqdn", func(p resolve.Project) includeOptions { return includeOptions{Project: p} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, nil)

			res, diags := runWith(t, repo(t, nil), rootFile, componentSrc(address), tt.opts(port))

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
			}
			if got := codesOf(res.Warnings); !slices.Equal(got, []string{"inc.skipped"}) {
				t.Errorf("warning codes = %v, want [inc.skipped]", got)
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want no request", port.asked)
			}
		})
	}
}

func TestIncludeComponentRefusesAnAddressOutsideTheInstance(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		address string
	}{
		{"another host", "other.example/g/p/scan@1.0.0"},
		{"a host the instance is only a prefix of", zzzFQDN + ".evil/g/p/scan@1.0.0"},
		{"a host the instance is a suffix of", "evil." + zzzFQDN + "/g/p/scan@1.0.0"},
		{"no path after the host", zzzFQDN + "@1.0.0"},
		{"a name straight after the host", zzzFQDN + "/scan@1.0.0"},
		{"no host at all", "g/p/scan@1.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, nil)

			_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(tt.address), includeOptions{Project: port, FQDN: zzzFQDN})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.component" {
				t.Errorf("code = %q, want inc.component", got.Code)
			}
			if want := "Component '" + tt.address + "' - the component path is not supported"; got.Msg != want {
				t.Errorf("message = %q\nwant      %q", got.Msg, want)
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want no request: the address is refused before it", port.asked)
			}
		})
	}
}

func TestIncludeComponentAsksTheProjectAndTheFileTheAddressNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		address string
		want    resolve.ProjectRequest
	}{
		{"a project of three segments", zzzFQDN + "/group/sub/proj/scan@1.0.0", projectReq("group/sub/proj", "1.0.0", "templates/scan.yml")},
		{"a project of one segment", zzzFQDN + "/grp/scan@1.0.0", projectReq("grp", "1.0.0", "templates/scan.yml")},
		{"a v prefix is kept", zzzFQDN + "/g/p/scan@v1.2.3", projectReq("g/p", "v1.2.3", "templates/scan.yml")},
		{"a v prefix of a short version is kept", zzzFQDN + "/g/p/scan@v1", projectReq("g/p", "v1", "templates/scan.yml")},
		{"a branch", zzzFQDN + "/g/p/scan@main", projectReq("g/p", "main", "templates/scan.yml")},
		{"a commit", zzzFQDN + "/g/p/scan@" + zzzSHA, projectReq("g/p", zzzSHA, "templates/scan.yml")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{tt.want: {body: "zzz_job:\n  script: [echo zzz]\n", sha: zzzSHA}})

			res, diags := runWith(t, repo(t, nil), rootFile, componentSrc(tt.address), includeOptions{Project: port, FQDN: zzzFQDN})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if len(port.asked) == 0 || port.asked[0] != tt.want {
				t.Errorf("first request = %v, want %+v", port.asked, tt.want)
			}
			if !res.Warnings.IsEmpty() {
				t.Errorf("warnings = %v, want none", res.Warnings)
			}
			if got := keysOf(t, res.Body); !slices.Contains(got, "zzz_job") {
				t.Errorf("merged keys = %v, want the job of the component in them", got)
			}
		})
	}
}

func TestIncludeComponentSkipsAVersionItCannotResolve(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"~latest", "1", "1.2"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, nil)

			res, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/g/p/scan@"+version), includeOptions{Project: port, FQDN: zzzFQDN})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
			}
			if got := codesOf(res.Warnings); !slices.Equal(got, []string{"inc.skipped"}) {
				t.Errorf("warning codes = %v, want [inc.skipped]", got)
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want no request", port.asked)
			}
		})
	}
}

func TestIncludeComponentPrefersTheSingleFileOverTheDirectoryForm(t *testing.T) {
	t.Parallel()

	single := projectReq("g/p", "1.0.0", "templates/scan.yml")
	dir := projectReq("g/p", "1.0.0", "templates/scan/template.yml")
	tests := []struct {
		name    string
		answers map[resolve.ProjectRequest]projectAnswer
		want    string
	}{
		{
			name: "both files exist",
			answers: map[resolve.ProjectRequest]projectAnswer{
				single: {body: "zzz_single:\n  script: [echo zzz]\n", sha: zzzSHA},
				dir:    {body: "zzz_dir:\n  script: [echo zzz]\n", sha: zzzSHA},
			},
			want: "zzz_single",
		},
		{
			name: "only the directory form exists",
			answers: map[resolve.ProjectRequest]projectAnswer{
				single: {err: errNoFile},
				dir:    {body: "zzz_dir:\n  script: [echo zzz]\n", sha: zzzSHA},
			},
			want: "zzz_dir",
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
			got := keysOf(t, res.Body)
			if !slices.Contains(got, tt.want) {
				t.Errorf("merged keys = %v, want %s in them", got, tt.want)
			}
			for _, k := range got {
				if strings.HasPrefix(k, "zzz_") && k != tt.want {
					t.Errorf("merged keys = %v, want only %s of the two files", got, tt.want)
				}
			}
			if len(port.asked) == 0 || port.asked[0] != single {
				t.Errorf("requests = %v, want the single file asked first", port.asked)
			}
		})
	}
}

func TestIncludeComponentReportsEveryFailure(t *testing.T) {
	t.Parallel()

	const address = zzzFQDN + "/g/p/scan@1.0.0"
	const prefix = "Component '" + address + "' - "
	tests := []struct {
		name string
		err  error
		msg  string
	}{
		{"a project that does not exist", &resolve.ProjectError{Failure: resolve.ProjectNotFound}, prefix + "content not found"},
		{"a ref that does not exist", &resolve.ProjectError{Failure: resolve.ProjectRefMissing}, prefix + "content not found"},
		{"no file in either form", errNoFile, prefix + "content not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "1.0.0", "templates/scan.yml"):          {err: tt.err},
				projectReq("g/p", "1.0.0", "templates/scan/template.yml"): {err: tt.err},
			})

			_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(address), includeOptions{Project: port, FQDN: zzzFQDN})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.component" {
				t.Errorf("code = %q, want inc.component", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
		})
	}
}

func TestIncludeComponentNeverSendsOrPrintsAMaskedValue(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-zzz"
	defs := []vars.Var{{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret}}
	port := projectOf(t, nil)
	v := newIncludeVars(defs...)

	res, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/g/p-$SEC/scan@1.0.0"),
		includeOptions{Project: port, FQDN: zzzFQDN, Variables: v.producer()})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Code != "inc.component" {
		t.Errorf("code = %q, want inc.component", got.Code)
	}
	for _, field := range []string{got.Msg, got.Hint} {
		if strings.Contains(field, secret) {
			t.Errorf("%q holds the masked value", field)
		}
	}
	if !strings.Contains(got.Msg, "[MASKED]") {
		t.Errorf("message %q holds no mask: the value has to be replaced, not dropped", got.Msg)
	}
	if len(port.asked) != 0 {
		t.Errorf("port asked %v, want no request: a masked value does not leave the project", port.asked)
	}
	for _, f := range names(res) {
		if strings.Contains(f, secret) {
			t.Errorf("file name %q holds the masked value", f)
		}
	}
}

func TestIncludeComponentMergesAsTheSameFileThroughLocal(t *testing.T) {
	t.Parallel()

	const content = "zzz_included:\n  script: [echo zzz]\n"
	const rootBody = "zzz_root:\n  script: [echo zzz]\n"

	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "1.0.0", "templates/scan.yml"): {body: content, sha: zzzSHA}})
	viaComponent, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/g/p/scan@1.0.0")+rootBody, includeOptions{Project: port, FQDN: zzzFQDN})
	if !diags.IsEmpty() {
		t.Fatalf("through component: phase 3 = %v, want no diagnostics", diags)
	}
	viaLocal, diags := runWith(t, repo(t, map[string]string{"ci/a.yml": content}), rootFile, "include:\n  - local: ci/a.yml\n"+rootBody, includeOptions{})
	if !diags.IsEmpty() {
		t.Fatalf("through local: phase 3 = %v, want no diagnostics", diags)
	}

	if diff := cmp.Diff(keysOf(t, viaLocal.Body), keysOf(t, viaComponent.Body)); diff != "" {
		t.Errorf("merged keys through local against the same file through component (-local +component):\n%s", diff)
	}
}

func TestIncludeComponentInputsReachTheSpecHeaderOfTheFile(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    stage:\n      options: [test, build]\n---\na:\n  stage: $[[ inputs.stage ]]\n"
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "1.0.0", "templates/scan.yml"): {body: body, sha: zzzSHA}})
	src := "include:\n  - component: " + zzzFQDN + "/g/p/scan@1.0.0\n    inputs:\n      stage: build\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port, FQDN: zzzFQDN})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics: build is among the options", messages(diags))
	}
	if len(res.Files) != 1 {
		t.Fatalf("fetched %v, want one file", names(res))
	}
	if diff := cmp.Diff(map[string]any{"stage": "build"}, resolve.IncludeInputs(res.Files[0]).Values); diff != "" {
		t.Errorf("the inputs the file received (-want +got):\n%s", diff)
	}
}

func TestIncludeComponentRefusesWithoutAskingThePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		address string
		msg     string
	}{
		{"an empty ref", zzzFQDN + "/g/p/scan@", "Component '" + zzzFQDN + "/g/p/scan@' - content not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, nil)

			_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(tt.address), includeOptions{Project: port, FQDN: zzzFQDN})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			if got := diags.Errs[0]; got.Code != "inc.component" || got.Msg != tt.msg {
				t.Errorf("diagnostic = %q %q, want inc.component %q", got.Code, got.Msg, tt.msg)
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want no request", port.asked)
			}
		})
	}
}

func TestIncludeComponentRefusesADotSegmentBeforeAskingThePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		address string
	}{
		{"a .. in the project", zzzFQDN + "/g/../p/scan@1.0.0"},
		{"a . in the project", zzzFQDN + "/g/./p/scan@1.0.0"},
		{"a .. as the ref", zzzFQDN + "/g/p/scan@.."},
		{"a . as the ref", zzzFQDN + "/g/p/scan@."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, nil)

			_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(tt.address), includeOptions{Project: port, FQDN: zzzFQDN})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			if got := diags.Errs[0].Code; got != "inc.component" {
				t.Errorf("code = %q, want inc.component", got)
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want no request: a dot segment is never sent", port.asked)
			}
		})
	}
}

func TestIncludeComponentRefusesAnEmptyBodyWithTheClassOfTheServerError(t *testing.T) {
	t.Parallel()

	const address = zzzFQDN + "/g/p/scan@1.0.0"
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "1.0.0", "templates/scan.yml"): {body: "", sha: zzzSHA},
	})

	_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(address), includeOptions{Project: port, FQDN: zzzFQDN})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Code != "inc.component" {
		t.Errorf("code = %q, want inc.component", got.Code)
	}
	if prefix := `include: component "` + address + `": the component file `; !strings.HasPrefix(got.Msg, prefix) || !strings.HasSuffix(got.Msg, " is empty") {
		t.Errorf("message = %q, want it to be %q<file> is empty", got.Msg, prefix)
	}
	if want := "GitLab refuses the pipeline: Gitlab::Ci::Config::External::Processor::IncludeError"; got.Hint != want {
		t.Errorf("hint = %q, want %q", got.Hint, want)
	}
}

func TestIncludeComponentRefusesSpecIncludeInTheBody(t *testing.T) {
	t.Parallel()

	const address = zzzFQDN + "/g/p/scan@1.0.0"
	const tail = "---\nzzz_job:\n  script: [echo zzz]\n"
	tests := []struct {
		name    string
		body    string
		refused bool
	}{
		{"a list of files", "spec:\n  include: [other.yml]\n" + tail, true},
		{"a null value", "spec:\n  include:\n" + tail, true},
		{"an explicit null", "spec:\n  include: null\n" + tail, true},
		{"inputs without include", "spec:\n  inputs:\n    zzz:\n      default: x\n" + tail, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "1.0.0", "templates/scan.yml"): {body: tt.body, sha: zzzSHA},
			})

			_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(address), includeOptions{Project: port, FQDN: zzzFQDN})

			if !tt.refused {
				if !diags.IsEmpty() {
					t.Errorf("phase 3 = %v, want no diagnostics: a header without spec:include is accepted", diags)
				}

				return
			}
			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.component" {
				t.Errorf("code = %q, want inc.component", got.Code)
			}
			if want := "Component `" + address + "` cannot use `spec:include`. This keyword is not supported in components"; got.Msg != want {
				t.Errorf("message = %q\nwant      %q", got.Msg, want)
			}
		})
	}
}

func TestIncludeComponentWarnsWhenTheStoreIsClosed(t *testing.T) {
	t.Parallel()

	closed := &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "1.0.0", "templates/scan.yml"): {err: closed},
	})

	res, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/g/p/scan@1.0.0"), includeOptions{Project: port, FQDN: zzzFQDN})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
	}
	if got := codesOf(res.Warnings); !slices.Equal(got, []string{"inc.skipped"}) {
		t.Errorf("warning codes = %v, want [inc.skipped]", got)
	}
}

func TestIncludeComponentAsksTheProjectInLowerCase(t *testing.T) {
	t.Parallel()

	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("grp/proj", "1.0.0", "templates/scan.yml"): {body: "zzz_job:\n  script: [echo zzz]\n", sha: zzzSHA},
	})

	_, diags := runWith(t, repo(t, nil), rootFile, componentSrc(zzzFQDN+"/Grp/PROJ/scan@1.0.0"), includeOptions{Project: port, FQDN: zzzFQDN})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if len(port.asked) != 1 {
		t.Errorf("port asked %v, want exactly the lower-case project", port.asked)
	}
}
