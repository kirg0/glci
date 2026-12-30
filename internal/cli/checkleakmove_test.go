package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

const (
	moveTok    = "Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"
	moveKey    = "includes[0].headers.X-T"
	moveConfig = "includes:\n  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"http\"\n    headers:\n      X-T: " + moveTok + "\n"
)

func moveDir(t *testing.T) string {
	t.Helper()

	dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{}))
	writeFile(t, filepath.Join(dir, ".glci", "config.yml"), moveConfig)

	return dir
}

func moveAnswer(name string) tui.Answer {
	return tui.Answer{Store: "secrets", Field: moveKey, Value: "move", Fields: []tui.AnswerField{{Field: "name", Value: name}}}
}

func assertValueNotPrinted(t *testing.T, texts ...string) {
	t.Helper()

	all := strings.Join(texts, "\x00")
	for i := 0; i+8 <= len(moveTok); i++ {
		if strings.Contains(all, moveTok[i:i+8]) {
			t.Errorf("why: ADR-0463 D13: a fragment of the value is printed: %q", moveTok[i:i+8])

			return
		}
	}
}

func moveFiles(t *testing.T, dir string) (configYml, store string) {
	t.Helper()

	c, err := os.ReadFile(filepath.Join(dir, ".glci", "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := os.ReadFile(filepath.Join(dir, ".glci", "secrets.enc"))
	if err != nil {
		t.Fatal(err)
	}

	return string(c), string(s)
}

func leakResult(t *testing.T, evs []events.Event) events.CheckResult {
	t.Helper()

	for _, ev := range evs {
		if r, ok := ev.Data.(events.CheckResult); ok && r.ID == "sec.leak" {
			return r
		}
	}
	t.Fatal("no sec.leak in the run")

	return events.CheckResult{}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckTUIMovesALeakIntoTheStore(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	tests := []struct {
		name   string
		why    string
		answer tui.Answer
		moved  bool
		code   int
	}{
		{name: "move", why: "ADR-0463 D11: the value moves, and the new name gets no right to leave: sec.egress asks for it", answer: moveAnswer("  ZZZ_MOVED "), moved: true, code: 4},
		{name: "keep", why: "ADR-0463 D4: keep writes nothing", answer: tui.Answer{Store: "secrets", Field: moveKey, Value: "keep"}, code: 4},
		{name: "move under another store", why: "only an answer of the secrets store is a move", answer: tui.Answer{Store: "session", Field: moveKey, Value: "move", Fields: []tui.AnswerField{{Field: "name", Value: "ZZZ_MOVED"}}}, code: 4},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := moveDir(t)
			_, storeBefore := moveFiles(t, dir)
			out := testfs.TempDir(t)
			jsonFile, junitFile := filepath.Join(out, "stream.ndjson"), filepath.Join(out, "report.xml")
			rec := &sessionRecorder{answers: [][]tui.Answer{{tc.answer}}}

			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--json", jsonFile, "--junit", junitFile), true, rec.run)

			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if len(rec.runs) != 2 {
				t.Fatalf("runs = %d, want 2", len(rec.runs))
			}
			first := leakResult(t, rec.runs[0])
			if first.Status != "fail" || len(first.Fixes) != 1 || first.Fixes[0].Kind != events.FixPromptChoice || first.Fixes[0].Field != moveKey {
				t.Fatalf("why: ADR-0463 D4\nfirst sec.leak = %s %+v", first.Status, first.Fixes)
			}
			configYml, store := moveFiles(t, dir)
			want := moveConfig
			if tc.moved {
				want = strings.Replace(moveConfig, moveTok, `"@secret:ZZZ_MOVED"`, 1)
			}
			if diff := cmp.Diff(want, configYml); diff != "" {
				t.Errorf("why: %s\nconfig.yml (-want +got):\n%s", tc.why, diff)
			}
			if (store != storeBefore) != tc.moved {
				t.Errorf("why: %s\nsecrets.enc changed = %v, want %v", tc.why, store != storeBefore, tc.moved)
			}
			last := leakResult(t, rec.runs[1])
			if tc.moved && (last.Status != "pass" || !strings.Contains(last.Detail, "moved to secrets.enc in this session: ZZZ_MOVED;")) {
				t.Errorf("why: ADR-0463 D9, D10\nlast sec.leak = %s %q", last.Status, last.Detail)
			}
			if egress := checkStatusOf(rec.runs[1], "sec.egress"); tc.moved && egress == "pass" {
				t.Errorf("why: %s\nsec.egress = %s", tc.why, egress)
			}
			stream, err := os.ReadFile(jsonFile)
			if err != nil {
				t.Fatal(err)
			}
			junit, err := os.ReadFile(junitFile)
			if err != nil {
				t.Fatal(err)
			}
			if len(stream) == 0 || len(junit) == 0 {
				t.Fatal("an empty report proves nothing")
			}
			assertValueNotPrinted(t, got.stdout, got.stderr, string(stream), string(junit))
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckWithoutAFormOffersTheMoveAndWritesNothing(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	for _, extra := range [][]string{{"--output", "json"}, {"--output", "json", "--non-interactive"}, {"--output", "plain"}, {"--output", "plain", "--non-interactive"}, {"--output", "json", "--no-git"}, {"--output", "json", "--offline"}} {
		t.Run(strings.Join(extra, " "), func(t *testing.T) {
			dir := moveDir(t)
			config, store := moveFiles(t, dir)
			junitFile := filepath.Join(testfs.TempDir(t), "report.xml")

			got := runCLI(t, checkArgs(dir, append(slices.Clone(extra), "--junit", junitFile)...))

			if got.code != 4 {
				t.Errorf("why: ADR-0463 D10\nexit code = %d, want 4\nstderr: %s", got.code, got.stderr)
			}
			junit, err := os.ReadFile(junitFile)
			if err != nil {
				t.Fatal(err)
			}
			assertValueNotPrinted(t, got.stdout, got.stderr, string(junit))
			if c, s := moveFiles(t, dir); c != config || s != store {
				t.Errorf("why: ADR-0463 D12: without a form nothing is written")
			}
			if extra[1] == "json" && !strings.Contains(got.stdout, `"kind":"prompt_choice","field":"`+moveKey+`"`) {
				t.Errorf("why: ADR-0463 D12: the choice stays in fixes[]\n%s", got.stdout)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckTUIRefusesAMoveAnsweredBeforeTheRulesWereShown(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	strategy := tui.Answer{Store: "config", Field: "includes.remote:https://zzz.example/ci/new.yml", Value: "skip", Fields: []tui.AnswerField{{Field: "reason", Value: "zzz"}}}
	move := moveAnswer("ZZZ_MOVED")
	move.Field = "includes[0].headers.X-T"

	tests := []struct {
		name    string
		why     string
		drain   bool
		refused bool
	}{
		{name: "sent while the rule was being written", why: "ADR-0463 D7: the answer is for the rules it was shown", refused: true},
		{name: "sent after the run was shown", why: "control: the same answers one at a time are applied", drain: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := moveDir(t)
			var runs [][]events.Event
			run := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
				first, err := drainRunChannel(opts.Events)
				if err != nil {
					return err
				}
				runs = append(runs, first)
				answered := []tui.Answer{move}
				if tc.drain {
					// The control names the index the rules have once the strategy is in
					answered[0].Field = "includes[1].headers.X-T"
				}
				var chans []<-chan events.Event
				for _, set := range [][]tui.Answer{{strategy}, answered} {
					ch := opts.Recheck(set)
					if !tc.drain {
						chans = append(chans, ch)

						continue
					}
					evs, err := drainRunChannel(ch)
					if err != nil {
						return err
					}
					runs = append(runs, evs)
				}
				for _, ch := range chans {
					evs, err := drainRunChannel(ch)
					if err != nil {
						return err
					}
					runs = append(runs, evs)
				}

				return nil
			}

			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, run)

			if len(runs) != 3 {
				t.Fatalf("runs = %d, want 3; stderr: %s", len(runs), got.stderr)
			}
			var messages []string
			for _, ev := range runs[2] {
				if e, ok := ev.Data.(events.Error); ok {
					messages = append(messages, e.Message)
				}
			}
			all := strings.Join(messages, "\n") + got.stderr
			assertValueNotPrinted(t, all)
			configYml, _ := moveFiles(t, dir)
			if !strings.Contains(configYml, "zzz.example/ci/new.yml") {
				t.Fatalf("setup: the strategy was not written\n%s", configYml)
			}
			if moved := strings.Contains(configYml, "@secret:ZZZ_MOVED"); moved == tc.refused {
				t.Errorf("why: %s\nmoved = %v\n%s", tc.why, moved, configYml)
			}
		})
	}
}
