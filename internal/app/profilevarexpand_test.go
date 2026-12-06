package app_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/vars"
)

func TestProfileVariableExpandsLikeVar(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	const target = "$DIR/marker"

	forms := []struct {
		name string
		ci   string
		dir  [][2]string
	}{
		{name: "include rules",
			ci:  "base:\n  script: [make]\ninclude:\n  - local: ci/inc.yml\n    rules:\n      - exists: [\"$TARGET\"]\n",
			dir: [][2]string{{"DIR", "out"}}},
		{name: "job rules",
			ci: "variables:\n  DIR: out\nbuild:\n  script: [make]\n  rules:\n    - exists: [\"$TARGET\"]\n"},
	}

	sources := []struct {
		name  string
		files func(kv [][2]string) map[string]string
		in    func(kv [][2]string) (app.ProfileInput, []vars.Var)
	}{
		{name: "--var",
			in: func(kv [][2]string) (app.ProfileInput, []vars.Var) {
				var out []vars.Var
				for _, p := range kv {
					out = append(out, flagVar(p[0], p[1]))
				}

				return app.ProfileInput{Profile: "default"}, append(out, flagVar("TARGET", target))
			}},
		{name: "named profile",
			files: func(kv [][2]string) map[string]string {
				body := "profiles:\n  zzz:\n    variables:\n"
				for _, p := range kv {
					body += "      " + p[0] + ": " + p[1] + "\n"
				}

				return map[string]string{".glci/config.yml": body + "      TARGET: $DIR/marker\n"}
			},
			in: func([][2]string) (app.ProfileInput, []vars.Var) {
				return app.ProfileInput{Profile: "zzz", Named: true}, nil
			}},
		{name: "fixture variables",
			in: func(kv [][2]string) (app.ProfileInput, []vars.Var) {
				var entries []config.FlatVariable
				for _, p := range kv {
					entries = append(entries, config.FlatVariable{Name: p[0], Value: p[1]})
				}
				entries = append(entries, config.FlatVariable{Name: "TARGET", Value: target})
				fx := config.Fixture{Path: "fixtures/a.yml", Variables: config.FlatVariables{Entries: entries}}

				return app.FixtureProfile(fx, app.ProfileInput{Profile: "default"}, nil), nil
			}},
	}

	for _, form := range forms {
		for _, src := range sources {
			for _, committed := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, %s, marker committed %v", form.name, src.name, committed), func(t *testing.T) {
					t.Parallel()

					files := map[string]string{
						".gitlab-ci.yml": form.ci,
						"ci/inc.yml":     "build:\n  script: [make]\n",
						"out/other":      "x\n",
					}
					if committed {
						files["out/marker"] = "x\n"
					}
					if src.files != nil {
						for k, v := range src.files(form.dir) {
							files[k] = v
						}
					}
					root := writeRepo(t, files)
					mustGit(t, root, "init", "--initial-branch=main")
					mustGit(t, root, "add", "-A")
					mustGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "tree")

					in, vs := src.in(form.dir)
					res, err := app.List(context.Background(), app.LintOptions{
						File: ".gitlab-ci.yml", Root: root, ProfileInput: in, Vars: vs,
						Environ: []string{}, GitLabVersion: pinnedVersion,
					}, emitter(&recorder{}))
					if err != nil {
						t.Fatalf("List: %v", err)
					}
					if res.Failed() {
						t.Fatalf("diagnostics: %s", res.Diags.Error())
					}
					got := false
					for _, j := range res.Resolved.Jobs {
						if j.Name == "build" {
							got = j.Included
						}
					}
					if got != committed {
						t.Errorf("job build included = %v with out/marker committed = %v, want them equal\nwhy: TARGET=%s must expand $DIR as a --var does", got, committed, target)
					}
				})
			}
		}
	}
}
