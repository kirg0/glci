package gitctx

import "context"

func (r Reader) Tags(ctx context.Context) ([]string, error) {
	return r.list(ctx, "tag", "--list")
}

func (r Reader) Remotes(ctx context.Context) ([]string, error) {
	return r.list(ctx, "remote")
}

func (r Reader) list(ctx context.Context, args ...string) ([]string, error) {
	s, err := r.session(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.ask(args...)
	if err != nil {
		return nil, err
	}

	return lines(out), nil
}
