package check

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWithinReturnsAtTheDeadline(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	v, err := within(ctx, func() (string, error) {
		<-release

		return "late", nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("within = %q, %v; want %v", v, err, context.DeadlineExceeded)
	}
	if v != "" {
		t.Errorf("within returned %q past the deadline, want the zero value", v)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("within returned after %s, want it at the deadline of 30ms", took)
	}
}

func TestWithinPassesTheAnswer(t *testing.T) {
	t.Parallel()

	errRead := errors.New("read failed")
	tests := []struct {
		name    string
		read    func() (int, error)
		want    int
		wantErr string
	}{
		{name: "value", read: func() (int, error) { return 7, nil }, want: 7},
		{name: "error", read: func() (int, error) { return 0, errRead }, wantErr: errRead.Error()},
		{name: "panic", read: func() (int, error) { panic("boom\nsecond line") }, wantErr: "read panicked: boom"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := within(t.Context(), tc.read)
			if got != tc.want {
				t.Errorf("value = %d, want %d", got, tc.want)
			}
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("error = %v, want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("error = %v, want it to hold %q", err, tc.wantErr)
			case err != nil && strings.Contains(err.Error(), "\n"):
				t.Errorf("error = %q spans lines", err)
			}
		})
	}
}

func TestFetchReadsOncePerKey(t *testing.T) {
	t.Parallel()

	for _, fail := range []bool{false, true} {
		name := "value"
		if fail {
			name = "error"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			env := NewEnv(EnvOptions{})
			errRead := errors.New("git refused")
			var reads atomic.Int64
			read := func(context.Context) ([]string, error) {
				reads.Add(1)
				time.Sleep(10 * time.Millisecond)
				if fail {
					return nil, errRead
				}

				return []string{"a", "b"}, nil
			}

			const callers = 16
			var wg sync.WaitGroup
			errs := make([]error, callers)
			vals := make([][]string, callers)
			for i := range callers {
				wg.Go(func() {
					vals[i], errs[i] = fetch(t.Context(), env, "git:status", read)
				})
			}
			wg.Wait()

			if n := reads.Load(); n != 1 {
				t.Errorf("read ran %d times for %d callers, want 1", n, callers)
			}
			for i := range callers {
				if fail {
					if !errors.Is(errs[i], errRead) {
						t.Errorf("caller %d: error = %v, want %v", i, errs[i], errRead)
					}

					continue
				}
				if errs[i] != nil || len(vals[i]) != 2 {
					t.Errorf("caller %d: %v, %v; want [a b], nil", i, vals[i], errs[i])
				}
			}
		})
	}
}

func TestFetchRefusesAValueOfAnotherType(t *testing.T) {
	t.Parallel()

	env := NewEnv(EnvOptions{})
	if _, err := fetch(t.Context(), env, "git:context", func(context.Context) (int, error) { return 1, nil }); err != nil {
		t.Fatalf("first fetch = %v", err)
	}
	called := false
	_, err := fetch(t.Context(), env, "git:context", func(context.Context) (string, error) {
		called = true

		return "x", nil
	})
	if err == nil || !strings.Contains(err.Error(), "kept value is a int") {
		t.Errorf("fetch as another type = %v, want an error naming the kept type", err)
	}
	if called {
		t.Error("the second read ran; the key was already read in this Env")
	}
}
