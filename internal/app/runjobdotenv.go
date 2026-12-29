package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/transfer"
	"github.com/kirg0/glci/internal/vars"
)

const dotenvSuffix = ".dotenv.json"

const dotenvFailureReason = exec.ScriptFailure

func dotenvLimits(l config.Limits) transfer.DotenvLimits {
	limits := limitsOf(l).WithDefaults()

	return transfer.DotenvLimits{Variables: *limits.DotenvVariables, Size: *limits.DotenvSize}
}

func (rc jobRunContext) artifactStore() string {
	return filepath.Join(config.DefaultDir, config.ArtifactsDirName, strconv.Itoa(rc.pipeline))
}

// Runner sends report artifacts with when: always, so artifacts:when does not gate them
func (rc jobRunContext) saveDotenv(ctx context.Context, rj *model.ResolvedJob, a *model.Artifacts, dir string, verdict error) error {
	if a.Reports == nil || len(a.Reports.Dotenv) == 0 {
		return verdict
	}
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		return rc.cleanup(rj.Name, verdict, systemFailure(ctx, fmt.Errorf("dotenv: %w", err)))
	}
	defer func() { _ = root.Close() }()

	target := filepath.Join(rc.artifactStore(), rc.logs.stem(rj)+dotenvSuffix)
	if err := root.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return rc.cleanup(rj.Name, verdict, systemFailure(ctx, fmt.Errorf("dotenv: %w", err)))
	}

	collected, err := transfer.CollectDotenv(dir, a.Reports.Dotenv)
	rc.warnJob(rj.Name, collected.Warnings...)
	var list []transfer.DotenvVar
	if err == nil {
		list, err = transfer.ReadDotenv(dir, collected.Names, rc.dotenv)
	}
	if _, invalid := errors.AsType[*transfer.DotenvError](err); invalid {
		rc.warnJob(rj.Name, err.Error())
		if verdict != nil {
			return verdict
		}

		return &exec.JobFailure{Reason: dotenvFailureReason, Cause: err}
	}
	if err == nil && len(list) > 0 {
		err = root.MkdirAll(rc.artifactStore(), 0o755)
		if err == nil {
			err = writeReplacing("artifacts", root, target, func(w io.Writer) error {
				return transfer.WriteDotenvReport(w, list)
			})
		}
	}
	if err != nil {
		return rc.cleanup(rj.Name, verdict, systemFailure(ctx, err))
	}

	return verdict
}

func (rc jobRunContext) dotenvOf(rj *model.ResolvedJob) ([]vars.Var, error) {
	if rc.noArtifacts {
		return nil, nil
	}
	sources := artifactSources(rc.graph, rc.jobs, rc.indexOf(rj))
	if len(sources) == 0 {
		return nil, nil
	}
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		return nil, exec.RunnerSystem(fmt.Errorf("dotenv: %w", err))
	}
	defer func() { _ = root.Close() }()

	var out []vars.Var
	for _, i := range sources {
		source := &rc.jobs[i]
		list, err := readDotenvReport(root, filepath.Join(rc.artifactStore(), rc.logs.stem(source)+dotenvSuffix))
		if err != nil {
			return nil, exec.RunnerSystem(fmt.Errorf("dotenv of %q: %w", source.Name, err))
		}
		for _, v := range list {
			out = append(out, vars.Var{
				Name:   v.Key,
				Value:  v.Value,
				Level:  vars.LevelDotenv,
				Source: vars.SourceDotenv,
				Origin: source.Name,
			})
		}
	}

	return out, nil
}

// GitLab accepts a key with a leading digit; the runner's export of it then fails the consumer in bash
func dotenvExportFailure(dotenv []vars.Var) (string, error) {
	for _, v := range dotenv {
		if !shellIdentifier(v.Name) {
			line := fmt.Sprintf("export: `%s': not a valid identifier", v.Name)

			return line, &exec.JobFailure{Reason: dotenvFailureReason, Cause: errors.New(line)}
		}
	}

	return "", nil
}

func shellIdentifier(name string) bool {
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	for _, c := range []byte(name) {
		if c != '_' && (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return false
		}
	}

	return true
}

func readDotenvReport(root *os.Root, name string) ([]transfer.DotenvVar, error) {
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	list, err := transfer.ReadDotenvReport(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.ToSlash(name), err)
	}

	return list, nil
}
