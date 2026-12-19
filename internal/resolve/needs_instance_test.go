package resolve_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	needsProbesDir            = "../../testdata/needs/oracle"
	needsProbesUnmeasurable   = 0
	needsProbesPrefixUnmeas   = "unmeasurable: "
	needsProbesPrefixNotMeas  = "not measured: "
	needsProbesEmptyPipelines = "The resulting pipeline would have been empty."
)

var (
	needsProbeNonName     = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	needsProbeCorrelation = regexp.MustCompile(` \([0-9A-Z]{26}\)$`)
)

type needsProbeTable struct {
	group string
	file  string
}

type needsProbeDiag struct {
	Code string `yaml:"code"`
	Msg  string `yaml:"msg"`
}

type needsProbeRow struct {
	Name        string           `yaml:"name"`
	Probe       string           `yaml:"probe"`
	Source      string           `yaml:"source"`
	OracleOpen  string           `yaml:"oracle_open"`
	Server      any              `yaml:"server"`
	ServerJobs  []string         `yaml:"server_jobs"`
	ServerCount int              `yaml:"server_count"`
	Simulated   string           `yaml:"simulated"`
	Upstream    []needsProbeDiag `yaml:"upstream"`
	Lint        []needsProbeDiag `yaml:"lint"`
	TypedDiags  []needsProbeDiag `yaml:"typed_diags"`
	Errors      []needsProbeDiag `yaml:"errors"`
}

type needsProbeAnswer struct {
	Signature struct {
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Status   int `json:"status"`
	Response struct {
		Valid  bool     `json:"valid"`
		Errors []string `json:"errors"`
		Jobs   []struct {
			Name string `json:"name"`
		} `json:"jobs"`
	} `json:"response"`
}

func (a needsProbeAnswer) errors() []string {
	out := make([]string, len(a.Response.Errors))
	for i, e := range a.Response.Errors {
		out[i] = needsProbeCorrelation.ReplaceAllString(e, "")
	}

	return out
}

func (a needsProbeAnswer) jobs() []string {
	out := make([]string, len(a.Response.Jobs))
	for i, j := range a.Response.Jobs {
		out[i] = j.Name
	}
	slices.Sort(out)

	return out
}

func needsProbeSlug(name string) string {
	return strings.Trim(needsProbeNonName.ReplaceAllString(name, "_"), "_")
}

func needsServerErrors(v any) ([]string, error) {
	switch s := v.(type) {
	case nil:
		return nil, nil
	case string:
		return []string{s}, nil
	case []any:
		out := make([]string, len(s))
		for i, e := range s {
			str, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("server[%d] is %T, want a string", i, e)
			}
			out[i] = str
		}

		return out, nil
	}

	return nil, fmt.Errorf("server is %T, want a string or a list of strings", v)
}

func (r needsProbeRow) tableMessages() []string {
	var out []string
	for _, list := range [][]needsProbeDiag{r.Upstream, r.Lint, r.TypedDiags, r.Errors} {
		for _, d := range list {
			if d.Msg == "" || d.Code != "" && d.Code != "cfg.needs" && d.Code != "cfg.schema" && d.Code != "cfg.stages" {
				continue
			}
			out = append(out, d.Msg)
		}
	}

	return out
}

func needsRowProblems(row needsProbeRow, static, simulated needsProbeAnswer) []string {
	var problems []string
	oracle := gitlabver.OracleInstance().String()
	for _, named := range []struct {
		name string
		a    needsProbeAnswer
	}{{"oracle.json", static}, {"oracle-simulated.json", simulated}} {
		name, a := named.name, named.a
		if got := a.Signature.Instance.Version; got != oracle {
			problems = append(problems, fmt.Sprintf("%s is signed with instance %q, the oracle instance is %q: the answer does not apply", name, got, oracle))
		}
		if a.Status != 0 {
			problems = append(problems, fmt.Sprintf("%s has status %d", name, a.Status))
		}
	}
	if len(problems) > 0 {
		return problems
	}

	server, err := needsServerErrors(row.Server)
	if err != nil {
		return []string{err.Error()}
	}

	if len(server) > 0 {
		if static.Response.Valid || !slices.Equal(static.errors(), server) {
			problems = append(problems, fmt.Sprintf("server is %q, the static answer has valid %v, errors %q", server, static.Response.Valid, static.errors()))
		}
		if got := simulated.errors(); simulated.Response.Valid || len(got) == 0 || got[0] != server[0] {
			problems = append(problems, fmt.Sprintf("the simulated answer must say %q first, it has valid %v, errors %q", server[0], simulated.Response.Valid, got))
		}
		if got := row.tableMessages(); !slices.Equal(got, server) {
			problems = append(problems, fmt.Sprintf("the table states %q, the instance said %q", got, server))
		}

		return problems
	}

	if !static.Response.Valid || len(static.Response.Errors) != 0 {
		problems = append(problems, fmt.Sprintf("the row names no server, the static answer has valid %v, errors %q", static.Response.Valid, static.errors()))
	}
	if got := row.tableMessages(); len(got) != 0 {
		problems = append(problems, fmt.Sprintf("the row names no server and the table states %q", got))
	}

	switch {
	case row.Simulated != "":
		if got := simulated.errors(); simulated.Response.Valid || len(got) != 1 || got[0] != row.Simulated {
			problems = append(problems, fmt.Sprintf("the simulated answer must be the one error %q, it has valid %v, errors %q", row.Simulated, simulated.Response.Valid, got))
		}
	case len(row.ServerJobs) == 0 && row.ServerCount == 0:
		problems = append(problems, "the row names no server and states no server_jobs, server_count or simulated")
	case !simulated.Response.Valid || len(simulated.Response.Errors) != 0:
		problems = append(problems, fmt.Sprintf("the simulated answer has valid %v, errors %q", simulated.Response.Valid, simulated.errors()))
	case len(row.ServerJobs) > 0:
		want := slices.Clone(row.ServerJobs)
		slices.Sort(want)
		if diff := cmp.Diff(want, simulated.jobs()); diff != "" {
			problems = append(problems, "server_jobs differ from the jobs the instance listed (-row +instance):\n"+diff)
		}
	default:
		if got := len(simulated.Response.Jobs); got != row.ServerCount {
			problems = append(problems, fmt.Sprintf("server_count is %d, the instance listed %d jobs", row.ServerCount, got))
		}
	}

	return problems
}

func readNeedsProbeAnswer(t *testing.T, dir, file string) needsProbeAnswer {
	t.Helper()

	path := filepath.Join(needsProbesDir, filepath.FromSlash(dir), file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var a needsProbeAnswer
	if err := json.Unmarshal(data, &a); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}

	return a
}

func needsProbeDirExists(dir string) bool {
	info, err := os.Stat(filepath.Join(needsProbesDir, filepath.FromSlash(dir)))

	return err == nil && info.IsDir()
}

func TestNeedsTablesAgreeWithTheInstance(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat(needsProbesDir); err != nil {
		t.Fatalf("the probe tree %s is missing: %v", needsProbesDir, err)
	}

	tables := []needsProbeTable{
		{group: "graph", file: "graph/phase.yaml"},
		{group: "needs", file: "needs/cases.yaml"},
		{group: "matrix", file: "matrix/cases.yaml"},
		{group: "typedstages", file: "typedstages/cases.yaml"},
	}

	var rows, answered, unmeasurable, notMeasured, open int
	type problem struct{ who, dir, text string }
	var problems []problem
	add := func(who, dir, format string, args ...any) {
		problems = append(problems, problem{who: who, dir: dir, text: fmt.Sprintf(format, args...)})
	}

	for _, table := range tables {
		file := "../../testdata/" + table.file
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var list []needsProbeRow
		if _, err := yamlutil.Decode(file, src, &list); err != nil {
			t.Fatalf("decode %s: %v", file, err)
		}

		claimed := make(map[string]bool, len(list))
		for _, row := range list {
			rows++
			who := table.group + "/" + row.Name

			switch {
			case row.OracleOpen == "":
			case strings.HasPrefix(row.OracleOpen, needsProbesPrefixUnmeas):
				open++
				unmeasurable++
			case strings.HasPrefix(row.OracleOpen, needsProbesPrefixNotMeas):
				open++
				notMeasured++
				if row.Probe != "" {
					add(who, row.Probe, "a row with a probe says oracle_open %q: only %q fits an answered row", row.OracleOpen, needsProbesPrefixUnmeas)
				}
			default:
				add(who, "", "oracle_open %q starts with neither %q nor %q", row.OracleOpen, needsProbesPrefixUnmeas, needsProbesPrefixNotMeas)
			}

			dir := table.group + "/" + needsProbeSlug(row.Name)
			if row.Probe != "" {
				dir = row.Probe
			}
			if !needsProbeDirExists(dir) {
				if row.Probe != "" || row.Server != nil {
					add(who, dir, "the row names a probe or a server answer, but %s does not exist (source: %s)", dir, row.Source)
				}

				continue
			}
			claimed[dir] = true
			answered++

			static := readNeedsProbeAnswer(t, dir, "oracle.json")
			simulated := readNeedsProbeAnswer(t, dir, "oracle-simulated.json")
			for _, p := range needsRowProblems(row, static, simulated) {
				add(who, dir, "%s (source: %s)", p, row.Source)
			}
		}

		entries, err := os.ReadDir(filepath.Join(needsProbesDir, table.group))
		if err != nil {
			t.Fatalf("read the probe directory of %s: %v", table.group, err)
		}
		for _, e := range entries {
			if dir := table.group + "/" + e.Name(); !claimed[dir] {
				add(dir, dir, "the probe directory belongs to no row of %s", table.file)
			}
		}
	}

	if rows == 0 || answered == 0 {
		t.Fatalf("the registry matched no row to an answer of the instance: %d rows, %d answered", rows, answered)
	}
	for _, p := range problems {
		t.Errorf("%s (%s): %s", p.who, p.dir, p.text)
	}
	if unmeasurable != needsProbesUnmeasurable {
		t.Errorf("%d rows say %q, the ratchet is %d: a row that cannot be measured is added or lifted in the same diff as the constant", unmeasurable, needsProbesPrefixUnmeas, needsProbesUnmeasurable)
	}
	fmt.Printf("needsprobes: %d rows, %d with an answer, %d oracle_open left (%d unmeasurable, %d not measured), %d disagreements\n",
		rows, answered, open, unmeasurable, notMeasured, len(problems))
}

func TestNeedsRowRulesOnSyntheticAnswers(t *testing.T) {
	t.Parallel()

	signed := func(version string, valid bool, errors []string, jobs ...string) needsProbeAnswer {
		var a needsProbeAnswer
		a.Signature.Instance.Version = version
		a.Response.Valid = valid
		a.Response.Errors = errors
		for _, j := range jobs {
			a.Response.Jobs = append(a.Response.Jobs, struct {
				Name string `json:"name"`
			}{Name: j})
		}

		return a
	}
	oracle := gitlabver.OracleInstance().String()

	tests := []struct {
		name       string
		row        needsProbeRow
		static     needsProbeAnswer
		simulated  needsProbeAnswer
		wantSubstr []string
	}{
		{
			name:      "an answer of another instance does not apply",
			row:       needsProbeRow{Server: "x"},
			static:    signed("0.0.1", false, []string{"x"}),
			simulated: signed(oracle, false, []string{"x"}),

			wantSubstr: []string{"does not apply"},
		},
		{
			name:      "a server text that differs from the static answer",
			row:       needsProbeRow{Server: "x", Lint: []needsProbeDiag{{Msg: "x"}}},
			static:    signed(oracle, false, []string{"y"}),
			simulated: signed(oracle, false, []string{"x"}),

			wantSubstr: []string{"the static answer has valid false"},
		},
		{
			name:      "the simulated answer that does not say the first error",
			row:       needsProbeRow{Server: []any{"a", "b"}, Lint: []needsProbeDiag{{Msg: "a"}, {Msg: "b"}}},
			static:    signed(oracle, false, []string{"a", "b"}),
			simulated: signed(oracle, false, []string{"b"}),

			wantSubstr: []string{"must say \"a\" first"},
		},
		{
			name:      "a table text that is not the server's",
			row:       needsProbeRow{Server: "a", Lint: []needsProbeDiag{{Msg: "b"}}},
			static:    signed(oracle, false, []string{"a (01ARZ3NDEKTSV4RRFFQ69G5FAV)"}),
			simulated: signed(oracle, false, []string{"a"}),

			wantSubstr: []string{"the table states"},
		},
		{
			name:      "a valid row that states no jobs",
			row:       needsProbeRow{},
			static:    signed(oracle, true, nil),
			simulated: signed(oracle, true, nil, "a"),

			wantSubstr: []string{"states no server_jobs"},
		},
		{
			name:      "server jobs in another order are the same jobs",
			row:       needsProbeRow{ServerJobs: []string{"b", "a"}},
			static:    signed(oracle, true, nil),
			simulated: signed(oracle, true, nil, "a", "b"),
		},
		{
			name:      "a valid static answer refused by the simulated one",
			row:       needsProbeRow{Simulated: needsProbesEmptyPipelines},
			static:    signed(oracle, true, nil),
			simulated: signed(oracle, false, []string{"other"}),

			wantSubstr: []string{"must be the one error"},
		},
		{
			name:      "a row that names no server and a table message",
			row:       needsProbeRow{ServerCount: 1, Lint: []needsProbeDiag{{Msg: "a"}}},
			static:    signed(oracle, true, nil),
			simulated: signed(oracle, true, nil, "a"),

			wantSubstr: []string{"names no server and the table states"},
		},
		{
			name:      "a count that differs",
			row:       needsProbeRow{ServerCount: 2},
			static:    signed(oracle, true, nil),
			simulated: signed(oracle, true, nil, "a"),

			wantSubstr: []string{"server_count is 2"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := needsRowProblems(tc.row, tc.static, tc.simulated)
			if len(tc.wantSubstr) == 0 {
				if len(got) != 0 {
					t.Fatalf("problems = %q, want none", got)
				}

				return
			}
			if len(got) != len(tc.wantSubstr) {
				t.Fatalf("problems = %q, want %d", got, len(tc.wantSubstr))
			}
			for i, sub := range tc.wantSubstr {
				if !strings.Contains(got[i], sub) {
					t.Errorf("problem %d = %q, want it to contain %q", i, got[i], sub)
				}
			}
		})
	}
}
