package rules_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	oracleProbesDir = "../../testdata/rules/oracle"
	wrapperPhrase   = "jobs:probe:rules:rule if invalid expression syntax"
	serverUndefined = "Undefined error"
	serverHTTP500   = "HTTP 500"
)

var correlationSuffix = regexp.MustCompile(` \([0-9A-Z]{26}\)$`)

type instanceTable struct {
	Cases []instanceRow `yaml:"cases"`
}

type instanceRow struct {
	Name     string         `yaml:"name"`
	Truthful *bool          `yaml:"truthful"`
	Value    string         `yaml:"value"`
	Error    *instanceError `yaml:"error"`
	Server   string         `yaml:"server"`
	Probe    string         `yaml:"probe"`
	Source   string         `yaml:"source"`
}

type instanceError struct {
	Class string `yaml:"class"`
}

type instanceAnswer struct {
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

func (a instanceAnswer) hasJob(names ...string) bool {
	for _, j := range a.Response.Jobs {
		if slices.Contains(names, j.Name) {
			return true
		}
	}

	return false
}

func readInstanceTable(t *testing.T, table string) []instanceRow {
	t.Helper()

	file := "../../testdata/rules/" + table + ".yaml"
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var parsed instanceTable
	if _, err := yamlutil.Decode(file, src, &parsed); err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	if len(parsed.Cases) == 0 {
		t.Fatalf("%s holds no cases", file)
	}

	return parsed.Cases
}

func readInstanceAnswer(t *testing.T, dir string) instanceAnswer {
	t.Helper()

	return readInstanceAnswerFile(t, dir, "oracle-simulated.json")
}

func readInstanceAnswerFile(t *testing.T, dir, file string) instanceAnswer {
	t.Helper()

	path := filepath.Join(oracleProbesDir, filepath.FromSlash(dir), file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var answer instanceAnswer
	if err := json.Unmarshal(data, &answer); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if got, want := answer.Signature.Instance.Version, gitlabver.OracleInstance().String(); got != want {
		t.Errorf("%s is signed with instance %q, the oracle instance is %q: the answer does not apply", dir, got, want)
	}

	return answer
}

func probeDirExists(dir string) bool {
	info, err := os.Stat(filepath.Join(oracleProbesDir, filepath.FromSlash(dir)))

	return err == nil && info.IsDir()
}

type probeAnswerProblem struct {
	row, dir, problem string
}

func checkAnswerAgainstServer(answer instanceAnswer, server string) string {
	switch {
	case server == serverHTTP500:
		if answer.Status != 500 {
			return fmt.Sprintf("server is %q, the instance answered status %d, valid %v, errors %q",
				server, answer.Status, answer.Response.Valid, answer.Response.Errors)
		}
	case server != "":
		got := make([]string, len(answer.Response.Errors))
		for i, e := range answer.Response.Errors {
			got[i] = correlationSuffix.ReplaceAllString(e, "")
		}
		if answer.Status != 0 || answer.Response.Valid || !slices.Equal(got, []string{server}) {
			return fmt.Sprintf("server is %q, the instance answered status %d, valid %v, errors %q",
				server, answer.Status, answer.Response.Valid, got)
		}
	default:
		if answer.Status != 0 || !answer.Response.Valid || len(answer.Response.Errors) != 0 {
			return fmt.Sprintf("the row names no server, the instance answered status %d, valid %v, errors %q",
				answer.Status, answer.Response.Valid, answer.Response.Errors)
		}
	}

	return ""
}

func TestRulesTablesAgreeWithTheInstance(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat(oracleProbesDir); err != nil {
		t.Fatalf("the probe tree %s is missing: %v", oracleProbesDir, err)
	}

	var (
		problems []probeAnswerProblem
		rows     int
		probed   int
		dirs     int
	)
	add := func(row, dir, format string, args ...any) {
		problems = append(problems, probeAnswerProblem{row: row, dir: dir, problem: fmt.Sprintf(format, args...)})
	}

	for _, table := range []string{"eval", "parser", "lexer", "decide"} {
		cases := readInstanceTable(t, table)
		names := make(map[string]bool, len(cases))
		for _, row := range cases {
			names[row.Name] = true
		}

		for _, row := range cases {
			rows++
			who := table + "/" + row.Name
			main := table + "/" + row.Name
			if row.Probe != "" {
				main = row.Probe
			}
			if !probeDirExists(main) {
				if row.Probe != "" || row.Server != "" {
					add(who, main, "the row names a probe or a server answer, but %s does not exist (source: %s)", main, row.Source)
				}

				continue
			}
			probed++

			checked := []string{main}
			if row.Probe == "" {
				for _, suffix := range []string{".job", ".spec", ".value"} {
					if probeDirExists(main + suffix) {
						checked = append(checked, main+suffix)
					}
				}
			}
			for _, dir := range checked {
				dirs++
				if dir == main+".value" {
					continue
				}
				if p := checkAnswerAgainstServer(readInstanceAnswer(t, dir), row.Server); p != "" {
					add(who, dir, "%s (source: %s)", p, row.Source)
				}
			}

			mainAnswer := readInstanceAnswer(t, main)
			if row.Truthful != nil && row.Server == "" && (table == "eval" || table == "parser") {
				if got := mainAnswer.hasJob("probe", "probe-T"); got != *row.Truthful {
					add(who, main, "truthful is %v, the instance matched the rule: %v (source: %s)", *row.Truthful, got, row.Source)
				}
			}
			if row.Value != "" && table == "eval" && row.Probe == "" && probeDirExists(main+".value") {
				if value := readInstanceAnswer(t, main+".value"); !value.hasJob("probe") {
					add(who, main+".value", "the instance did not find (expr) == %s true (source: %s)", row.Value, row.Source)
				}
			}

			if row.Error != nil {
				wantServers := []string{wrapperPhrase}
				if table == "eval" && row.Error.Class == "eval" {
					wantServers = []string{serverUndefined, serverHTTP500}
				}
				if !slices.Contains(wantServers, row.Server) {
					add(who, main, "error class %q needs server in %q, the row has %q (source: %s)", row.Error.Class, wantServers, row.Server, row.Source)
				}
			}
		}

		entries, err := os.ReadDir(filepath.Join(oracleProbesDir, table))
		if err != nil {
			t.Fatalf("read the probe directory of %s: %v", table, err)
		}
		for _, e := range entries {
			name, _, _ := strings.Cut(e.Name(), ".")
			if !names[name] {
				add(table+"/"+e.Name(), table+"/"+e.Name(), "the probe directory belongs to no row of %s.yaml", table)
			}
		}
	}

	reg := checkRegistry(t, add)

	if probed == 0 || dirs == 0 {
		t.Fatalf("no probe directory was matched to a table row: %d rows, %d probed, %d directories", rows, probed, dirs)
	}
	for _, p := range problems {
		t.Errorf("%s (%s): %s", p.row, p.dir, p.problem)
	}
	fmt.Printf("ruleprobes: %d rows, %d with a probe, %d probe directories checked, %d registry rows, %d of them with an answer, %d oracle_open left (%d unmeasurable, %d not measured), %d disagreements\n",
		rows, probed, dirs, reg.rows, reg.answered, reg.open, reg.unmeasurable, reg.notMeasured, len(problems))
}
