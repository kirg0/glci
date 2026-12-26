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
	"github.com/kirg0/glci/internal/rules"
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

var knownIncludeTypedDivergences = map[string]includeDivergence{}

// Ratchet: changes with knownIncludeTypedDivergences in one diff; growth moves the border
const includeTypedDivergenceRatchet = 0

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
	Valid      bool     `json:"valid"`
	Errors     []string `json:"errors"`
	Warnings   []string `json:"warnings"`
	MergedYAML string   `json:"merged_yaml"`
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

type includeProjectFake struct{}

func (includeProjectFake) Get(context.Context, resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	return resolve.ProjectAnswer{}, &resolve.ProjectError{Failure: resolve.ProjectNotFound}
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
	variables := includeProjectVariables(t, tc.name)
	variables.Changes = func() *rules.Changes { return rules.NewChanges(completeCloneWithoutRefs()) }
	phases := realPhases()
	phases[2] = resolve.NewIncludePhase(resolve.NewLocalLoader(repo(t, nil)), nil, variables, resolve.WithTemplate(tmpl), resolve.WithProject(includeProjectFake{}))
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
