package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

type strategyWorld struct {
	dir  string
	one  string
	two  string
	hits *atomic.Int32
}

func strategyScratch(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-strategy-cli-")
	if err != nil {
		t.Fatalf("creating a scratch directory: %v", err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("removing %s: %v", dir, err)

				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	return dir
}

func newStrategyWorld(t *testing.T, includes int) strategyWorld {
	t.Helper()

	srv, hits := serveIncludes(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	w := strategyWorld{dir: strategyScratch(t), one: srv.URL + "/ci/zzz-one.yml", two: srv.URL + "/ci/zzz-two.yml", hits: hits}
	ci := "include:\n  - remote: " + w.one + "\n"
	if includes == 2 {
		ci += "  - remote: " + w.two + "\n"
	}
	files := map[string]string{".gitlab-ci.yml": ci + okConfig, "vendor/a.yml": remoteJobFile}
	for rel, src := range files {
		full := filepath.Join(w.dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, full, src)
	}
	allowLocalNetwork(t, w.dir)

	return w
}

func (w strategyWorld) config(t *testing.T) (string, bool) {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(w.dir, ".glci", "config.yml"))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatalf("reading config.yml: %v", err)
	}

	return string(got), true
}

func strategyArgs(w strategyWorld) []string {
	return checkArgs(w.dir, "--skip-checks", gitChecks, "--output", "tui", "--fail-on", "warn")
}

type strategyStep struct {
	events []events.Event
	config string
	found  bool
	hits   int32
}

type strategySession struct {
	w       strategyWorld
	t       *testing.T
	answers [][]tui.Answer
	steps   []strategyStep
}

func (s *strategySession) run(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
	step := func(evs []events.Event) {
		cfg, found := s.w.config(s.t)
		s.steps = append(s.steps, strategyStep{events: evs, config: cfg, found: found, hits: s.w.hits.Load()})
	}
	first, err := drainRunChannel(opts.Events)
	if err != nil {
		return err
	}
	step(first)
	for _, a := range s.answers {
		evs, err := drainRunChannel(opts.Recheck(a))
		if err != nil {
			return err
		}
		step(evs)
	}

	return nil
}

func strategyAnswer(field, value string, fields ...tui.AnswerField) tui.Answer {
	return tui.Answer{Store: "config", Field: field, Value: value, Fields: fields}
}

func errorsOf(evs []events.Event, code string) []string {
	var out []string
	for _, ev := range evs {
		if e, ok := ev.Data.(events.Error); ok && e.Code == code {
			out = append(out, e.Message)
		}
	}

	return out
}

func TestCheckTUIWritesThePickedStrategyAndRechecksWithIt(t *testing.T) {
	t.Parallel()
	w := newStrategyWorld(t, 1)
	field := "includes.remote:" + w.one
	sess := &strategySession{w: w, t: t, answers: [][]tui.Answer{{strategyAnswer(field, "local_file", tui.AnswerField{Field: "path", Value: "vendor/a.yml"})}}}

	got := runCLIWithScreen(t, strategyArgs(w), true, sess.run)

	if len(sess.steps) != 2 {
		t.Fatalf("runs = %d, want the first and one recheck\nstderr: %s", len(sess.steps), got.stderr)
	}
	first, second := sess.steps[0], sess.steps[1]
	if st := checkStatusOf(first.events, "inc.remote"); st != "needs_input" {
		t.Fatalf("D7: the first run's inc.remote = %s, want needs_input\nstderr: %s", st, got.stderr)
	}
	fixes := formCheckResult(t, first.events, "inc.remote").Fixes
	if len(fixes) != 1 {
		t.Fatalf("D1: fixes = %+v, want one for the one failed include", fixes)
	}
	f := fixes[0]
	if f.Kind != "prompt_choice" || f.Field != field || f.Store != "config" || f.Label != w.one {
		t.Errorf("D1: fix = %s %q store %s label %q, want prompt_choice %q store config label %q", f.Kind, f.Field, f.Store, f.Label, field, w.one)
	}
	if !strings.Contains(f.Hint, "404") {
		t.Errorf("D1: hint = %q, want the text of the error, which names the status 404", f.Hint)
	}
	if len(f.Choices) == 0 || f.Choices[0].Value != "local_file" {
		t.Errorf("D2: choices = %+v, want the menu opening with local_file", f.Choices)
	}
	if first.found {
		t.Errorf("D6: config.yml exists after the first run: %q, want none before an answer", first.config)
	}

	wantFile := "includes:\n  - match: \"" + w.one + "\"\n    strategy: \"local_file\"\n    path: \"vendor/a.yml\"\n"
	if !second.found || second.config != wantFile {
		t.Errorf("D6: config.yml = %q (found %v)\nwant %q", second.config, second.found, wantFile)
	}
	if st := checkStatusOf(second.events, "inc.remote"); st != "pass" {
		t.Errorf("D7: the recheck's inc.remote = %s, want pass: it sees the config.yml just written", st)
	}
	if second.hits != first.hits {
		t.Errorf("D7: the server saw %d requests after the recheck, %d before: local_file must not dial", second.hits, first.hits)
	}
}

func TestCheckTUIWritesEachStrategyOnceAndKeepsEarlierRules(t *testing.T) {
	t.Parallel()
	w := newStrategyWorld(t, 2)
	fieldOne, fieldTwo := "includes.remote:"+w.one, "includes.remote:"+w.two
	a := strategyAnswer(fieldOne, "local_file", tui.AnswerField{Field: "path", Value: "vendor/a.yml"})
	b := strategyAnswer(fieldTwo, "skip", tui.AnswerField{Field: "reason", Value: "zzz reason"})
	sess := &strategySession{w: w, t: t, answers: [][]tui.Answer{{a}, {a}, {a, b}}}

	got := runCLIWithScreen(t, strategyArgs(w), true, sess.run)

	if len(sess.steps) != 4 {
		t.Fatalf("runs = %d, want 4\nstderr: %s", len(sess.steps), got.stderr)
	}
	ruleOne := "  - match: \"" + w.one + "\"\n    strategy: \"local_file\"\n    path: \"vendor/a.yml\"\n"
	ruleTwo := "  - match: \"" + w.two + "\"\n    strategy: \"skip\"\n    reason: \"zzz reason\"\n"
	wants := []string{"", "includes:\n" + ruleOne, "includes:\n" + ruleOne, "includes:\n" + ruleTwo + ruleOne}
	for i, want := range wants {
		if sess.steps[i].config != want {
			t.Errorf("D7: config.yml after run %d = %q\nwant %q", i+1, sess.steps[i].config, want)
		}
	}
	var statuses []string
	for _, s := range sess.steps {
		statuses = append(statuses, checkStatusOf(s.events, "inc.remote"))
	}
	if diff := cmp.Diff([]string{"needs_input", "needs_input", "needs_input", "pass"}, statuses); diff != "" {
		t.Errorf("D7: inc.remote per run (-want +got):\n%s", diff)
	}
	second := formCheckResult(t, sess.steps[1].events, "inc.remote").Fixes
	if len(second) != 1 || second[0].Field != fieldTwo {
		t.Errorf("D1: after the first include got its rule, the form asks for %+v, want only %q", second, fieldTwo)
	}
}

const configBefore = "version: 1\n"

func refusalSession(t *testing.T, answer func(w strategyWorld) []tui.Answer) (*strategySession, cliRun, strategyWorld) {
	t.Helper()

	w := newStrategyWorld(t, 1)
	if err := os.MkdirAll(filepath.Join(w.dir, ".glci"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(w.dir, ".glci", "config.yml"), configBefore)
	sess := &strategySession{w: w, t: t}
	if answer != nil {
		sess.answers = [][]tui.Answer{answer(w)}
	}

	return sess, runCLIWithScreen(t, strategyArgs(w), true, sess.run), w
}

func TestCheckTUIRefusedStrategyIsAWarningAndTheRecheckRuns(t *testing.T) {
	t.Parallel()

	t.Log("control: the same session without an answer ends with the same exit code")
	_, control, _ := refusalSession(t, nil)

	tests := []struct {
		name   string
		answer func(w strategyWorld) tui.Answer
		reason string
	}{
		{
			name: "an undeclared token secret",
			answer: func(w strategyWorld) tui.Answer {
				return strategyAnswer("includes.remote:"+w.one, "http", tui.AnswerField{Field: "token_secret", Value: "ZZZ_TOKEN"})
			},
			reason: `token_secret names a secret that is not declared under secrets: of config.yml: declare it there, then pick the strategy again`,
		},
		{
			name: "a path outside the repository",
			answer: func(w strategyWorld) tui.Answer {
				return strategyAnswer("includes.remote:"+w.one, "local_file", tui.AnswerField{Field: "path", Value: "../zzz.yml"})
			},
			reason: `path "../zzz.yml" is not a path inside the repository`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess, got, w := refusalSession(t, func(w strategyWorld) []tui.Answer { return []tui.Answer{tt.answer(w)} })

			if len(sess.steps) != 2 {
				t.Fatalf("runs = %d, want 2: a refused write still rechecks\nstderr: %s", len(sess.steps), got.stderr)
			}
			second := sess.steps[1]
			answer := tt.answer(w)
			want := "strategy " + strconv.Quote(answer.Value) + " for include:remote " + strconv.Quote(w.one) + " is not written to config.yml: " + tt.reason
			var refused []string
			for _, msg := range errorsOf(second.events, "inc.remote") {
				if strings.HasPrefix(msg, "strategy ") {
					refused = append(refused, msg)
				}
			}
			if len(refused) != 1 || !strings.HasPrefix(refused[0], want) {
				t.Errorf("D6: warnings under inc.remote about a strategy = %q\nwant one starting with %q", refused, want)
			}
			if second.config != configBefore {
				t.Errorf("D6: config.yml = %q after a refusal, want it untouched %q", second.config, configBefore)
			}
			if st := checkStatusOf(second.events, "inc.remote"); st != "needs_input" {
				t.Errorf("D6: the recheck's inc.remote = %s, want it asked again", st)
			}
			if got.code != control.code {
				t.Errorf("D6: exit code = %d, want %d as without the answer", got.code, control.code)
			}
		})
	}
}

func TestCheckStreamCarriesTheChoicesOnlyOnTheFixThatHasThem(t *testing.T) {
	t.Parallel()
	w := newStrategyWorld(t, 1)

	got := runCLI(t, checkArgs(w.dir, "--output", "json"))

	with := 0
	for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var env struct {
			Event string `json:"event"`
			Data  struct {
				ID    string                       `json:"id"`
				Fixes []map[string]json.RawMessage `json:"fixes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		if env.Event != "check_result" {
			continue
		}
		for _, f := range env.Data.Fixes {
			_, has := f["choices"]
			switch {
			case env.Data.ID == "inc.remote" && has:
				with++
				if !strings.HasPrefix(string(f["choices"]), `[{"value":"local_file","label":"Local file","hint":"path on disk","fields":[{"field":"path"`) {
					t.Errorf("D4: choices = %s, want the menu in wire order opening with local_file", f["choices"])
				}
				if string(f["kind"]) != `"prompt_choice"` || string(f["store"]) != `"config"` {
					t.Errorf("D1: fix = %s %s, want prompt_choice in config", f["kind"], f["store"])
				}
			case has:
				t.Errorf("D4: %s carries choices on a fix that is no strategy menu", env.Data.ID)
			}
		}
	}
	if with != 1 {
		t.Errorf("D4: %d fixes with choices on inc.remote, want 1\nstdout:\n%s", with, got.stdout)
	}
}

func TestCheckPlainOutputDoesNotShowTheStrategyMenu(t *testing.T) {
	t.Parallel()
	w := newStrategyWorld(t, 1)

	got := runCLI(t, checkArgs(w.dir))

	if !strings.Contains(got.stdout, "inc.remote") {
		t.Fatalf("control: the plain report does not name inc.remote\nstdout:\n%s", got.stdout)
	}
	for _, menu := range []string{"Local file", "With token / header", "Pinned copy", "prompt_choice", "includes.remote:"} {
		if strings.Contains(got.stdout, menu) {
			t.Errorf("D7: the plain report shows %q, the menu is the screen's\nstdout:\n%s", menu, got.stdout)
		}
	}
}
