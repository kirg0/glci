package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

const (
	lmTok    = "Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"
	lmTok2   = "Hw3Jf8Qs1Zd6Cx0Vn5Bm2Ky"
	lmMaster = "zzz-master"
	lmKey    = "includes[0].headers.X-A"
	lmKeyB   = "includes[1].headers.X-B"
	lmEnv    = "GLCI_MASTER_PASSWORD=" + lmMaster
)

var lmValues = []string{lmTok, lmTok2}

func lmConfig() string {
	return "# head\nincludes:\n" +
		"  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"http\"\n    headers:\n      X-A: " + lmTok + " # a\n" +
		"  - match: \"https://zzz.example/ci/b.yml\"\n    strategy: \"http\"\n    headers:\n      X-B: \"Bearer " + lmTok2 + "\"\n"
}

func lmMoved(src string, names ...string) string {
	if names[0] != "" {
		src = strings.Replace(src, "X-A: "+lmTok, `X-A: "@secret:`+names[0]+`"`, 1)
	}
	if len(names) > 1 {
		src = strings.Replace(src, `"Bearer `+lmTok2+`"`, `"Bearer @secret:`+names[1]+`"`, 1)
	}

	return src
}

func lmRepo(t *testing.T, src string, stored map[string]string) string {
	t.Helper()

	root := storeWithSecrets(t, stored)
	lmWrite(t, root, ".gitlab-ci.yml", "build:\n  script: [echo zzz]\n")
	lmWrite(t, root, ".glci/config.yml", src)

	return root
}

func lmWrite(t *testing.T, root, name, body string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func lmRead(t *testing.T, root, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}

	return data
}

func lmStore(t *testing.T, root string) (data []byte, serial uint64, values map[string]string) {
	t.Helper()

	data = lmRead(t, root, ".glci/secrets.enc")
	f, err := secrets.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	v, err := f.Unlock([]byte(lmMaster))
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	values = map[string]string{}
	for _, name := range v.Names() {
		s, _, err := v.Get(name)
		if err != nil {
			t.Fatalf("Get %s: %v", name, err)
		}
		values[name] = string(s.Value)
	}

	return data, v.Serial(), values
}

type lmSink struct {
	mu  sync.Mutex
	all bytes.Buffer
	t   *testing.T
}

func (s *lmSink) Emit(ev events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(ev)
	if err != nil {
		s.t.Errorf("marshalling %s: %v", ev.Type, err)
	}
	s.all.Write(data)
	s.all.WriteByte('\n')
}

func lmEmitter(sink events.Sink) *events.Emitter {
	return events.NewEmitter(sink, func() time.Time { return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC) })
}

func lmOptions(root string, environ ...string) LintOptions {
	return LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		Offline:       true,
		ProfileInput:  ProfileInput{Source: "push", Ref: "main"},
		Environ:       environ,
		GitLabVersion: gitlabver.LatestKnown().String(),
	}
}

type lmRun struct {
	res      CheckResult
	events   string
	answers  *StrategyAnswers
	warnings []string
}

func lmCheck(t *testing.T, opts LintOptions, flags CheckFlags, prev *StrategyAnswers, edit func(*StrategyAnswers), moves ...LeakMoveAnswer) lmRun {
	t.Helper()

	s := NewStrategyAnswers(prev)
	s.Moves = moves
	if edit != nil {
		edit(s)
	}
	flags.Prompt, flags.Strategies = true, s
	sink := &lmSink{t: t}
	res, err := Check(context.Background(), opts, flags, nil, lmEmitter(sink))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	r := lmRun{res: res, events: sink.all.String(), answers: s}
	for _, w := range res.Warnings.Errs {
		if w.Code == "sec.leak" || w.Code == "sec.store" || strings.HasPrefix(w.Code, "inc.") {
			r.warnings = append(r.warnings, w.Code+": "+w.Msg)
		}
	}
	lmNoValue(t, r.events, strings.Join(r.warnings, "\n"), fmt.Sprintf("%+v", res.Checks), res.Warnings.Error())

	return r
}

func lmNoValue(t *testing.T, texts ...string) {
	t.Helper()

	all := strings.Join(texts, "\x00")
	for _, value := range lmValues {
		for i := 0; i+8 <= len(value); i++ {
			if strings.Contains(all, value[i:i+8]) {
				t.Errorf("why: ADR-0463 D13: a fragment of a value is printed: %q", value[i:i+8])

				return
			}
		}
	}
}

func (r lmRun) leak(t *testing.T) check.Result {
	t.Helper()

	for _, o := range r.res.Checks {
		if o.Spec.ID == check.SecLeak {
			return o.Result
		}
	}
	t.Fatal("no sec.leak outcome")

	return check.Result{}
}

func lmMove(field, name string) LeakMoveAnswer { return LeakMoveAnswer{Field: field, Name: name} }

func lmReminder(names, set string) string {
	return "; moved to secrets.enc in this session: " + names + "; if config.yml was ever committed or shared, revoke the old value and set the new one with glci secrets set " + set
}

func TestCheckMovesLeaksIntoTheStore(t *testing.T) {
	t.Parallel()

	src := strings.ReplaceAll("# "+lmTok2+"\n"+lmConfig(), "\n", "\r\n")
	root := lmRepo(t, src, map[string]string{"ZZZ_OLD": "zzz"})
	opts := lmOptions(root, lmEnv)
	_, before, _ := lmStore(t, root)

	first := lmCheck(t, opts, CheckFlags{}, nil, nil)
	if got := first.leak(t); got.Status != check.StatusFail || len(got.Fixes) != 3 {
		t.Fatalf("setup: sec.leak = %v with %d fixes", got.Status, len(got.Fixes))
	}
	second := lmCheck(t, opts, CheckFlags{}, first.answers, nil, lmMove(lmKey, "ZZZ_A"), lmMove(lmKeyB, "ZZZ_B"))

	if len(second.warnings) != 0 {
		t.Errorf("warnings = %q", second.warnings)
	}
	if diff := cmp.Diff(lmMoved(src, "ZZZ_A", "ZZZ_B"), string(lmRead(t, root, ".glci/config.yml"))); diff != "" {
		t.Errorf("why: ADR-0463 D2, D5: one replacement per move, secrets: untouched\n(-want +got):\n%s", diff)
	}
	_, serial, values := lmStore(t, root)
	if diff := cmp.Diff(map[string]string{"ZZZ_OLD": "zzz", "ZZZ_A": lmTok, "ZZZ_B": lmTok2}, values); diff != "" {
		t.Errorf("why: ADR-0463 D2: the scheme stays in config.yml, the store holds the rest\n(-want +got):\n%s", diff)
	}
	if serial != before+1 {
		t.Errorf("why: ADR-0463 D6: one write of secrets.enc for all moves\nserial %d, was %d", serial, before)
	}
	leak := second.leak(t)
	if want := "1 secret-like value: .glci/config.yml:1 (high-entropy)" + lmReminder("ZZZ_A, ZZZ_B", "NAME"); leak.Status != check.StatusFail || leak.Detail != want {
		t.Errorf("why: ADR-0463 D9, D10\nstatus %v, detail %q, want %q", leak.Status, leak.Detail, want)
	}

	third := lmCheck(t, opts, CheckFlags{}, second.answers, nil, lmMove(lmKey, "ZZZ_A"))
	if len(third.warnings) != 0 {
		t.Errorf("why: ADR-0463 D7: an answer for a field moved in this session is silent\nwarnings = %q", third.warnings)
	}
	lmWrite(t, root, ".glci/config.yml", lmMoved(lmConfig(), "ZZZ_A", "ZZZ_B"))
	fourth := lmCheck(t, opts, CheckFlags{}, third.answers, nil)
	if want := "nothing in .glci/config.yml looks like a secret" + lmReminder("ZZZ_A, ZZZ_B", "NAME"); fourth.leak(t).Status != check.StatusPass || fourth.leak(t).Detail != want {
		t.Errorf("why: ADR-0463 D9: the reminder lasts to the end of the session\nstatus %v, detail %q", fourth.leak(t).Status, fourth.leak(t).Detail)
	}
	if _, again, _ := lmStore(t, root); again != serial {
		t.Errorf("serial moved without a move: %d, was %d", again, serial)
	}
}

func TestCheckMoveSendsTheSameHeaderInTheSameRun(t *testing.T) {
	t.Parallel()

	for _, strategy := range []string{"http", "mirror"} {
		t.Run(strategy, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			url, host := "", "127.0.0.2"
			if strategy == "mirror" {
				url, host = "http://127.0.0.4/mirror/zzz.yml", "127.0.0.4"
			}
			src := strings.TrimSuffix(refRule(stratRemote, strategy, url, "", [][2]string{{"X-A", "Bearer " + lmTok}}), "secrets:\n")
			w := refWorld(t, srv, map[string]string{".gitlab-ci.yml": stratRemoteCI(stratRemote), ".glci/config.yml": src},
				map[string]string{}, map[string][]string{"ZZZ_MOVED": {host}}, nil)
			opts := w.options(false)
			opts.session = nil
			opts.ProfileInput = ProfileInput{Source: "push", Ref: "main"}
			opts.Environ = append(opts.Environ, lmEnv)

			first := lmCheck(t, opts, CheckFlags{}, nil, nil)
			sent := len(srv.hitsOf(host))
			if sent == 0 {
				t.Fatalf("setup: no request to %s\n%s", host, first.events)
			}
			// An include served from the cache would send nothing
			opts.Environ = []string{"GLCI_CACHE_DIR=" + filepath.Join(stratScratch(t), "cache"), lmEnv}
			second := lmCheck(t, opts, CheckFlags{}, first.answers, nil, lmMove(lmKey, "ZZZ_MOVED"))

			hits := srv.hitsOf(host)
			if len(hits) <= sent {
				t.Fatalf("why: scenario 5: the include of the same run is fetched with the new name\nwarnings %q\n%s", second.warnings, second.events)
			}
			var got []http.Header
			for _, h := range hits {
				got = append(got, h.Header)
			}
			for i, h := range got {
				if h.Get("X-A") != "Bearer "+lmTok {
					t.Errorf("why: ADR-0463 D2: the request stays byte for byte\nrequest %d: X-A = %q", i, h.Get("X-A"))
				}
			}
			if !strings.Contains(string(lmRead(t, w.root, ".glci/config.yml")), `"Bearer @secret:ZZZ_MOVED"`) {
				t.Errorf("config.yml was not moved, warnings %q", second.warnings)
			}
			if second.res.Failed() {
				t.Errorf("why: scenario 5\nthe run after the move fails: %v", second.res.Diags.Error())
			}
		})
	}
}

func TestCheckMovesBeforeItWritesAStrategy(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	opts := lmOptions(root, lmEnv)
	first := lmCheck(t, opts, CheckFlags{}, nil, nil)
	second := lmCheck(t, opts, CheckFlags{}, first.answers, func(s *StrategyAnswers) {
		s.Answers = []StrategyAnswer{{Field: "includes.remote:https://zzz.example/ci/new.yml", Value: "skip", Fields: map[string]string{"reason": "zzz"}}}
	}, lmMove(lmKeyB, "ZZZ_B"))

	if len(second.warnings) != 0 {
		t.Fatalf("warnings = %q", second.warnings)
	}
	got := string(lmRead(t, root, ".glci/config.yml"))
	cfg, _, d := config.ParseConfig("config.yml", []byte(got))
	if !d.Errors.IsEmpty() || len(cfg.Includes) != 3 {
		t.Fatalf("why: ADR-0463 D6: the rule goes in after the move\n%v\n%s", d.Errors, got)
	}
	if cfg.Includes[0].Match != "https://zzz.example/ci/new.yml" || cfg.Includes[2].Headers["X-B"] != "Bearer @secret:ZZZ_B" || cfg.Includes[1].Headers["X-A"] != lmTok {
		t.Errorf("why: ADR-0463 D6: the move is applied to the include the answer named\n%s", got)
	}

	third := lmCheck(t, opts, CheckFlags{}, second.answers, func(s *StrategyAnswers) { s.Late = true }, lmMove("includes[1].headers.X-A", "ZZZ_A"))
	want := []string{"sec.leak: includes[1].headers.X-A is not moved: the include rules changed after it was picked; pick it again"}
	if diff := cmp.Diff(want, third.warnings); diff != "" {
		t.Errorf("why: ADR-0463 D7: an answer sent while the rules were changing is refused\n(-want +got):\n%s", diff)
	}
	if string(lmRead(t, root, ".glci/config.yml")) != got {
		t.Error("config.yml changed by a refused move")
	}

	control := lmCheck(t, opts, CheckFlags{}, second.answers, nil, lmMove("includes[1].headers.X-A", "ZZZ_A"))
	if len(control.warnings) != 0 || !strings.Contains(string(lmRead(t, root, ".glci/config.yml")), "@secret:ZZZ_A") {
		t.Errorf("control: the same answer not Late moves\nwarnings = %q", control.warnings)
	}
}

func TestCheckMoveRefusesNamesAndPicks(t *testing.T) {
	t.Parallel()

	const (
		badName  = "the secret name must match [A-Za-z_][A-Za-z0-9_]* and must not look like a secret itself"
		taken    = "the secret name already belongs to another value; pick a new one"
		declared = "the name is declared under secrets:, so every job would get the value; type another name"
		gone     = "config.yml holds no value to move there any more"
	)
	typed := func(value string) []vars.Var {
		return []vars.Var{{Name: "ZZZ_TYPED", Value: value, Level: vars.LevelCLI, Source: vars.SourceAsked, Masked: true}}
	}
	refused := func(field, reason string) string { return "sec.leak: " + field + " is not moved: " + reason }
	const decls = "secrets:\n  - name: ZZZ_SAME\n  - name: ZZZ_OTHER\n  - name: ZZZ_ABSENT\n"

	tests := []struct {
		name     string
		why      string
		decls    string
		moves    []LeakMoveAnswer
		typed    []vars.Var
		session  []SessionSecret
		names    []string
		added    map[string]string
		warnings []string
	}{
		{name: "name held with the same value", why: "ADR-0463 D4: no store write", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_SAME")}, names: []string{"ZZZ_SAME"}},
		{name: "declared and held with the same value", why: "the jobs get it already", decls: decls, moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_SAME")}, names: []string{"ZZZ_SAME"}},
		{name: "declared and held with another value", why: "every job would get the value", decls: decls, moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_OTHER")}, warnings: []string{refused(lmKey, declared)}},
		{name: "declared and absent from the store", why: "every job would get the value", decls: decls, moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_ABSENT")}, warnings: []string{refused(lmKey, declared)}},
		{name: "name held with another value", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_OTHER")}, warnings: []string{refused(lmKey, taken)}},
		{name: "another value typed in the form", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_TYPED")}, typed: typed("zzz-typed"), warnings: []string{refused(lmKey, taken)}},
		{name: "same value typed in the form", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_TYPED")}, typed: typed(lmTok), names: []string{"ZZZ_TYPED"}, added: map[string]string{"ZZZ_TYPED": lmTok}},
		{name: "another value saved from the form", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_SAVED")}, session: []SessionSecret{{Name: "ZZZ_SAVED", Value: []byte("zzz-saved")}}, warnings: []string{refused(lmKey, taken)}, added: map[string]string{"ZZZ_SAVED": "zzz-saved"}},
		{name: "a move and a saved value of another name", why: "both writes of one form land", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_A")}, session: []SessionSecret{{Name: "ZZZ_SAVED", Value: []byte("zzz-saved")}}, names: []string{"ZZZ_A"}, added: map[string]string{"ZZZ_A": lmTok, "ZZZ_SAVED": "zzz-saved"}},
		{name: "two moves to one name, two values", why: "scenario 7: the second is refused, the first goes", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ_A"), lmMove(lmKeyB, "ZZZ_A")}, names: []string{"ZZZ_A"}, added: map[string]string{"ZZZ_A": lmTok}, warnings: []string{refused(lmKeyB, taken)}},
		{name: "empty name", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "")}, warnings: []string{refused(lmKey, badName)}},
		{name: "digit first", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "1ZZZ")}, warnings: []string{refused(lmKey, badName)}},
		{name: "a dash", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, "ZZZ-A")}, warnings: []string{refused(lmKey, badName)}},
		{name: "the token pasted as the name", why: "ADR-0463 D4: the refusal does not repeat it", moves: []LeakMoveAnswer{lmMove(lmKey, lmTok2)}, warnings: []string{refused(lmKey, badName)}},
		{name: "the value itself as the name", why: "ADR-0463 D4", moves: []LeakMoveAnswer{lmMove(lmKey, lmTok)}, warnings: []string{refused(lmKey, badName)}},
		{name: "no such header any more", why: "ADR-0463 D7", moves: []LeakMoveAnswer{lmMove("includes[5].headers.X-A", "ZZZ_A")}, warnings: []string{refused("includes[5].headers.X-A", gone)}},
		{name: "the broken one first", why: "every answer is tried", moves: []LeakMoveAnswer{lmMove(lmKey, "1ZZZ"), lmMove(lmKeyB, "ZZZ_B")}, names: []string{"", "ZZZ_B"}, added: map[string]string{"ZZZ_B": lmTok2}, warnings: []string{refused(lmKey, badName)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stored := map[string]string{"ZZZ_SAME": lmTok, "ZZZ_OTHER": "zzz-other"}
			src := lmConfig() + tc.decls
			root := lmRepo(t, src, stored)
			first := lmCheck(t, lmOptions(root, lmEnv), CheckFlags{}, nil, nil)
			before, serial, _ := lmStore(t, root)
			opts := lmOptions(root, lmEnv)
			opts.Vars = tc.typed

			got := lmCheck(t, opts, CheckFlags{Session: &SessionSecrets{Save: tc.session}}, first.answers, nil, tc.moves...)

			if diff := cmp.Diff(tc.warnings, got.warnings); diff != "" {
				t.Errorf("why: %s\nwarnings (-want +got):\n%s", tc.why, diff)
			}
			want := src
			if len(tc.names) > 0 {
				want = lmMoved(want, tc.names...)
			}
			if diff := cmp.Diff(want, string(lmRead(t, root, ".glci/config.yml"))); diff != "" {
				t.Errorf("why: %s\nconfig.yml (-want +got):\n%s", tc.why, diff)
			}
			for name, value := range tc.added {
				stored[name] = value
			}
			after, now, values := lmStore(t, root)
			if diff := cmp.Diff(stored, values); diff != "" {
				t.Errorf("why: %s\nstore (-want +got):\n%s", tc.why, diff)
			}
			if len(tc.added) == 0 && (!bytes.Equal(before, after) || now != serial) {
				t.Errorf("why: %s\nsecrets.enc was rewritten", tc.why)
			}
		})
	}
}

func TestCheckMoveWithoutAnEarlierReadWritesNothing(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	before, _, _ := lmStore(t, root)

	got := lmCheck(t, lmOptions(root, lmEnv), CheckFlags{}, nil, nil, lmMove(lmKey, "ZZZ_A"))

	want := []string{"sec.leak: " + lmKey + " is not moved: no earlier run read config.yml"}
	if diff := cmp.Diff(want, got.warnings); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
	if after, _, _ := lmStore(t, root); !bytes.Equal(before, after) || string(lmRead(t, root, ".glci/config.yml")) != lmConfig() {
		t.Error("a file changed")
	}
}

func TestCheckMoveOverAConfigEditedSinceItWasRead(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	opts := lmOptions(root, lmEnv)
	first := lmCheck(t, opts, CheckFlags{}, nil, nil)
	before, _, _ := lmStore(t, root)
	edited := lmConfig() + "# by hand\n"
	lmWrite(t, root, ".glci/config.yml", edited)

	got := lmCheck(t, opts, CheckFlags{}, first.answers, nil, lmMove(lmKey, "ZZZ_A"))

	want := []string{"sec.leak: " + lmKey + " is not moved: .glci/config.yml changed on disk since this run read it"}
	if diff := cmp.Diff(want, got.warnings); diff != "" {
		t.Errorf("why: ADR-0463 D6\nwarnings (-want +got):\n%s", diff)
	}
	if after, _, _ := lmStore(t, root); !bytes.Equal(before, after) || string(lmRead(t, root, ".glci/config.yml")) != edited {
		t.Error("why: ADR-0463 D6: a refusal before the write changes no file")
	}
}

func TestCheckMoveThroughASymlinkedConfigWritesNothing(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	link := config.ConfigPath(root)
	target := filepath.Join(root, "zzz-config.yml")
	if err := os.Rename(link, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink (%v): on Windows this needs Developer Mode; the case is obligatory in the Linux job of CI", err)
	}
	opts := lmOptions(root, lmEnv)
	first := lmCheck(t, opts, CheckFlags{}, nil, nil)
	before, _, _ := lmStore(t, root)

	got := lmCheck(t, opts, CheckFlags{}, first.answers, nil, lmMove(lmKey, "ZZZ_A"))

	want := []string{"sec.leak: " + lmKey + " is not moved: config.yml is a symbolic link; edit its target by hand"}
	if diff := cmp.Diff(want, got.warnings); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is not a link any more: %v", err)
	}
	if data := lmRead(t, root, "zzz-config.yml"); string(data) != lmConfig() {
		t.Errorf("the target changed: %q", data)
	}
	if after, _, _ := lmStore(t, root); !bytes.Equal(before, after) {
		t.Error("secrets.enc changed")
	}
}

func TestCheckMovePasswordComesFromTheSameForm(t *testing.T) {
	t.Parallel()

	closed := []string{"sec.leak: " + lmKey + " is not moved: the secrets store is closed"}
	tests := []struct {
		name     string
		why      string
		password string
		warnings []string
	}{
		{name: "right", why: "ADR-0463 D8: the password and the move fire in one run", password: lmMaster},
		{name: "wrong", why: "ADR-0463 D8", password: "zzz-wrong", warnings: closed},
		{name: "none", why: "ADR-0463 D8", warnings: closed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := lmRepo(t, lmConfig(), map[string]string{})
			first := lmCheck(t, lmOptions(root), CheckFlags{}, nil, nil)
			if got := first.leak(t).Fixes; len(got) != 2 || got[0].Kind != check.FixPromptChoice {
				t.Fatalf("why: ADR-0463 D8: a closed store still offers the move\nfixes = %+v", got)
			}
			before, _, _ := lmStore(t, root)

			got := lmCheck(t, lmOptions(root), CheckFlags{Session: &SessionSecrets{Password: []byte(tc.password)}}, first.answers, nil, lmMove(lmKey, "ZZZ_A"))

			if diff := cmp.Diff(tc.warnings, got.warnings); diff != "" {
				t.Errorf("why: %s\nwarnings (-want +got):\n%s", tc.why, diff)
			}
			want := lmConfig()
			if tc.warnings == nil {
				want = lmMoved(want, "ZZZ_A")
			}
			if data := lmRead(t, root, ".glci/config.yml"); string(data) != want {
				t.Errorf("why: %s\nconfig.yml = %q", tc.why, data)
			}
			after, _, values := lmStore(t, root)
			if tc.warnings == nil && values["ZZZ_A"] != lmTok {
				t.Errorf("why: %s\nstore lacks the value", tc.why)
			}
			if tc.warnings != nil && !bytes.Equal(before, after) {
				t.Errorf("why: %s\nsecrets.enc changed", tc.why)
			}
		})
	}
}

func TestCheckFixturesMovesOnce(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	for _, name := range []string{"fx/a.yml", "fx/b.yml"} {
		lmWrite(t, root, name, "build:\n  script: [echo zzz]\n")
	}
	run := func(prev *StrategyAnswers, moves ...LeakMoveAnswer) (CheckSuite, *StrategyAnswers, string) {
		s := NewStrategyAnswers(prev)
		s.Moves = moves
		sink := &lmSink{t: t}
		suite := CheckFixtures(context.Background(), lmOptions(root, lmEnv), CheckFlags{Prompt: true, Strategies: s}, []string{"fx/a.yml", "fx/b.yml"}, nil, lmEmitter(sink))
		if suite.Err != nil || len(suite.Sections) != 2 {
			t.Fatalf("CheckFixtures = %v, %d sections", suite.Err, len(suite.Sections))
		}
		lmNoValue(t, sink.all.String())

		return suite, s, sink.all.String()
	}
	_, first, _ := run(nil)
	_, before, _ := lmStore(t, root)

	suite, second, stream := run(first, lmMove(lmKey, "ZZZ_A"), lmMove("includes[9].headers.X-A", "ZZZ_C"))

	if got := strings.Count(stream, "includes[9].headers.X-A is not moved"); got != 1 {
		t.Errorf("why: ADR-0463 D12: the moves run once\nthe refusal is printed %d times", got)
	}
	if _, serial, values := lmStore(t, root); serial != before+1 || values["ZZZ_A"] != lmTok {
		t.Errorf("why: ADR-0463 D12: one write of secrets.enc\nserial %d, was %d", serial, before)
	}
	for _, sec := range suite.Sections {
		seen := false
		for _, o := range sec.Checks {
			if o.Spec.ID != check.SecLeak {
				continue
			}
			seen = true
			if !strings.Contains(o.Result.Detail, lmReminder("ZZZ_A", "ZZZ_A")) {
				t.Errorf("why: ADR-0463 D9: %s lacks the reminder: %q", sec.Fixture, o.Result.Detail)
			}
		}
		if !seen {
			t.Errorf("%s has no sec.leak", sec.Fixture)
		}
	}
	_, _, again := run(second, lmMove(lmKey, "ZZZ_A"))
	if strings.Contains(again, "is not moved") {
		t.Errorf("why: ADR-0463 D7: a field moved in this session is silent\n%s", again)
	}
}

type lmWaitHook struct {
	context.Context
	onWait   func()
	once     sync.Once
	released bool
	polls    int
	cancel   bool
}

// The lock asks Done only while it waits, which puts the hook between the check of the store and its write
func (h *lmWaitHook) Done() <-chan struct{} {
	h.once.Do(func() {
		h.onWait()
		h.released = true
	})

	return nil
}

func (h *lmWaitHook) Err() error {
	if h.released {
		if h.polls++; h.polls > 1 && h.cancel {
			return context.Canceled
		}
	}

	return nil
}

type lmDirect struct {
	root   string
	opts   LintOptions
	source *secretSource
}

func lmOpened(t *testing.T, root string) lmDirect {
	t.Helper()

	source := envSecretSource(context.Background(), []string{lmEnv}, nil)
	if st, err := source.open(root); err != nil || st.Vault == nil {
		t.Fatalf("opening the store: %v, %v", err, st.Err)
	}
	t.Cleanup(source.wipe)

	return lmDirect{root: root, opts: lmOptions(root, lmEnv), source: source}
}

func (d lmDirect) move(ctx context.Context, t *testing.T, moves ...LeakMoveAnswer) (*StrategyAnswers, []string) {
	t.Helper()

	s := &StrategyAnswers{Moves: moves, seen: config.SnapshotOf(true, lmRead(t, d.root, ".glci/config.yml")), known: true}
	list := moveLeaks(ctx, d.opts, d.source, nil, s)
	var out []string
	for _, w := range list.Errs {
		out = append(out, w.Code+": "+w.Msg)
	}
	lmNoValue(t, strings.Join(out, "\n"))

	return s, out
}

func (d lmDirect) betweenTheWrites(t *testing.T, edit func()) *lmWaitHook {
	t.Helper()

	unlock, err := config.LockSecretsStore(context.Background(), d.root)
	if err != nil {
		t.Fatalf("LockSecretsStore: %v", err)
	}

	return &lmWaitHook{Context: context.Background(), onWait: func() { edit(); unlock() }}
}

func TestMoveLeaksConfigEditedBetweenTheWritesAndTheRetry(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	d := lmOpened(t, root)
	edited := lmConfig() + "# by hand\n"
	hook := d.betweenTheWrites(t, func() { lmWrite(t, root, ".glci/config.yml", edited) })

	s, warnings := d.move(hook, t, lmMove(lmKey, "ZZZ_A"))

	if !hook.released {
		t.Fatal("setup: the write of the store never waited for the lock")
	}
	want := []string{"sec.leak: " + lmKey + ": the value is in secrets.enc as ZZZ_A, but config.yml still holds it: .glci/config.yml changed on disk since this run read it; pick the move again with the same name"}
	if diff := cmp.Diff(want, warnings); diff != "" {
		t.Errorf("why: ADR-0463 D6\nwarnings (-want +got):\n%s", diff)
	}
	if got := string(lmRead(t, root, ".glci/config.yml")); got != edited {
		t.Errorf("why: ADR-0463 D6: no rollback and no overwrite\nconfig.yml = %q", got)
	}
	store, serial, values := lmStore(t, root)
	if values["ZZZ_A"] != lmTok {
		t.Errorf("why: ADR-0463 D6: the value is in both files\nstore lacks ZZZ_A")
	}
	if len(s.moved) != 0 {
		t.Errorf("moved = %+v, want none", s.moved)
	}

	_, warnings = lmOpened(t, root).move(context.Background(), t, lmMove(lmKey, "ZZZ_A"))

	if len(warnings) != 0 {
		t.Fatalf("retry: warnings = %q", warnings)
	}
	if got := string(lmRead(t, root, ".glci/config.yml")); got != lmMoved(edited, "ZZZ_A") {
		t.Errorf("why: ADR-0463 D6: the retry finishes the move\nconfig.yml = %q", got)
	}
	if again, now, _ := lmStore(t, root); now != serial || !bytes.Equal(store, again) {
		t.Errorf("why: ADR-0463 D6: no second write of the store\nserial %d, was %d", now, serial)
	}
}

func TestMoveLeaksCancelAfterTheLockIsNotAnInterruption(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	d := lmOpened(t, root)
	hook := d.betweenTheWrites(t, func() {})
	hook.cancel = true

	_, warnings := d.move(hook, t, lmMove(lmKey, "ZZZ_A"))

	if len(warnings) != 0 || hook.Err() == nil {
		t.Fatalf("setup: warnings %q, context canceled %v", warnings, hook.Err())
	}
	if got := string(lmRead(t, root, ".glci/config.yml")); got != lmMoved(lmConfig(), "ZZZ_A") {
		t.Errorf("why: ADR-0463 D6: a cancel after the store is written does not stop the config write\n%q", got)
	}
}

func TestMoveLeaksStoreChangedUnderTheOpenVault(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	d := lmOpened(t, root)
	f, err := secrets.Parse(lmRead(t, root, ".glci/secrets.enc"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.Unlock([]byte(lmMaster))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Set("ZZZ_ELSE", secrets.Secret{Value: []byte("zzz")}); err != nil {
		t.Fatal(err)
	}
	data, err := other.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSecretsStore(root, data); err != nil {
		t.Fatal(err)
	}

	_, warnings := d.move(context.Background(), t, lmMove(lmKey, "ZZZ_A"), lmMove(lmKeyB, "ZZZ_B"))

	want := []string{
		"sec.leak: " + lmKey + " is not moved: " + errStoreChanged.Error(),
		"sec.leak: " + lmKeyB + " is not moved: " + errStoreChanged.Error(),
	}
	if diff := cmp.Diff(want, warnings); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
	if got := d.source.state.Vault.Names(); slices.Contains(got, "ZZZ_A") || slices.Contains(got, "ZZZ_B") {
		t.Errorf("why: ADR-0463 D6: the names leave the open vault\nnames = %v", got)
	}
	if !bytes.Equal(lmRead(t, root, ".glci/secrets.enc"), data) || string(lmRead(t, root, ".glci/config.yml")) != lmConfig() {
		t.Error("why: ADR-0463 D6: a failed store write changes no file")
	}
}

func TestMoveLeaksGoesOnWhenTheSerialMarkFails(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	d := lmOpened(t, root)
	mark := config.SecretsSerialPath(root)
	if err := os.RemoveAll(mark); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mark, "zzz"), 0o700); err != nil {
		t.Fatal(err)
	}

	_, warnings := d.move(context.Background(), t, lmMove(lmKey, "ZZZ_A"))

	const prefix = "sec.store: saved ZZZ_A to secrets.enc, but the secrets.serial mark is not updated: "
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], prefix) || strings.Contains(warnings[0], "\n") {
		t.Errorf("why: ADR-0463 D6\nwarnings = %q", warnings)
	}
	if got := string(lmRead(t, root, ".glci/config.yml")); got != lmMoved(lmConfig(), "ZZZ_A") {
		t.Errorf("why: ADR-0463 D6: the move is not stopped\n%q", got)
	}
	if !slices.Contains(d.source.state.Vault.Names(), "ZZZ_A") {
		t.Error("the name left the open vault although secrets.enc holds it")
	}
}

func TestMoveLeaksConfigWriteFailsOnAHeldFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to rename over an open file; on Unix the config write cannot be failed apart from the store write in the same directory")
	}

	root := lmRepo(t, lmConfig(), map[string]string{})
	d := lmOpened(t, root)
	held, err := os.Open(config.ConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })

	_, warnings := d.move(context.Background(), t, lmMove(lmKey, "ZZZ_A"))

	const (
		head = "sec.leak: " + lmKey + ": the value is in secrets.enc as ZZZ_A, but config.yml still holds it: "
		tail = "; pick the move again with the same name"
	)
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], head) || !strings.HasSuffix(warnings[0], tail) || len(warnings[0]) == len(head+tail) {
		t.Fatalf("why: ADR-0463 D6\nwarnings = %q", warnings)
	}
	if got := string(lmRead(t, root, ".glci/config.yml")); got != lmConfig() {
		t.Errorf("config.yml = %q", got)
	}
	if left, err := filepath.Glob(filepath.Join(root, ".glci", "config-*.tmp")); err != nil || len(left) != 0 {
		t.Errorf("temporary files left: %v %v", left, err)
	}
	if _, _, values := lmStore(t, root); values["ZZZ_A"] != lmTok {
		t.Error("store lacks the value")
	}
}

func TestStrategyAnswersKnowWhenTheNumbersShownAreStale(t *testing.T) {
	t.Parallel()

	wrote := func(offered bool) *StrategyAnswers {
		return &StrategyAnswers{Written: []int{0}, ran: true, offered: offered}
	}
	tests := []struct {
		name string
		why  string
		prev *StrategyAnswers
		late bool
		want bool
	}{
		{name: "first run", why: "nothing was renumbered", late: true},
		{name: "written and shown", why: "ADR-0463 D7: the form has seen the new numbers", prev: wrote(true)},
		{name: "written, answered late", why: "ADR-0463 D7", prev: wrote(true), late: true, want: true},
		{name: "written and never shown", why: "the run stopped before sec.leak", prev: wrote(false), want: true},
		{name: "still not shown a run later", why: "a second run that stopped early does not show them either", prev: NewStrategyAnswers(wrote(false)), want: true},
		{name: "no rule written, answered late", why: "nothing was renumbered", prev: &StrategyAnswers{ran: true, offered: true}, late: true},
	}
	for _, tc := range tests {
		if tc.name == "still not shown a run later" {
			tc.prev.noteRun()
		}
		s := NewStrategyAnswers(tc.prev)
		s.Late = tc.late
		if got := s.stale(); got != tc.want {
			t.Errorf("why: %s\n%s: stale = %v, want %v", tc.why, tc.name, got, tc.want)
		}
	}
}

func TestMoveLeaksRetryAfterAFailedStoreWrite(t *testing.T) {
	t.Parallel()

	root := lmRepo(t, lmConfig(), map[string]string{})
	d := lmOpened(t, root)
	_, before, _ := lmStore(t, root)
	store := config.SecretsStorePath(root)
	var release func()
	if runtime.GOOS == "windows" {
		held, err := os.Open(store)
		if err != nil {
			t.Fatal(err)
		}
		release = func() { _ = held.Close() }
	} else {
		if os.Geteuid() == 0 {
			t.Skip("root writes into a read-only directory, so the store write cannot be failed")
		}
		unlock, err := config.LockSecretsStore(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		dir := filepath.Dir(store)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		release = func() { _ = os.Chmod(dir, 0o700) }
	}
	t.Cleanup(release)

	_, warnings := d.move(context.Background(), t, lmMove(lmKey, "ZZZ_A"))

	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "sec.leak: "+lmKey+" is not moved: ") {
		t.Fatalf("why: ADR-0463 D6\nwarnings = %q", warnings)
	}
	if string(lmRead(t, root, ".glci/config.yml")) != lmConfig() || slices.Contains(d.source.state.Vault.Names(), "ZZZ_A") {
		t.Errorf("why: ADR-0463 D6: a failed store write changes neither the file nor the open vault")
	}
	release()

	_, warnings = d.move(context.Background(), t, lmMove(lmKey, "ZZZ_A"))

	if len(warnings) != 0 {
		t.Fatalf("why: the same vault writes on after a failed write\nwarnings = %q", warnings)
	}
	if _, serial, values := lmStore(t, root); serial != before+1 || values["ZZZ_A"] != lmTok {
		t.Errorf("serial %d, was %d; stored %v", serial, before, values["ZZZ_A"] == lmTok)
	}
}

func TestCheckMoveAfterARunThatWroteARuleAndStoppedShort(t *testing.T) {
	t.Parallel()

	rule := func(s *StrategyAnswers) {
		s.Answers = []StrategyAnswer{{Field: "includes.remote:https://zzz.example/ci/new.yml", Value: "skip", Fields: map[string]string{"reason": "zzz"}}}
	}
	const moved = "includes[1].headers.X-A"
	refusal := []string{"sec.leak: " + moved + " is not moved: the include rules changed after it was picked; pick it again"}

	tests := []struct {
		name     string
		why      string
		fixtures bool
	}{
		{name: "the run stops after the write", why: "ADR-0463 D7: the form never saw the new numbers"},
		{name: "and a fixtures run stops before any section", why: "a second run that shows nothing does not show them either", fixtures: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := lmRepo(t, lmConfig(), map[string]string{})
			opts := lmOptions(root, lmEnv)
			first := lmCheck(t, opts, CheckFlags{}, nil, nil)

			cut := NewStrategyAnswers(first.answers)
			rule(cut)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			res, err := Check(ctx, opts, CheckFlags{Prompt: true, Strategies: cut}, nil, lmEmitter(&lmSink{t: t}))
			if err == nil || len(res.Checks) != 0 || len(cut.Written) != 1 {
				t.Fatalf("setup: the run must write the rule and stop before the checks: %v, %d checks, written %v", err, len(res.Checks), cut.Written)
			}
			last := cut
			if tc.fixtures {
				last = NewStrategyAnswers(cut)
				suite := CheckFixtures(context.Background(), opts, CheckFlags{Prompt: true, Strategies: last}, []string{"zzz-none/*.yml"}, nil, lmEmitter(&lmSink{t: t}))
				if len(suite.Sections) != 0 {
					t.Fatalf("setup: %d sections", len(suite.Sections))
				}
			}
			written := string(lmRead(t, root, ".glci/config.yml"))

			got := lmCheck(t, opts, CheckFlags{}, last, nil, lmMove(moved, "ZZZ_A"))

			if diff := cmp.Diff(refusal, got.warnings); diff != "" {
				t.Errorf("why: %s\nwarnings (-want +got):\n%s", tc.why, diff)
			}
			if now := string(lmRead(t, root, ".glci/config.yml")); now != written {
				t.Errorf("why: %s\nconfig.yml changed:\n%s", tc.why, now)
			}

			control := lmCheck(t, opts, CheckFlags{}, got.answers, nil, lmMove(moved, "ZZZ_A"))
			if len(control.warnings) != 0 || !strings.Contains(string(lmRead(t, root, ".glci/config.yml")), "@secret:ZZZ_A") {
				t.Errorf("control: once a run has shown sec.leak the same answer moves\nwarnings = %q", control.warnings)
			}
		})
	}
}
