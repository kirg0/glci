package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/transfer"
)

func storeSnapshot(t *testing.T, repo string) map[string]string {
	t.Helper()

	out := map[string]string{}
	base := filepath.Join(repo, ".glci", "artifacts")
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, p)
		out[filepath.ToSlash(rel)] = string(data)

		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("walking %s: %v", base, err)
	}

	return out
}

func TestRunJobNoArtifactsSavesNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		noArtifacts bool
		want        []string
		why         string
	}{
		{"without the flag", false, []string{"4/build.dotenv.json", "4/build.json", "4/build.junit.json", "4/build.tar"}, "control: the same job leaves its archive, sidecar and both reports"},
		{"with the flag", true, nil, "ADR-0337 D3: no archive, sidecar, report, and no directory"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reports := &junitReports{}
			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = &model.Artifacts{
						Paths:   []string{"out"},
						Reports: &model.ArtifactReports{Dotenv: []string{"d.env"}, JUnit: []string{"r.xml"}},
					}
				},
				rc: func(rc *jobRunContext) {
					rc.noArtifacts = tc.noArtifacts
					rc.junit = reports
					rc.dotenv = gitlabDotenvLimits
					writeWorkspaceFile(t, rc.repo, "out/x.txt")
					writeRepoFile(t, rc.repo, "d.env", []byte("K=written\n"))
					writeRepoFile(t, rc.repo, "r.xml", []byte(junitOneFailure))
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			var names []string
			for name := range storeSnapshot(t, got.rc.repo) {
				names = append(names, name)
			}
			slices.Sort(names)
			if diff := cmp.Diff(tc.want, names); diff != "" {
				t.Errorf("files of the artifact store (-want +got) (%s):\n%s", tc.why, diff)
			}
			if _, err := os.Stat(filepath.Join(got.rc.repo, ".glci", "artifacts")); errors.Is(err, fs.ErrNotExist) != tc.noArtifacts {
				t.Errorf("stat .glci/artifacts = %v with the flag %t (%s)", err, tc.noArtifacts, tc.why)
			}
			_, recorded := reports.byJob[got.rj]
			if recorded == tc.noArtifacts {
				t.Errorf("the run result holds the JUnit report = %t with the flag %t (%s)", recorded, tc.noArtifacts, tc.why)
			}
		})
	}
}

func TestRunJobNoArtifactsIgnoresTheLimitsOfTheDotenv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		file   string
		limits transfer.DotenvLimits
		warn   string
		why    string
	}{
		{"blank line", "A=1\n\nB=2\n", gitlabDotenvLimits, `job "build": d.env:2: invalid format`, "h4-blank-line: script_failure at the upload"},
		{"too many variables", "A=1\nB=2\n", transfer.DotenvLimits{Variables: 1, Size: 5120}, "", "the variables limit is exceeded"},
		{"too large", "A=" + strings.Repeat("x", 64) + "\n", transfer.DotenvLimits{Variables: 20, Size: 16}, "", "the size limit is exceeded"},
	}
	for _, tc := range tests {
		for _, noArtifacts := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: " control", true: " with the flag"}[noArtifacts], func(t *testing.T) {
				t.Parallel()

				got := runFake(t, jobSetup{
					rj: func(rj *model.ResolvedJob) { rj.Artifacts = dotenvArtifacts("out") },
					rc: func(rc *jobRunContext) {
						rc.noArtifacts = noArtifacts
						rc.dotenv = tc.limits
						writeWorkspaceFile(t, rc.repo, "out/x.txt")
						writeRepoFile(t, rc.repo, "d.env", []byte(tc.file))
					},
				})
				if noArtifacts {
					if got.err != nil || len(got.warns) != 0 {
						t.Errorf("err = %v, warnings = %q, want neither (%s)", got.err, got.warns, tc.why)
					}

					return
				}
				jf, failed := errors.AsType[*exec.JobFailure](got.err)
				if !failed || jf.Reason != exec.ScriptFailure {
					t.Fatalf("err = %v (%T), want script_failure: the control must fail or the flag proves nothing (%s)", got.err, got.err, tc.why)
				}
				if tc.warn != "" && !slices.Contains(got.warns, tc.warn) {
					t.Errorf("warnings = %q, want %q", got.warns, tc.warn)
				}
			})
		}
	}
}

func TestConsumerWithNoArtifactsTakesNoDotenvAndNoExportFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		noArtifacts bool
		created     []string
		failed      bool
		why         string
	}{
		{"without the flag", false, []string{"producer"}, true, "control: the key 1A fails the consumer before its container"},
		{"with the flag", true, []string{"producer", "consumer"}, false, "ADR-0337 D3: no dotenv reaches the consumer, so nothing to export"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rc, jobs := dotenvContext(t, dotenvTwoStages, exec.WorkspaceShared)
			rc.noArtifacts = tc.noArtifacts
			var warns []string
			rc.warn = func(msg string) { warns = append(warns, msg) }
			probe := newDotenvProbe(map[string]string{"producer": "1A=x\nOK=y\n"})
			if err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, "producer")], probe.open); err != nil {
				t.Fatalf("producer: err = %v, want nil", err)
			}
			err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, "consumer")], probe.open)
			if _, failed := errors.AsType[*exec.JobFailure](err); failed != tc.failed || (!tc.failed && err != nil) {
				t.Errorf("consumer: err = %v, want failure = %t (%s)", err, tc.failed, tc.why)
			}
			if diff := cmp.Diff(tc.created, probe.created); diff != "" {
				t.Errorf("containers created (-want +got) (%s):\n%s", tc.why, diff)
			}
			if _, ok := probe.value("consumer", "OK"); ok {
				t.Errorf("consumer sees OK: a failed or flagged consumer takes no dotenv (%s)", tc.why)
			}
			if tc.noArtifacts && len(warns) != 0 {
				t.Errorf("warnings = %q, want none", warns)
			}
		})
	}
}

const staleDotenv = `[{"key":"ZZZ_STALE","value":"1"}]` + "\n"

func TestNoArtifactsLeavesTheDotenvOfAnEarlierRunAlone(t *testing.T) {
	t.Parallel()

	t.Run("consumer reads nothing", func(t *testing.T) {
		t.Parallel()

		for _, noArtifacts := range []bool{false, true} {
			rc, jobs := dotenvContext(t, dotenvTwoStages, exec.WorkspaceShared)
			rc.noArtifacts = noArtifacts
			writeRepoFile(t, rc.repo, ".glci/artifacts/4/producer.dotenv.json", []byte(staleDotenv))
			probe := newDotenvProbe(nil)
			runDotenvJobs(t, rc, jobs, probe, "consumer")

			v, ok := probe.value("consumer", "ZZZ_STALE")
			if !noArtifacts && (!ok || v != "1") {
				t.Fatalf("control: ZZZ_STALE = %q, %t; want 1: the seeded report must reach the consumer or the flag proves nothing", v, ok)
			}
			if noArtifacts && ok {
				t.Errorf("ZZZ_STALE = %q reached the consumer, want it unread (ADR-0337 D4)", v)
			}
		}
	})

	t.Run("producer rewrites nothing", func(t *testing.T) {
		t.Parallel()

		for _, noArtifacts := range []bool{false, true} {
			rc, jobs := dotenvContext(t, dotenvTwoStages, exec.WorkspaceShared)
			rc.noArtifacts = noArtifacts
			seeded := map[string]string{
				"4/producer.dotenv.json": staleDotenv,
				"4/producer.tar":         "zzz-stale-tar",
				"4/producer.json":        `{"expire_in":"zzz"}`,
			}
			for rel, body := range seeded {
				writeRepoFile(t, rc.repo, ".glci/artifacts/"+rel, []byte(body))
			}
			probe := newDotenvProbe(map[string]string{"producer": "ZZZ_NEW=2\n"})
			runDotenvJobs(t, rc, jobs, probe, "producer")

			got := storeSnapshot(t, rc.repo)
			if noArtifacts {
				if diff := cmp.Diff(seeded, got); diff != "" {
					t.Errorf("store (-want +got): the file of the earlier run stays byte for byte (ADR-0337 D4):\n%s", diff)
				}

				continue
			}
			if diff := cmp.Diff(seeded, got); diff == "" {
				t.Errorf("control: the producer left the seeded report as it was, so the flag proves nothing")
			}
		}
	})
}

func TestNoArtifactsRestoresAndExpiresNothing(t *testing.T) {
	t.Parallel()

	const expired = `{"expire_in":"1 hour","created_at":"2026-01-01T00:00:00Z","expire_at":"2026-01-01T01:00:00Z"}` + "\n"
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		noArtifacts bool
		jobs        []string
		why         string
	}{
		{"expired archive without the flag", false, []string{"b"}, "control: the expired archive fails b"},
		{"overwrite without the flag", false, []string{"a", "b"}, "control: a replaces the archive and sidecar of the earlier run"},
		{"with the flag", true, []string{"a", "b"}, "ADR-0337 D3, D4: nothing is restored, expired or replaced"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rc, jobs := restoreContext(t, exec.WorkspaceIsolated, now)
			rc.noArtifacts = tc.noArtifacts
			storeArchive(t, rc.repo, "a", expired)
			before := storeSnapshot(t, rc.repo)
			probe := &workspaceProbe{seen: map[string][]string{}}

			var errs []error
			for _, name := range tc.jobs {
				errs = append(errs, runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, name)], probe.open))
			}
			changed := !cmp.Equal(before, storeSnapshot(t, rc.repo))
			switch tc.name {
			case "expired archive without the flag":
				jf, ok := errors.AsType[*exec.JobFailure](errs[0])
				if !ok || jf.Reason != exec.MissingDependencyFailure {
					t.Errorf("err = %v, want missing_dependency_failure (%s)", errs[0], tc.why)
				}
			case "overwrite without the flag":
				if !changed {
					t.Errorf("the store is as seeded after a ran (%s)", tc.why)
				}
			default:
				for i, err := range errs {
					if err != nil {
						t.Errorf("job %s: err = %v, want nil (%s)", tc.jobs[i], err, tc.why)
					}
				}
				if diff := cmp.Diff(map[string][]string{"a": {}, "b": {}}, probe.seen); diff != "" {
					t.Errorf("workspace of each job at container creation (-want +got) (%s):\n%s", tc.why, diff)
				}
				if changed {
					t.Errorf("the store differs from the seeded one: the archive and sidecar of the earlier run stay byte for byte (%s)", tc.why)
				}
			}
		})
	}
}
