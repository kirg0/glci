package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
)

func TestStrategyRuleMapsTheAnswerToARule(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		form  string
		match string
		ans   StrategyAnswer
		want  config.Include
	}{
		{
			name: "local_file", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "local_file", Fields: map[string]string{"path": "vendor/a.yml"}},
			want: config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: "vendor/a.yml"},
		},
		{
			name: "http with a token and a certificate authority", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "http", Fields: map[string]string{"token_secret": "ZZZ_T", "tls.ca_file": "ca/zzz.pem"}},
			want: config.Include{Match: "m", Strategy: config.StrategyHTTP, TokenSecret: "ZZZ_T", TLS: config.TLS{CAFile: "ca/zzz.pem"}},
		},
		{
			name: "gitlab_api on a project", form: "project", match: "m",
			ans:  StrategyAnswer{Value: "gitlab_api", Fields: map[string]string{"url": "https://gitlab.zzz.example", "token_secret": "ZZZ_T"}},
			want: config.Include{Match: "m", Strategy: config.StrategyGitLabAPI, URL: "https://gitlab.zzz.example", TokenSecret: "ZZZ_T"},
		},
		{
			name: "gitlab_api on a component", form: "component", match: "m",
			ans:  StrategyAnswer{Value: "gitlab_api", Fields: map[string]string{"url": "https://gitlab.zzz.example"}},
			want: config.Include{Match: "m", Strategy: config.StrategyGitLabAPI, URL: "https://gitlab.zzz.example"},
		},
		{
			name: "proxy on a template", form: "template", match: "m",
			ans:  StrategyAnswer{Value: "proxy", Fields: map[string]string{"proxy": "socks5://127.0.0.1:1080"}},
			want: config.Include{Match: "m", Strategy: config.StrategyProxy, Proxy: "socks5://127.0.0.1:1080"},
		},
		{
			name: "mirror", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "mirror", Fields: map[string]string{"url": "https://mirror.zzz.example/a.yml"}},
			want: config.Include{Match: "m", Strategy: config.StrategyMirror, URL: "https://mirror.zzz.example/a.yml"},
		},
		{
			name: "pinned", form: "project", match: "m",
			ans:  StrategyAnswer{Value: "pinned", Fields: map[string]string{"file": "vendor/a.yml"}},
			want: config.Include{Match: "m", Strategy: config.StrategyPinned, File: "vendor/a.yml"},
		},
		{
			name: "cached", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "cached"},
			want: config.Include{Match: "m", Strategy: config.StrategyCached},
		},
		{
			name: "skip with a reason", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "skip", Fields: map[string]string{"reason": "zzz"}},
			want: config.Include{Match: "m", Strategy: config.StrategySkip, Reason: "zzz"},
		},
		{
			name: "values are trimmed", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "local_file", Fields: map[string]string{"path": "  vendor/a.yml\t"}},
			want: config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: "vendor/a.yml"},
		},
		{
			name: "a field of another variant is dropped", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "cached", Fields: map[string]string{"path": "vendor/a.yml", "token_secret": "ZZZ_T", "reason": "zzz"}},
			want: config.Include{Match: "m", Strategy: config.StrategyCached},
		},
		{
			name: "a field the variant does not list is dropped", form: "remote", match: "m",
			ans:  StrategyAnswer{Value: "local_file", Fields: map[string]string{"path": "vendor/a.yml", "proxy": "http://127.0.0.1:3128"}},
			want: config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: "vendor/a.yml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := strategyRule(tt.form, tt.match, tt.ans)

			if err != nil {
				t.Fatalf("strategyRule: %v", err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("rule (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStrategyRuleRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		form  string
		value string
		want  string
	}{
		{"http on a project", "project", "http", `strategy "http" is not offered for include:project`},
		{"http on a template", "template", "http", `strategy "http" is not offered for include:template`},
		{"gitlab_api on a remote", "remote", "gitlab_api", `strategy "gitlab_api" is not offered for include:remote`},
		{"direct is not on the menu", "remote", "direct", `strategy "direct" is not offered for include:remote`},
		{"a word that is no strategy", "remote", "zzz", `strategy "zzz" is not offered for include:remote`},
		{"no value", "remote", "", `strategy "" is not offered for include:remote`},
		{"include:local", "local", "skip", "include:local takes no strategy"},
		{"an unknown form", "zzz", "skip", "include:zzz takes no strategy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := strategyRule(tt.form, "m", StrategyAnswer{Value: tt.value})

			if err == nil || err.Error() != tt.want {
				t.Errorf("strategyRule(%q, %q) error = %v, want %q", tt.form, tt.value, err, tt.want)
			}
		})
	}
}

func strategyRoot(t *testing.T, config string) string {
	t.Helper()

	root := stratScratch(t)
	if config != "" {
		if err := os.MkdirAll(filepath.Join(root, ".glci"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".glci", "config.yml"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func strategyConfig(t *testing.T, root string) string {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(root, ".glci", "config.yml"))
	if err != nil {
		t.Fatalf("reading config.yml: %v", err)
	}

	return string(got)
}

func readOf(t *testing.T, root string) *StrategyAnswers {
	t.Helper()

	src, err := os.ReadFile(filepath.Join(root, ".glci", "config.yml"))
	prev := &StrategyAnswers{}
	prev.noteRead(config.Result{ConfigFile: ".glci/config.yml", ConfigFound: err == nil, ConfigSource: src})

	return NewStrategyAnswers(prev)
}

func TestSaveStrategiesRefusesWithAWarningUnderTheForm(t *testing.T) {
	t.Parallel()

	const field = "includes.project:g/p@main:ci/a.yml"
	tests := []struct {
		name   string
		answer StrategyAnswer
		prev   bool
		code   string
		want   string
	}{
		{
			name: "no earlier run read config.yml", prev: false,
			answer: StrategyAnswer{Field: field, Value: "skip"},
			code:   "inc.project",
			want:   `strategy "skip" for include:project "g/p@main:ci/a.yml" is not written to config.yml: no earlier run read config.yml`,
		},
		{
			name: "a strategy the form is not offered", prev: true,
			answer: StrategyAnswer{Field: field, Value: "http"},
			code:   "inc.project",
			want:   `strategy "http" for include:project "g/p@main:ci/a.yml" is not written to config.yml: strategy "http" is not offered for include:project`,
		},
		{
			name: "a required field left empty", prev: true,
			answer: StrategyAnswer{Field: field, Value: "local_file"},
			code:   "inc.project",
			want:   `strategy "local_file" for include:project "g/p@main:ci/a.yml" is not written to config.yml: includes[0].path is required by strategy "local_file"`,
		},
		{
			name: "a path that leaves the repository", prev: true,
			answer: StrategyAnswer{Field: field, Value: "pinned", Fields: map[string]string{"file": "../x.yml"}},
			code:   "inc.project",
			want:   `strategy "pinned" for include:project "g/p@main:ci/a.yml" is not written to config.yml: file "../x.yml" is not a path inside the repository: "../x.yml": escapes the repository root`,
		},
		{
			name: "control: a valid answer writes cleanly", prev: true,
			answer: StrategyAnswer{Field: field, Value: "skip", Fields: map[string]string{"reason": "zzz"}},
			code:   "",
			want:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := strategyRoot(t, "version: 1\n")
			s := NewStrategyAnswers(nil)
			if tt.prev {
				s = readOf(t, root)
			}
			s.Answers = []StrategyAnswer{tt.answer}

			got := saveStrategies(LintOptions{Root: root}, s)

			if tt.want == "" {
				if !got.IsEmpty() || len(s.Written) != 1 {
					t.Errorf("warnings = %v, written = %v, want a clean write", got, s.Written)
				}

				return
			}
			warnings := got.Errs
			if len(warnings) != 1 || warnings[0].Code != tt.code || warnings[0].Msg != tt.want {
				t.Fatalf("warnings = %+v\nwant one %s %q", warnings, tt.code, tt.want)
			}
			if len(s.Written) != 0 {
				t.Errorf("written = %v after a refusal, want none", s.Written)
			}
			if cfg := strategyConfig(t, root); cfg != "version: 1\n" {
				t.Errorf("config.yml = %q after a refusal, want it untouched", cfg)
			}
		})
	}
}

func TestSaveStrategiesSkipsAFieldThatIsNoInclude(t *testing.T) {
	t.Parallel()

	root := strategyRoot(t, "version: 1\n")
	s := readOf(t, root)
	s.Answers = []StrategyAnswer{{Field: "inputs.count", Value: "5"}, {Field: "ZZZ_VAR", Value: "v"}}

	got := saveStrategies(LintOptions{Root: root}, s)

	if !got.IsEmpty() || len(s.Written) != 0 {
		t.Errorf("warnings = %v, written = %v, want neither: an answer for another store is not this writer's", got, s.Written)
	}
	if cfg := strategyConfig(t, root); cfg != "version: 1\n" {
		t.Errorf("config.yml = %q, want it untouched", cfg)
	}
}

func TestSaveStrategiesTriesEachAnswerOnce(t *testing.T) {
	t.Parallel()

	root := strategyRoot(t, "version: 1\n")
	s := readOf(t, root)
	s.Answers = []StrategyAnswer{
		{Field: "includes.remote:zzz-one", Value: "skip"},
		{Field: "includes.remote:zzz-bad", Value: "zzz"},
	}

	first := saveStrategies(LintOptions{Root: root}, s)
	afterFirst := strategyConfig(t, root)
	second := saveStrategies(LintOptions{Root: root}, s)

	if first.Len() != 1 {
		t.Fatalf("first pass warnings = %v, want one for the bad answer", first)
	}
	if !second.IsEmpty() {
		t.Errorf("second pass warnings = %v, want none: a refused answer is not told twice", second)
	}
	if got := strategyConfig(t, root); got != afterFirst {
		t.Errorf("config.yml changed on the second pass:\n%q\n%q", got, afterFirst)
	}
	if diff := cmp.Diff([]int{0}, s.Written); diff != "" {
		t.Errorf("Written (-want +got):\n%s", diff)
	}
}

func TestStrategyAnswersChainTheSnapshotOfTheFileFromRunToRun(t *testing.T) {
	t.Parallel()

	root := strategyRoot(t, "version: 1\n")
	one := readOf(t, root)
	one.Answers = []StrategyAnswer{{Field: "includes.remote:zzz-one", Value: "skip"}}
	if got := saveStrategies(LintOptions{Root: root}, one); !got.IsEmpty() {
		t.Fatalf("first write: %v", got)
	}

	t.Log("control: a run that did not read config.yml in between chains the snapshot of its own write")
	two := NewStrategyAnswers(one)
	two.Answers = []StrategyAnswer{{Field: "includes.remote:zzz-two", Value: "cached"}}
	if got := saveStrategies(LintOptions{Root: root}, two); !got.IsEmpty() {
		t.Fatalf("second write: %v", got)
	}

	want := "version: 1\nincludes:\n  - match: \"zzz-two\"\n    strategy: \"cached\"\n  - match: \"zzz-one\"\n    strategy: \"skip\"\n"
	if got := strategyConfig(t, root); got != want {
		t.Errorf("config.yml = %q\nwant %q", got, want)
	}

	if err := os.WriteFile(filepath.Join(root, ".glci", "config.yml"), []byte(want+"# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	three := NewStrategyAnswers(two)
	three.Answers = []StrategyAnswer{{Field: "includes.remote:zzz-three", Value: "cached"}}

	got := saveStrategies(LintOptions{Root: root}, three)

	if got.Len() != 1 || got.Errs[0].Code != "inc.remote" {
		t.Fatalf("warnings = %v, want one inc.remote: the file changed since the run before read it", got)
	}
	if cfg := strategyConfig(t, root); cfg != want+"# edited\n" {
		t.Errorf("config.yml = %q, want the edited file untouched", cfg)
	}
}

func TestSaveStrategiesWithoutAnswersTouchesNothing(t *testing.T) {
	t.Parallel()

	root := strategyRoot(t, "")

	for name, s := range map[string]*StrategyAnswers{"nil": nil, "empty": NewStrategyAnswers(nil)} {
		if got := saveStrategies(LintOptions{Root: root}, s); !got.IsEmpty() {
			t.Errorf("%s: warnings = %v, want none", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".glci")); !os.IsNotExist(err) {
		t.Errorf("a pass without answers made .glci: stat error = %v", err)
	}
}
