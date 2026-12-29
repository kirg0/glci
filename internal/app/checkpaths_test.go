package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/vars"
)

func checkedPaths(t *testing.T, files map[string]string, profile app.ProfileInput) map[check.ID]check.Result {
	t.Helper()

	results, _ := checkedRoot(t, writeRepo(t, files), profile, nil)

	return results
}

func checkedRoot(t *testing.T, root string, profile app.ProfileInput, environ []string) (map[check.ID]check.Result, string) {
	t.Helper()

	opts := app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: profile, NoGit: true, Offline: true, Environ: runtimeEnviron(environ), GitLabVersion: pinnedVersion}
	rec := &recorder{}
	res, err := app.Check(context.Background(), opts, app.CheckFlags{}, nil, emitter(rec))
	if err != nil {
		t.Fatalf("Check = %v", err)
	}
	out := map[check.ID]check.Result{}
	for _, o := range res.Checks {
		r := o.Result
		r.Duration = 0
		out[o.Spec.ID] = r
	}
	var stream strings.Builder
	for _, ev := range rec.got {
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshalling %s: %v", ev.Type, err)
		}
		stream.Write(data)
		stream.WriteByte('\n')
	}

	return out, stream.String()
}

const (
	insideAndOneUnjudged = "1 artifact path stays inside the working directory" +
		"; 1 artifact path not checked, holding a variable with no value before the job runs"
	oneOutside = "1 artifact path outside the working directory: build: "
)

func TestCheckDoesNotJudgeASlugOfASecret(t *testing.T) {
	t.Parallel()

	const secret, head = "Qz7Wk3Jv-Mb5Nc9Rd2Tf4", "qz7wk3"
	ci := func(name string) string {
		return "build:\n  script: make\n  environment:\n    name: " + name + "\n" +
			"  artifacts:\n    paths:\n      - dist/\n      - ../$CI_ENVIRONMENT_SLUG\n"
	}
	if slug := vars.EnvironmentSlug("review/" + secret); !strings.Contains(slug, head) {
		t.Fatalf("the slug %q holds no part of the secret: the test would prove nothing", slug)
	}
	profile := app.ProfileInput{Source: "push", Ref: "main"}
	run := func(name string) (map[check.ID]check.Result, string) {
		root := ssScratch(t)
		for rel, body := range map[string]string{".gitlab-ci.yml": ci(name), ".glci/config.yml": "secrets:\n  - name: TOKEN\n"} {
			path := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "TOKEN", value: secret})

		return checkedRoot(t, root, profile, []string{"GLCI_MASTER_PASSWORD=" + ssMaster})
	}

	control, _ := run("review/app")
	want := oneOutside + "../$CI_ENVIRONMENT_SLUG -> ../review-app"
	if got := control[check.ArtPaths]; got.Status != check.StatusFail || !strings.HasPrefix(got.Detail, want) {
		t.Errorf("control: art.paths = %v %q, want fail opening with %q", got.Status, got.Detail, want)
	}

	results, stream := run("review/$TOKEN")
	if got := results[check.SecStore]; got.Status != check.StatusPass {
		t.Fatalf("sec.store = %v %q: the store did not open, so there is no secret to leak", got.Status, got.Detail)
	}
	if got := results[check.ArtPaths]; got.Status != check.StatusPass || got.Detail != insideAndOneUnjudged {
		t.Errorf("art.paths = %v %q\nwant pass %q\nLong:\n%s", got.Status, got.Detail, insideAndOneUnjudged, got.Long)
	}
	all := strings.ToLower(stream)
	for _, r := range results {
		all += strings.ToLower("\n" + r.Detail + "\n" + r.Long)
	}
	if i := strings.Index(all, head); i >= 0 {
		t.Errorf("the secret or its slug is printed: ...%s...", all[max(0, i-120):min(len(all), i+60)])
	}
}

func TestCheckDoesNotJudgeAPredefinedBuiltOnAnUndefinedName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		keyword func(ref string) string
		path    string
		control string
	}{
		{
			name: "environment url",
			why:  "CI_ENVIRONMENT_URL holds what is left of the url once $NOPE is nothing",
			keyword: func(ref string) string {
				return "  environment:\n    name: review\n    url: \"https://h/" + ref + "\"\n"
			},
			path:    "../$CI_ENVIRONMENT_URL",
			control: "../$CI_ENVIRONMENT_URL -> ../https://h/app",
		},
		{
			name:    "job image",
			why:     "CI_JOB_IMAGE holds what is left of the image once $NOPE is nothing",
			keyword: func(ref string) string { return "  image: \"" + ref + "/x\"\n" },
			path:    "../$CI_JOB_IMAGE",
			control: "../$CI_JOB_IMAGE -> ../app/x",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := func(ref string) check.Result {
				ci := "build:\n  script: make\n" + tc.keyword(ref) + "  artifacts:\n    paths:\n      - dist/\n      - " + tc.path + "\n"

				return checkedPaths(t, map[string]string{".gitlab-ci.yml": ci}, app.ProfileInput{Profile: "default", Source: "push", Ref: "main"})[check.ArtPaths]
			}
			if got := run("app"); got.Status != check.StatusFail || got.Detail != oneOutside+tc.control {
				t.Errorf("control: art.paths = %v %q, want fail %q", got.Status, got.Detail, oneOutside+tc.control)
			}
			if got := run("$NOPE"); got.Status != check.StatusPass || got.Detail != insideAndOneUnjudged {
				t.Errorf("why: %s\nart.paths = %v %q\nwant pass %q", tc.why, got.Status, got.Detail, insideAndOneUnjudged)
			}
		})
	}
}

func TestCheckExpandsArtifactPathsAsRunDoes(t *testing.T) {
	t.Parallel()

	const marker = "tok-9c41aa07"
	ci := "build:\n" +
		"  variables:\n" +
		"    OUT: ../x\n" +
		"  script: make\n" +
		"  artifacts:\n" +
		"    paths:\n" +
		"      - $CI_PROJECT_DIR/dist\n" +
		"      - $OUT\n" +
		"      - $NOPE/a\n" +
		"      - $TOKEN/b\n"
	profile := app.ProfileInput{
		Profile: "default", Source: "push", Ref: "main",
		Variables: []vars.Var{{Name: "TOKEN", Value: "../" + marker, Masked: true, Level: vars.LevelProfile}},
	}
	if !strings.Contains(profile.Variables[0].Value, marker) {
		t.Fatal("the fixture does not hold the secret: the test would prove nothing")
	}
	results := checkedPaths(t, map[string]string{".gitlab-ci.yml": ci}, profile)

	got := results[check.ArtPaths]
	wantDetail := "1 artifact path outside the working directory: build: $OUT -> ../x" +
		"; 2 artifact paths not checked, holding a variable with no value before the job runs"
	if got.Status != check.StatusFail || got.Detail != wantDetail {
		t.Errorf("art.paths = %v %q\nwant fail %q\nLong:\n%s", got.Status, got.Detail, wantDetail, got.Long)
	}
	if all := fmt.Sprintf("%+v", results); strings.Contains(all, marker) {
		t.Errorf("a result prints the value of the secret:\n%s", all)
	}
}

func TestCheckExpandsArtifactPathsOfEveryMatrixInstance(t *testing.T) {
	t.Parallel()

	ci := "build:\n" +
		"  script: make\n" +
		"  parallel:\n" +
		"    matrix:\n" +
		"      - D: [../a, ../b, dist]\n" +
		"  artifacts:\n" +
		"    paths: [$D/out]\n" +
		"    exclude: [$D/tmp]\n"
	got := checkedPaths(t, map[string]string{".gitlab-ci.yml": ci}, app.ProfileInput{Profile: "default", Source: "push", Ref: "main"})[check.ArtPaths]

	for _, want := range []string{
		"build: $D/out -> ../a/out", "build: $D/out -> ../b/out",
		"build: $D/tmp -> ../a/tmp (exclude)", "build: $D/tmp -> ../b/tmp (exclude)",
	} {
		if !strings.Contains(got.Long+"\n", want+"\n") {
			t.Errorf("Long holds no line %q:\n%s", want, got.Long)
		}
	}
	if got.Status != check.StatusFail || strings.Contains(got.Long, "dist/out") {
		t.Errorf("art.paths = %v, want fail without the instance that stays inside:\n%s", got.Status, got.Long)
	}
}

func TestCheckEstimatesArtifactsNamedByAVariable(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":   "build:\n  variables:\n    DIR: out\n  script: make\n  artifacts:\n    paths: [$DIR]\n",
		".glci/config.yml": "gitlab:\n  limits:\n    max_artifacts_size: 1\n",
		"out/big.bin":      strings.Repeat("x", 2<<20),
	}
	got := checkedPaths(t, files, app.ProfileInput{Profile: "default", Source: "push", Ref: "main"})[check.ArtSize]

	want := check.Result{Status: check.StatusFail, Detail: "1 job over the 1.0 MiB artifact size limit: build"}
	if diff := cmp.Diff(want.Detail, got.Detail); diff != "" || got.Status != want.Status {
		t.Errorf("art.size = %v (-want +got):\n%s", got.Status, diff)
	}
}
