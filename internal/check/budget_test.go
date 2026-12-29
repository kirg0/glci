package check_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/model"
)

const budgetCause = "the 30s budget of network checks ran out"

type silentRegistry struct {
	answers map[string]time.Duration

	mu    sync.Mutex
	asked []string
}

func (r *silentRegistry) Login(ctx context.Context, ref string) (check.LoginResult, error) {
	r.mu.Lock()
	r.asked = append(r.asked, ref)
	r.mu.Unlock()
	if after, ok := r.answers[ref]; ok {
		time.Sleep(after)

		return check.LoginResult{}, nil
	}
	<-ctx.Done()

	return check.LoginResult{}, ctx.Err()
}

func (r *silentRegistry) RateLimit(ctx context.Context) (check.RateLimit, error) {
	<-ctx.Done()

	return check.RateLimit{}, ctx.Err()
}

func (r *silentRegistry) Manifest(context.Context, string) (check.RegistryManifest, error) {
	var none check.RegistryManifest

	return none, errors.New("no manifest is declared")
}

func imagesOf(refs ...string) *model.Pipeline {
	p := &model.Pipeline{Jobs: map[string]*model.Job{}}
	for i, ref := range refs {
		name := fmt.Sprintf("j%d", i)
		p.Order = append(p.Order, name)
		p.Jobs[name] = &model.Job{Name: name, Image: &model.Image{Name: ref}}
	}

	return p
}

func silentHosts() []string {
	return []string{"r1.example.com/a", "r2.example.com/a", "r3.example.com/a", "r4.example.com/a", "r5.example.com/a"}
}

func connectionStep(t *testing.T, id check.ID) check.Step {
	t.Helper()

	for _, c := range check.ConnectionChecks() {
		if c.ID == id {
			return check.Step{Check: c}
		}
	}
	t.Fatalf("check.ConnectionChecks has no %s", id)

	return check.Step{}
}

func madeStep(id check.ID, group check.Group, keys []check.ResourceKey, run func(context.Context, *check.Env) check.Result, deps ...check.ID) check.Step {
	st := step(id, check.SeverityWarn, run, deps...)
	st.Group = group
	if keys != nil {
		st.Resources = func(*check.Env) []check.ResourceKey { return keys }
	}

	return st
}

func outcomeOf(t *testing.T, outcomes []check.Outcome, id check.ID) check.Result {
	t.Helper()

	for _, o := range outcomes {
		if o.Spec.ID == id {
			return o.Result
		}
	}
	t.Fatalf("no outcome of %s among %v", id, rows(outcomes))

	return check.Result{}
}

func budgetLines(long string) []string {
	var out []string
	for line := range strings.SplitSeq(long, "\n") {
		if strings.Contains(line, budgetCause) {
			out = append(out, line)
		}
	}

	return out
}

func budgetLine(host string) string {
	return host + ": could not be asked: " + budgetCause
}

// Probes outlive the check up to their class timeout: the bubble has to wait for them
func drainProbes() {
	time.Sleep(time.Hour)
}

func TestConnectionsBudgetEndsTheWaitForSilentRegistries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(silentHosts()...), Registry: &silentRegistry{}})
		start := time.Now()
		outcomes, err := check.Run(t.Context(), []check.Step{connectionStep(t, check.RegAuth)}, env, check.RunOptions{})
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
		if d := time.Since(start); d != 30*time.Second {
			t.Errorf("five silent registries took %v, want the 30s budget and not the 50s of five timeouts", d)
		}
		got := outcomeOf(t, outcomes, check.RegAuth)
		if got.Status != check.StatusFail || got.Reason != check.SkipReasonNone {
			t.Errorf("reg.auth = %v/%v %q, want fail and no skip reason", got.Status, got.Reason, got.Detail)
		}
		lines := budgetLines(got.Long)
		for _, want := range []string{budgetLine("r4.example.com"), budgetLine("r5.example.com")} {
			if !slices.Contains(lines, want) {
				t.Errorf("Long holds no line %q:\n%s", want, got.Long)
			}
		}
		for _, own := range []string{"r1.example.com", "r2.example.com"} {
			if slices.Contains(lines, budgetLine(own)) {
				t.Errorf("%s ran into its own timeout and is reported as out of budget:\n%s", own, got.Long)
			}
		}
		drainProbes()
	})
}

func TestConnectionsBudgetBelongsToRunAndNotToTheCheck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(silentHosts()...), Registry: &silentRegistry{}})
		start := time.Now()
		got := connectionStep(t, check.RegAuth).Run(t.Context(), env)
		if d := time.Since(start); d != 50*time.Second {
			t.Errorf("control: the check without Run took %v, want 50s, five timeouts of 10s", d)
		}
		if lines := budgetLines(got.Long); len(lines) != 0 {
			t.Errorf("control: lines of a budget nobody started: %v", lines)
		}
		drainProbes()
	})
}

func TestConnectionsBudgetStartsAtTheFirstCheckWithResources(t *testing.T) {
	t.Parallel()

	sleeps := func(ctx context.Context, _ *check.Env) check.Result {
		if _, bounded := ctx.Deadline(); bounded {
			return check.Result{Status: check.StatusFail, Detail: "a check without resources got a deadline"}
		}
		time.Sleep(20 * time.Second)

		return check.Result{Status: check.StatusPass}
	}
	tests := []struct {
		name  string
		group check.Group
		why   string
	}{
		{"after a dependency of another group", check.GroupEnvironment, "the time before the first network check is not spent"},
		{"after a check of group C without resources", check.GroupConnections, "a check that asks no resource does not start the clock"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				reg := connectionStep(t, check.RegAuth)
				reg.DependsOn = []check.ID{"zzz.before"}
				env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(silentHosts()...), Registry: &silentRegistry{}})
				start := time.Now()
				outcomes, err := check.Run(t.Context(), []check.Step{madeStep("zzz.before", tc.group, nil, sleeps), reg}, env, check.RunOptions{})
				if err != nil {
					t.Fatalf("Run = %v", err)
				}
				if d := time.Since(start); d != 50*time.Second {
					t.Errorf("why: %s\nthe run took %v, want 20s of the first check and 30s of budget", tc.why, d)
				}
				if got := outcomeOf(t, outcomes, "zzz.before"); got.Status != check.StatusPass {
					t.Errorf("zzz.before = %v %q", got.Status, got.Detail)
				}
				drainProbes()
			})
		})
	}
}

func TestConnectionsBudgetIsSharedByTheChecksOfTheGroup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		refs := append([]string{"alpine"}, silentHosts()[:4]...)
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(refs...), Registry: &silentRegistry{}})
		start := time.Now()
		plan := []check.Step{connectionStep(t, check.RegAuth), connectionStep(t, check.RegRatelimit)}
		outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{Parallelism: 1})
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
		if d := time.Since(start); d != 30*time.Second {
			t.Errorf("both checks took %v, want one budget of 30s", d)
		}
		got := outcomeOf(t, outcomes, check.RegRatelimit)
		want := "Docker Hub could not be asked for its rate limit: " + budgetCause
		if got.Status != check.StatusFail || got.Detail != want {
			t.Errorf("reg.ratelimit = %v %q, want fail %q", got.Status, got.Detail, want)
		}
		drainProbes()
	})
}

func TestConnectionsBudgetCoversTheWaitForAHostSlot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		keys := []check.ResourceKey{check.ImageKey("r.example.com/held", "")}
		holder := madeStep("zzz.holder", check.GroupRunnable, keys, func(ctx context.Context, e *check.Env) check.Result {
			var wg sync.WaitGroup
			for i := range 4 {
				wg.Go(func() {
					_, err := e.Resource(ctx, check.ImageKey(fmt.Sprintf("r.example.com/i%d", i), ""), func(context.Context) (check.Probe, error) {
						time.Sleep(time.Minute)

						return check.Probe{Status: check.StatusPass}, nil
					})
					if err != nil {
						t.Errorf("image probe %d: %v; the budget of group C must not reach it", i, err)
					}
				})
			}
			wg.Wait()

			return check.Result{Status: check.StatusPass}
		})
		delay := madeStep("zzz.delay", check.GroupEnvironment, nil, func(context.Context, *check.Env) check.Result {
			time.Sleep(time.Second)

			return check.Result{Status: check.StatusPass}
		})
		reg := connectionStep(t, check.RegAuth)
		reg.DependsOn = []check.ID{"zzz.delay"}
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf("r.example.com/app"), Registry: &silentRegistry{}})
		outcomes, err := check.Run(t.Context(), []check.Step{holder, delay, reg}, env, check.RunOptions{Parallelism: 3})
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
		got := outcomeOf(t, outcomes, check.RegAuth)
		if diff := cmp.Diff([]string{budgetLine("r.example.com")}, budgetLines(got.Long)); diff != "" || got.Status != check.StatusFail {
			t.Errorf("reg.auth = %v, lines of the budget (-want +got):\n%s\nLong:\n%s", got.Status, diff, got.Long)
		}
		if got.Duration != 30*time.Second {
			t.Errorf("reg.auth waited for a slot %v, want 30s", got.Duration)
		}
		drainProbes()
	})
}

func TestConnectionsBudgetLeavesTheOtherGroupsAlone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		slow := func(key check.ResourceKey) func(context.Context, *check.Env) check.Result {
			return func(ctx context.Context, e *check.Env) check.Result {
				if _, bounded := ctx.Deadline(); bounded {
					return check.Result{Status: check.StatusFail, Detail: "a deadline on a check outside group C"}
				}
				time.Sleep(40 * time.Second)
				_, err := e.Resource(ctx, key, func(context.Context) (check.Probe, error) {
					return check.Probe{Status: check.StatusPass}, nil
				})
				if err != nil {
					return check.Result{Status: check.StatusFail, Detail: err.Error()}
				}

				return check.Result{Status: check.StatusPass}
			}
		}
		network := check.ResourceKey("net:zzz.example.com")
		image := check.ImageKey("img.example.com/a", "")
		plan := []check.Step{
			connectionStep(t, check.RegAuth),
			madeStep(check.EnvNetwork, check.GroupEnvironment, []check.ResourceKey{network}, slow(network)),
			madeStep(check.ImgPresent, check.GroupRunnable, []check.ResourceKey{image}, slow(image)),
		}
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(silentHosts()...), Registry: &silentRegistry{}})
		outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{Parallelism: 3})
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
		for _, id := range []check.ID{check.EnvNetwork, check.ImgPresent} {
			if got := outcomeOf(t, outcomes, id); got.Status != check.StatusPass {
				t.Errorf("%s = %v %q, want pass after the budget of group C is spent", id, got.Status, got.Detail)
			}
		}
		drainProbes()
	})
}

func TestConnectionsBudgetStillServesACachedAnswer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		refs := append([]string{"a.example.com/a"}, silentHosts()...)
		registry := &silentRegistry{answers: map[string]time.Duration{"a.example.com/a": 0}}
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(refs...), Registry: registry})
		var cached check.Probe
		var cachedErr, freshErr error
		keys := []check.ResourceKey{"registry:a.example.com"}
		late := madeStep("zzz.late", check.GroupConnections, keys, func(ctx context.Context, e *check.Env) check.Result {
			cached, cachedErr = e.Resource(ctx, "registry:a.example.com", func(context.Context) (check.Probe, error) {
				t.Error("the cached answer was probed again")

				return check.Probe{Status: check.StatusFail}, nil
			})
			_, freshErr = e.Resource(ctx, "registry:fresh.example.com", func(context.Context) (check.Probe, error) {
				t.Error("a probe started after the budget ran out")

				return check.Probe{Status: check.StatusPass}, nil
			})

			return check.Result{Status: check.StatusPass}
		})
		if _, err := check.Run(t.Context(), []check.Step{connectionStep(t, check.RegAuth), late}, env, check.RunOptions{Parallelism: 1}); err != nil {
			t.Fatalf("Run = %v", err)
		}
		if cachedErr != nil || cached.Status != check.StatusPass {
			t.Errorf("cached answer after the budget = %v, %v, want the pass reg.auth got", cached.Status, cachedErr)
		}
		if freshErr == nil || freshErr.Error() != budgetCause {
			t.Errorf("an unasked resource after the budget = %v, want %q", freshErr, budgetCause)
		}
		drainProbes()
	})
}

func TestASecondRunGetsABudgetOfItsOwn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var refs []string
		for i := range 9 {
			refs = append(refs, fmt.Sprintf("r%d.example.com/a", i+1))
		}
		// r1 answers off the grid of 10s, so the first run never ties a class timeout with the budget
		registry := &silentRegistry{answers: map[string]time.Duration{refs[0]: 5 * time.Second}}
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(refs...), Registry: registry})
		plan := []check.Step{connectionStep(t, check.RegAuth)}
		if _, err := check.Run(t.Context(), plan, env, check.RunOptions{}); err != nil {
			t.Fatalf("Run = %v", err)
		}
		drainProbes()

		start := time.Now()
		outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
		if err != nil {
			t.Fatalf("second Run = %v", err)
		}
		if d := time.Since(start); d != 30*time.Second {
			t.Errorf("the second run took %v, want a budget of 30s over r5..r9, which the first never asked", d)
		}
		got := outcomeOf(t, outcomes, check.RegAuth)
		for _, host := range []string{"r5.example.com", "r6.example.com"} {
			want := host + ": could not be asked: " + context.DeadlineExceeded.Error()
			if !strings.Contains(got.Long, want) {
				t.Errorf("Long of the second run holds no line %q:\n%s", want, got.Long)
			}
		}
		lines := budgetLines(got.Long)
		for _, want := range []string{budgetLine("r8.example.com"), budgetLine("r9.example.com")} {
			if !slices.Contains(lines, want) {
				t.Errorf("Long of the second run holds no line %q:\n%s", want, got.Long)
			}
		}
		drainProbes()
	})
}

func TestACancelledRunDropsTheCheckUnderTheBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := check.NewEnv(check.EnvOptions{Pipeline: imagesOf(silentHosts()...), Registry: &silentRegistry{}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(5*time.Second, cancel)

		start := time.Now()
		outcomes, err := check.Run(ctx, []check.Step{connectionStep(t, check.RegAuth)}, env, check.RunOptions{})
		if !errors.Is(err, context.Canceled) || len(outcomes) != 0 {
			t.Errorf("Run = %v, %v, want no outcome and context.Canceled", rows(outcomes), err)
		}
		if d := time.Since(start); d != 5*time.Second {
			t.Errorf("the cancelled run returned after %v, want 5s", d)
		}
		drainProbes()
	})
}
