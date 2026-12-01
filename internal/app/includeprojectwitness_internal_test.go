package app

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
)

func TestIncludeProjectKeepsItsTokenAfterAFileFailed(t *testing.T) {
	t.Parallel()

	abort := func(w http.ResponseWriter) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)

			return
		}
		_ = conn.Close()
	}
	tests := []struct {
		name  string
		fail  func(w http.ResponseWriter)
		class resolve.ProjectFailure
	}{
		{"404 on the file", func(w http.ResponseWriter) { jsonAnswer(w, 404, `{"message":"404 File Not Found"}`) }, resolve.ProjectFileMissing},
		{"a 500 on the file", func(w http.ResponseWriter) { jsonAnswer(w, 500, "zzz") }, resolve.ProjectTransport},
		{"a dropped connection on the file", abort, resolve.ProjectTransport},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			routes := healthy()
			routes.files = func(w http.ResponseWriter, file string) {
				if strings.HasPrefix(file, "gone") {
					tt.fail(w)

					return
				}
				_, _ = w.Write([]byte("zzz_job:\n  script: echo " + file + "\n"))
			}
			g := serveGitLab(t, routes.handler())
			p := projectAdapter(g, tokenOf(zzzToken))

			_, firstErr := p.Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "gone.yml"})
			got, err := p.Get(t.Context(), resolve.ProjectRequest{Project: "g/p", Ref: "main", File: "ok.yml"})

			if firstErr == nil {
				t.Fatalf("the first Get passed, want the failing file to fail")
			}
			if class := failureClass(t, firstErr); class != tt.class {
				t.Errorf("first failure = %d, want %d", class, tt.class)
			}
			if err != nil {
				t.Fatalf("the second Get = %v, want it served: a failed file must not poison the token", err)
			}
			if want := "zzz_job:\n  script: echo ok.yml\n"; string(got.Body) != want {
				t.Errorf("body = %q, want %q", got.Body, want)
			}
			if n := g.count(selfPath); n != 1 {
				t.Errorf("the scopes were asked %d times, want 1: only the token probe is remembered", n)
			}
			for _, r := range g.requests() {
				if r.Token != zzzToken {
					t.Errorf("request %s carried Private-Token %q, want the token on every request", r.URI, r.Token)
				}
			}
		})
	}
}
