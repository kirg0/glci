package resolve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const includeCasesDir = "../../testdata/typed/include"

const serverRefusal = "GitLab refuses the pipeline: "

type includeDivergence struct {
	glciSays  []string
	glciWarns []string
	tail      int
	why       string
}

var knownIncludeTypedDivergences = map[string]includeDivergence{
	"01_local_empty_string":                    {glciSays: []string{"\"\": path is empty"}, tail: 238, why: "the server answers the no-subkey text, glci a path text"},
	"02_local_null":                            {glciSays: []string{"\"\": path is empty"}, tail: 238, why: "the server answers the no-subkey text, glci a path text"},
	"03_local_spaces":                          {glciSays: []string{"local file \"   \" does not exist"}, tail: 238, why: "the server answers the no-subkey text, glci a path text"},
	"04_local_slash":                           {glciSays: []string{"Included file `/` does not have YAML extension!"}, tail: 238, why: "the server answers the no-subkey text, glci a path text"},
	"05_local_slashes":                         {glciSays: []string{"Included file `///` does not have YAML extension!"}, tail: 238, why: "the server answers the no-subkey text, glci a path text"},
	"09_remote_empty_string":                   {glciSays: nil, glciWarns: []string{"include: remote is not fetched in this release; the pipeline is resolved without \"\""}, tail: 482, why: "the server answers the no-subkey or needs-a-string text, glci another text or none"},
	"10_short_form_empty_string":               {glciSays: []string{"include: names no file"}, tail: 482, why: "the server answers the no-subkey or needs-a-string text, glci another text or none"},
	"11_remote_sequence":                       {glciSays: []string{"include: remote takes a single value", "include:remote config should be a scalar"}, tail: 482, why: "the server answers the no-subkey or needs-a-string text, glci another text or none"},
	"12_masked_local_8_bytes":                  {glciSays: []string{"local file \"[MASKED].yml\" does not exist"}, tail: 14, why: "the server's text carries the masked path, glci's hint words it differently"},
	"13_masked_local_12_bytes":                 {glciSays: []string{"local file \"[MASKED].yml\" does not exist"}, tail: 15, why: "the server's text carries the masked path with x per byte past eight, glci's hint words it differently and drops them"},
	"14_short_form_expands_twice":              {glciSays: []string{"local file \"$B.yml\" does not exist"}, tail: 483, why: "the path the server reports after its expansion passes differs from glci's"},
	"15_mapping_expands_once":                  {glciSays: []string{"local file \"$B.yml\" does not exist"}, tail: 483, why: "the path the server reports after its expansion passes differs from glci's"},
	"21_template_sequence":                     {glciSays: []string{"include: template takes a single value", "include:template config should be a scalar"}, tail: 496, why: "the server says needs to be a string, glci another text"},
	"22_project_mapping_without_file":          {glciSays: []string{"must specify the file where to fetch the config from"}, tail: 598, why: "the Entry and Matcher texts of the server and their order differ from glci's"},
	"23_local_blank_then_project_without_file": {glciSays: []string{"must specify the file where to fetch the config from", "\"\": path is empty"}, tail: 598, why: "the Entry and Matcher texts of the server and their order differ from glci's"},
	"24_project_without_file_then_local_blank": {glciSays: []string{"must specify the file where to fetch the config from", "\"\": path is empty"}, tail: 598, why: "the Entry and Matcher texts of the server and their order differ from glci's"},
	"25_local_nbsp":                            {glciSays: []string{"local file \"\\u00a0\" does not exist"}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"26_local_nul":                             {glciSays: []string{"Included file `\u0000` does not have YAML extension!"}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"27_remote_nbsp":                           {glciSays: nil, glciWarns: []string{"include: remote is not fetched in this release; the pipeline is resolved without \"\\u00a0\""}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"28_remote_nul":                            {glciSays: []string{"Remote file `\u0000` does not have a valid address!"}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"29_template_nbsp":                         {glciSays: []string{"`{\"template\":\"\u00a0\"}` does not have a valid subkey for include. Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`"}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"30_template_nul":                          {glciSays: []string{"Included file `\u0000` does not have YAML extension!"}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"31_project_nbsp":                          {glciSays: nil, glciWarns: []string{"include: project \"\\u00a0\" is not fetched: gitlab.url is not set; the pipeline is resolved without \"a.yml\""}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"32_project_nul":                           {glciSays: nil, glciWarns: []string{"include: project \"\\x00\" is not fetched: gitlab.url is not set; the pipeline is resolved without \"a.yml\""}, tail: 614, why: "the server's answer for a NBSP or NUL value differs from glci's"},
	"33_project_without_file":                  {glciSays: []string{"must specify the file where to fetch the config from", "jobs config should contain at least one visible job"}, tail: 598, why: "glci's hint lacks the include:include prefix of the server text"},
	"34_project_ref_without_file":              {glciSays: []string{"must specify the file where to fetch the config from", "jobs config should contain at least one visible job"}, tail: 598, why: "glci's hint lacks the include:include prefix of the server text"},
	"35_remote_no_scheme":                      {glciSays: []string{"Remote file `example.com/ci.yml` does not have a valid address!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"36_remote_ftp":                            {glciSays: []string{"Remote file `ftp://example.com/ci.yml` does not have a valid address!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"37_remote_rooted":                         {glciSays: []string{"Remote file `/ci/a.yml` does not have a valid address!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"39_local_txt_exists":                      {glciSays: []string{"Included file `ci/a.txt` does not have YAML extension!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"40_local_txt_missing":                     {glciSays: []string{"Included file `ci/nosuch.txt` does not have YAML extension!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"41_local_no_extension":                    {glciSays: []string{"Included file `ci/Makefile` does not have YAML extension!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"42_local_yml_bak":                         {glciSays: []string{"Included file `ci/a.yml.bak` does not have YAML extension!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"43_short_json":                            {glciSays: []string{"Included file `ci/a.json` does not have YAML extension!", "jobs config should contain at least one visible job"}, tail: 603, why: "glci adds the no-visible-job error to the refusal"},
	"45_template_leading_slash":                {glciSays: []string{"Included file `/Jobs/Test.gitlab-ci.yml` is empty or does not exist!"}, tail: 494, why: "the server finds the template under a leading slash, glci refuses it"},
}

// Ratchet: changes with knownIncludeTypedDivergences in one diff; growth moves the border
const includeTypedDivergenceRatchet = 35

type includeAnswerFile struct {
	Signature struct {
		Case     string `json:"case"`
		Ref      string `json:"ref"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Request  json.RawMessage `json:"request"`
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response"`
}

type includeVerdict struct {
	Valid    bool     `json:"valid"`
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
}

type includeTypedCase struct {
	name   string
	input  []byte
	answer *includeAnswerFile
}

func readIncludeAnswer(t *testing.T, dir string) *includeAnswerFile {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dir, "oracle.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var a includeAnswerFile
	if err := dec.Decode(&a); err != nil {
		t.Fatalf("%s/oracle.json: %v", dir, err)
	}
	if a.Signature.Case != filepath.Base(dir) || a.Signature.Ref != "ci/lint" {
		t.Fatalf("%s/oracle.json is signed for case %q, ref %q", dir, a.Signature.Case, a.Signature.Ref)
	}

	return &a
}

func loadIncludeTypedCases(t *testing.T) []includeTypedCase {
	t.Helper()

	entries, err := os.ReadDir(filepath.FromSlash(includeCasesDir))
	if err != nil {
		t.Fatalf("reading %s: %v", includeCasesDir, err)
	}
	var cases []includeTypedCase
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(filepath.FromSlash(includeCasesDir), d.Name())
		input, err := os.ReadFile(filepath.Join(dir, "input.yml"))
		if err != nil {
			t.Fatalf("%s: %v", d.Name(), err)
		}
		cases = append(cases, includeTypedCase{name: d.Name(), input: input, answer: readIncludeAnswer(t, dir)})
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no cases", includeCasesDir)
	}

	return cases
}

func includeProjectVariables(t *testing.T, name string) resolve.IncludeVariables {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(includeCasesDir), name, "project-variables.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return resolve.IncludeVariables{}
	}
	if err != nil {
		t.Fatal(err)
	}
	var project []struct {
		Key    string `json:"key"`
		Value  string `json:"value"`
		Masked bool   `json:"masked"`
		Raw    bool   `json:"raw"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&project); err != nil {
		t.Fatalf("%s/project-variables.json: %v", name, err)
	}
	var defs []vars.Var
	for _, v := range project {
		defs = append(defs, vars.Var{Name: v.Key, Value: v.Value, Masked: v.Masked, Raw: v.Raw, Level: vars.LevelSecret})
	}
	coll := vars.NewCollection(defs)

	return resolve.IncludeVariables{Collection: func() vars.Collection { return coll }}
}

type includeTemplateFake struct {
	mu    sync.Mutex
	asked []string
}

const includeTemplateKnown = "Jobs/Test.gitlab-ci.yml"

func (f *includeTemplateFake) Get(_ context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	f.mu.Lock()
	f.asked = append(f.asked, req.Name)
	f.mu.Unlock()

	if req.Name != includeTemplateKnown {
		return resolve.TemplateAnswer{}, &resolve.TemplateError{Failure: resolve.TemplateMissing}
	}

	return resolve.TemplateAnswer{Body: []byte("test_job:\n  script: [echo]\n")}, nil
}

func resolveIncludeCase(t *testing.T, tc includeTypedCase) (*resolve.State, *includeTemplateFake) {
	t.Helper()

	tmpl := &includeTemplateFake{}
	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: tc.input,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	phases := realPhases()
	phases[2] = resolve.NewIncludePhase(resolve.NewLocalLoader(repo(t, nil)), nil, includeProjectVariables(t, tc.name), resolve.WithTemplate(tmpl))
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st, tmpl
}

func serverTexts(list errs.List) []string {
	var out []string
	for _, e := range list.Errs {
		if text, ok := strings.CutPrefix(e.Hint, serverRefusal); ok {
			out = append(out, text)

			continue
		}
		out = append(out, e.Msg)
	}

	return out
}

func includeInstanceSigned(t *testing.T, version string) bool {
	t.Helper()

	v, err := gitlabver.Parse(version)
	if err != nil {
		t.Fatalf("signature version %q: %v", version, err)
	}

	return v.String() == gitlabver.OracleInstance().String()
}

func TestIncludeAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadIncludeTypedCases(t)
	if len(knownIncludeTypedDivergences) != includeTypedDivergenceRatchet {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(knownIncludeTypedDivergences), includeTypedDivergenceRatchet)
	}
	for name, div := range knownIncludeTypedDivergences {
		if !slices.ContainsFunc(cases, func(tc includeTypedCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, includeCasesDir)
		}
		if div.tail == 0 || div.why == "" {
			t.Errorf("divergence %q carries no tail or no reason", name)
		}
	}
	awaiting, applicable := 0, 0
	for _, tc := range cases {
		switch {
		case tc.answer == nil:
			awaiting++
		case includeInstanceSigned(t, tc.answer.Signature.Instance.Version):
			applicable++
		}
	}
	t.Logf("%d/%d include cases applicable on oracle instance %s, %d awaiting the oracle, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), awaiting, len(knownIncludeTypedDivergences))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.answer == nil {
				t.Skip("TODO: oracle: testdata/typed/include/" + tc.name + " has no oracle.json yet")
			}
			if !includeInstanceSigned(t, tc.answer.Signature.Instance.Version) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					tc.answer.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			st, _ := resolveIncludeCase(t, tc)
			if tc.answer.Status == 500 {
				if st.Diag.IsEmpty() {
					t.Errorf("the server answered 500 and glci says nothing: a 500 is a blocking diagnostic of glci (tail 600)")
				}

				return
			}
			if tc.answer.Status != 0 {
				t.Fatalf("answer status %d: only 500 is recorded", tc.answer.Status)
			}
			var verdict includeVerdict
			if err := json.Unmarshal(tc.answer.Response, &verdict); err != nil {
				t.Fatalf("response of %s: %v", tc.name, err)
			}

			got := serverTexts(st.Diag)
			want := distinctTexts(verdict.Errors)
			div, diverges := knownIncludeTypedDivergences[tc.name]
			if diverges {
				if diff := cmp.Diff(div.glciSays, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				if slices.Equal(want, got) {
					t.Errorf("glci says what the server says: drop the divergence of tail %d and close it (%s)", div.tail, div.why)
				}
			} else {
				if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("errors (-oracle +glci):\n%s", diff)
				}
				if empty := st.Diag.IsEmpty(); empty != verdict.Valid {
					t.Errorf("no errors = %v, oracle valid = %v", empty, verdict.Valid)
				}
			}
			wantWarns := verdict.Warnings
			if diverges {
				wantWarns = div.glciWarns
			}
			if diff := cmp.Diff(wantWarns, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-want +glci):\n%s", diff)
			}
		})
	}
}

func TestIncludeTemplateFakeKnowsOnlyOneTemplate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		src     string
		wantErr bool
		asked   []string
	}{
		{name: "the known name", src: "include:\n  - template: Jobs/Test.gitlab-ci.yml\n", asked: []string{"Jobs/Test.gitlab-ci.yml"}},
		{name: "another case", src: "include:\n  - template: Jobs/test.gitlab-ci.yml\n", wantErr: true, asked: []string{"Jobs/test.gitlab-ci.yml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			st, tmpl := resolveIncludeCase(t, includeTypedCase{name: "zzz.fake-template", input: []byte(tt.src + "a:\n  script: [echo]\n")})
			if refused := !st.Diag.IsEmpty(); refused != tt.wantErr {
				t.Errorf("refused = %v (%v), want %v", refused, diagMessages(st.Diag), tt.wantErr)
			}
			if diff := cmp.Diff(tt.asked, tmpl.asked); diff != "" {
				t.Errorf("templates asked (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeProjectVariablesAreTheInputsTheCasesNeed(t *testing.T) {
	t.Parallel()

	type variable struct {
		Key    string `json:"key"`
		Value  string `json:"value"`
		Masked bool   `json:"masked"`
		Raw    bool   `json:"raw"`
	}
	want := map[string][]variable{
		"12_masked_local_8_bytes":     {{Key: "MASKED8", Value: "abcd1234", Masked: true}},
		"13_masked_local_12_bytes":    {{Key: "MASKED12", Value: "abcd1234efgh", Masked: true}},
		"14_short_form_expands_twice": {{Key: "A", Value: "$B.yml", Raw: true}, {Key: "B", Value: "bb"}},
		"15_mapping_expands_once":     {{Key: "A", Value: "$B.yml", Raw: true}, {Key: "B", Value: "bb"}},
	}
	entries, err := os.ReadDir(filepath.FromSlash(includeCasesDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range entries {
		raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(includeCasesDir), d.Name(), "project-variables.json"))
		wanted, expected := want[d.Name()]
		switch {
		case err != nil && expected:
			t.Errorf("%s: %v", d.Name(), err)
		case err == nil && !expected:
			t.Errorf("%s carries project-variables.json and the test lists no project variable for it", d.Name())
		case err == nil:
			var got []variable
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("%s/project-variables.json: %v", d.Name(), err)
			}
			if diff := cmp.Diff(wanted, got); diff != "" {
				t.Errorf("%s project variables (-want +got):\n%s", d.Name(), diff)
			}
		}
	}
}

func TestIncludeCasesHoldTheBytesTheyAreNamedFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want string
	}{
		{"25_local_nbsp", `local: "\u00A0"`},
		{"26_local_nul", `local: "\0"`},
		{"31_project_nbsp", `project: "\u00A0"`},
		{"32_project_nul", `project: "\0"`},
	}
	for _, tt := range tests {
		raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(includeCasesDir), tt.name, "input.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte(tt.want)) {
			t.Errorf("%s does not hold %s", tt.name, tt.want)
		}
		if bytes.ContainsRune(raw, 0) || bytes.ContainsRune(raw, 0xA0) {
			t.Errorf("%s holds a raw NUL or NBSP: the case writes them as YAML escapes", tt.name)
		}
	}
}

func readProbeErrors(t *testing.T, probe string) (texts []string, version string) {
	t.Helper()

	dir := filepath.Join("..", "..", filepath.FromSlash(probe))
	if raw, err := os.ReadFile(filepath.Join(dir, "oracle-errors.json")); err == nil {
		var file struct {
			Signature struct {
				Instance struct {
					Version string `json:"version"`
				} `json:"instance"`
			} `json:"signature"`
			Static struct {
				Errors []string `json:"errors"`
			} `json:"static"`
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatalf("%s/oracle-errors.json: %v", probe, err)
		}

		return file.Static.Errors, file.Signature.Instance.Version
	}
	a := readIncludeAnswer(t, dir)
	if a == nil {
		return nil, ""
	}
	if a.Status != 0 {
		t.Fatalf("%s answered %d: a probe of a server text needs an answer", probe, a.Status)
	}
	var verdict includeVerdict
	if err := json.Unmarshal(a.Response, &verdict); err != nil {
		t.Fatalf("%s/oracle.json response: %v", probe, err)
	}

	return verdict.Errors, a.Signature.Instance.Version
}

type probedRow struct {
	file   string
	name   string
	server string
	probe  string
}

func TestIncludeFormsAgreeWithTheInstance(t *testing.T) {
	t.Parallel()

	var rows []probedRow
	for _, row := range loadIncludeFormCases(t) {
		if row.Probe != "" {
			rows = append(rows, probedRow{file: includeFormCasesFile, name: row.Name, server: row.Server, probe: row.Probe})
		}
	}
	for _, row := range loadExpandsetCases(t) {
		if row.Probe == "" {
			continue
		}
		const defaultLimit = 150
		server := strings.Replace(row.Server, "Maximum of "+strconv.Itoa(row.Max)+" ", "Maximum of "+strconv.Itoa(defaultLimit)+" ", 1)
		rows = append(rows, probedRow{file: expandsetCasesFile, name: row.Name, server: server, probe: row.Probe})
	}
	if len(rows) == 0 {
		t.Fatal("no row of forms.yaml or expandset.yaml names a probe: the check compared nothing")
	}

	agreeing, awaiting := 0, 0
	for _, r := range rows {
		_, version := readProbeErrors(t, r.probe)
		switch {
		case version == "":
			awaiting++
		case includeInstanceSigned(t, version):
			agreeing++
		}
	}
	t.Logf("%d probed rows, %d with an answer of the oracle instance %s, %d awaiting the oracle", len(rows), agreeing, gitlabver.OracleInstance(), awaiting)

	for _, r := range rows {
		t.Run(filepath.Base(r.file)+"/"+r.name, func(t *testing.T) {
			t.Parallel()

			texts, version := readProbeErrors(t, r.probe)
			if version == "" {
				t.Skip("TODO: oracle: " + r.probe + " has no answer yet")
			}
			if !includeInstanceSigned(t, version) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable", version, gitlabver.OracleInstance())
			}
			if !slices.Contains(texts, r.server) {
				t.Errorf("the server text of the row, %q, is not among the errors of %s: %q", r.server, r.probe, texts)
			}
		})
	}
}
