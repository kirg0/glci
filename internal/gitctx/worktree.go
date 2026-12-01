package gitctx

import (
	"context"
	"errors"
	"slices"
	"strings"
)

var ErrNoGit = errors.New(noGitReason)

func (r Reader) Changes(ctx context.Context) ([]string, error) {
	s, err := r.session(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.ask("--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}

	return lines(out), nil
}

func (r Reader) Ignored(ctx context.Context, paths ...string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	s, err := r.session(ctx)
	if err != nil {
		return nil, err
	}
	args := append([]string{"check-ignore", "--no-index", "--"}, paths...)
	out, err := s.ask(args...)
	if code, ran := status(err); err != nil && (!ran || code != noAnswer) {
		return nil, err
	}

	answered := lines(out)
	ignored := make([]string, 0, len(answered))
	for _, p := range paths {
		if slices.Contains(answered, p) {
			ignored = append(ignored, p)
		}
	}

	return ignored, nil
}

func (r Reader) session(ctx context.Context) (session, error) {
	if r.NoGit {
		return session{}, ErrNoGit
	}
	s := session{git: r.Git, root: r.Root, ctx: ctx}
	if s.git == nil {
		s.git = CLI{}
	}

	return s, nil
}

func lines(out string) []string {
	var kept []string
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimRight(line, "\r"); line != "" {
			kept = append(kept, line)
		}
	}

	return kept
}
