package resolve_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
)

const zzzRefusal = "GitLab refuses the pipeline: "

func hints(list errs.List) []string {
	out := []string{}
	for _, e := range list.Errs {
		out = append(out, e.Hint)
	}

	return out
}

func oracleCaseFile(t *testing.T, name string, elem ...string) string {
	t.Helper()

	path := filepath.Join(append([]string{"..", "..", "testdata", "resolve", name}, elem...)...)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	return string(data)
}

func lastOracleError(t *testing.T, name string) string {
	t.Helper()

	var oracle struct {
		Signature struct {
			Instance struct {
				Version string `json:"version"`
			} `json:"instance"`
		} `json:"signature"`
		Simulated struct {
			Errors []string `json:"errors"`
		} `json:"simulated"`
	}
	if err := json.Unmarshal([]byte(oracleCaseFile(t, name, "oracle-errors.json")), &oracle); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if !includeInstanceSigned(t, oracle.Signature.Instance.Version) {
		t.Skipf("oracle of %s is of another instance, %s", name, oracle.Signature.Instance.Version)
	}
	if len(oracle.Simulated.Errors) == 0 {
		t.Fatalf("%s: the oracle refuses nothing", name)
	}

	return oracle.Simulated.Errors[len(oracle.Simulated.Errors)-1]
}

func TestIncludeHintNamesTheFileAsTheOracleDoes(t *testing.T) {
	t.Parallel()

	local := func(files ...string) func(*testing.T, string) (map[string]string, includeOptions) {
		return func(t *testing.T, name string) (map[string]string, includeOptions) {
			placed := map[string]string{}
			for _, f := range files {
				placed["cases/"+name+"/"+f] = oracleCaseFile(t, name, "input", f)
			}

			return placed, includeOptions{}
		}
	}
	tests := []struct {
		name  string
		setup func(*testing.T, string) (map[string]string, includeOptions)
	}{
		{"inc.local-date", local("part.yml")},
		{"inc.local-time", local("part.yml")},
		{"inc.local-date-nested", local("part.yml", "deep.yml")},
		{"inc.local-tag-class", local("part.yml")},
		{"inc.local-bad-float", local("part.yml")},
		{"inc.local-root-yes", local("part.yml")},
		{"inc.project-date", func(t *testing.T, name string) (map[string]string, includeOptions) {
			return nil, includeOptions{Project: projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("root/glci-oracle", "oracle", "cases/inc.project-date/part.yml"): {body: oracleCaseFile(t, name, "input", "part.yml"), sha: zzzSHA},
			})}
		}},
		{"inc.remote-date", func(t *testing.T, name string) (map[string]string, includeOptions) {
			return nil, includeOptions{Remote: remoteOf(t, map[string]fakeAnswer{
				"http://host.docker.internal:18080/remote/part.yml": {body: oracleCaseFile(t, name, "input", "remote", "part.yml")},
			})}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := zzzRefusal + lastOracleError(t, tt.name)
			files, opts := tt.setup(t, tt.name)

			_, diags := runWith(t, repo(t, files), rootFile, oracleCaseFile(t, tt.name, "input", ".gitlab-ci.yml"), opts)

			if diff := cmp.Diff([]string{want}, hints(diags)); diff != "" {
				t.Errorf("hints (-oracle +glci):\n%s\ndiagnostics: %v", diff, diags)
			}
		})
	}
}

// No oracle for the template and component places: they follow the decision of tail 221 alone
func TestIncludeHintPlaceWithoutAnOracle(t *testing.T) {
	t.Parallel()

	const (
		date      = "zzz_job:\n  script: [echo]\n  variables: {D: 2026-01-02}\n"
		dateError = "Tried to load unspecified class: Date"
	)
	tests := []struct {
		why   string
		src   string
		files map[string]string
		opts  func(*testing.T) includeOptions
		want  []string
	}{
		{why: "a template is named as written",
			src: "include:\n  - template: Zzz/Date.gitlab-ci.yml\n",
			opts: func(t *testing.T) includeOptions {
				return includeOptions{Target: v1811(), Template: templatesOf(t, map[templateKey]templateAnswer{
					{"Zzz/Date.gitlab-ci.yml", v1811().Version.String()}: {body: date},
				})}
			},
			want: []string{zzzRefusal + "`Zzz/Date.gitlab-ci.yml`: " + dateError}},
		{why: "a component is named by its address",
			src: componentSrc(zzzFQDN + "/g/p/scan@1.0.0"),
			opts: func(t *testing.T) includeOptions {
				return includeOptions{FQDN: zzzFQDN, Project: projectOf(t, map[resolve.ProjectRequest]projectAnswer{
					projectReq("g/p", "1.0.0", "templates/scan.yml"): {body: date, sha: zzzSHA},
				})}
			},
			want: []string{zzzRefusal + "`" + zzzFQDN + "/g/p/scan@1.0.0`: " + dateError}},
		{why: "a local path loses its leading slash",
			src:   "include:\n  - local: /zzz/part.yml\n",
			files: map[string]string{"zzz/part.yml": date},
			want:  []string{zzzRefusal + "`zzz/part.yml`: " + dateError}},
		{why: "a syntax error of the parser is glci's own text and gets no hint",
			src:   "include:\n  - local: zzz.yml\n",
			files: map[string]string{"zzz.yml": "a: [\n"},
			want:  []string{""}},
	}
	for _, tt := range tests {
		t.Run(tt.why, func(t *testing.T) {
			t.Parallel()

			var opts includeOptions
			if tt.opts != nil {
				opts = tt.opts(t)
			}

			_, diags := runWith(t, repo(t, tt.files), rootFile, tt.src, opts)

			if diff := cmp.Diff(tt.want, hints(diags)); diff != "" {
				t.Errorf("%s: hints (-want +got):\n%s\ndiagnostics: %v", tt.why, diff, diags)
			}
		})
	}
}

func TestIncludeHintPlaceMasksAsTheServerDoes(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - local: $DIR/part.yml\n"
	root := repo(t, map[string]string{"s3cr3tvalue/part.yml": "a: 2026-01-02\n"})

	for _, tt := range []struct {
		why    string
		masked bool
		want   string
	}{
		{"control: a plain value is printed", false, "s3cr3tvalue"},
		{"a masked value of eleven bytes", true, "[MASKED]xxx"},
	} {
		t.Run(tt.why, func(t *testing.T) {
			t.Parallel()

			def := predefined("DIR", "s3cr3tvalue")
			def.Masked = tt.masked

			_, diags := runVars(t, root, src, newIncludeVars(def), false)

			want := []string{zzzRefusal + "`" + tt.want + "/part.yml`: Tried to load unspecified class: Date"}
			if diff := cmp.Diff(want, hints(diags)); diff != "" {
				t.Errorf("%s: hints (-want +got):\n%s\ndiagnostics: %v", tt.why, diff, diags)
			}
		})
	}
}

func TestARootFileRefusedByPsychGetsNoHint(t *testing.T) {
	t.Parallel()

	st, _ := resolveYAMLCase(t, []byte("job:\n  script: [echo]\n  variables: {D: 2026-01-02}\n"))

	if len(st.Diag.Errs) != 1 {
		t.Fatalf("diagnostics = %v, want one", st.Diag)
	}
	d := st.Diag.Errs[0]
	if d.Msg != "Tried to load unspecified class: Date" || d.Hint != "" {
		t.Errorf("msg %q, hint %q: the server names no file for the root", d.Msg, d.Hint)
	}
}

func TestSymbolKeysNameWhatTheirTextNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		why, src string
		want     []string
	}{
		{"extends finds a base written :base",
			":.base:\n  :script: [echo]\nzzz_job:\n  :extends: .base\n",
			[]string{"/.base/script/0 = string echo", "/zzz_job/extends = string .base", "/zzz_job/script/0 = string echo"}},
		{"<< brings :a over a written before it, one key",
			".h: &h\n  :a: x\nzzz_job:\n  script: [echo]\n  variables:\n    a: y\n    <<: *h\n",
			[]string{"/.h/a = string x", "/zzz_job/script/0 = string echo", "/zzz_job/variables/a = string x"}},
		{"a written after << overrides :a",
			".h: &h\n  :a: x\nzzz_job:\n  script: [echo]\n  variables:\n    <<: *h\n    a: y\n",
			[]string{"/.h/a = string x", "/zzz_job/script/0 = string echo", "/zzz_job/variables/a = string y"}},
		{"extends merges :a and a into one key",
			".base:\n  variables:\n    :a: x\nzzz_job:\n  extends: .base\n  script: [echo]\n  variables:\n    a: y\n",
			[]string{"/.base/variables/a = string x", "/zzz_job/extends = string .base", "/zzz_job/script/0 = string echo", "/zzz_job/variables/a = string y"}},
	}
	for _, tt := range tests {
		t.Run(tt.why, func(t *testing.T) {
			t.Parallel()

			st, lines := resolveYAMLCase(t, []byte(tt.src))

			if !st.Diag.IsEmpty() {
				t.Fatalf("%s: %v", tt.why, st.Diag)
			}
			if diff := cmp.Diff(tt.want, lines); diff != "" {
				t.Errorf("%s (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestIncludeReadsSymbolKeys(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"zzz.yml": "zzz_job:\n  :script: [echo]\n"})

	res, diags := run(t, root, ":include:\n  - :local: zzz.yml\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v", diags)
	}
	if diff := cmp.Diff([]string{"zzz_job"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
}

func TestASymbolKeyInAFlowMappingIsASyntaxError(t *testing.T) {
	t.Parallel()

	st, _ := resolveYAMLCase(t, []byte("zzz_job:\n  script: [echo]\n  variables: {:a: x}\n"))
	if len(st.Diag.Errs) != 1 || !strings.HasPrefix(st.Diag.Errs[0].Msg, "YAML syntax error: ") {
		t.Errorf("diagnostics = %v, want one syntax error: libyaml takes a colon at the start of a flow token for an indicator", st.Diag)
	}
}
