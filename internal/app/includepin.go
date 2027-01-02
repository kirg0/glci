package app

import (
	"context"
	"net/url"
	"strconv"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/resolve"
)

func Pin(ctx context.Context, command string, opts LintOptions, rawURL, name string, em *events.Emitter) (IncludesResult, error) {
	em.Emit(events.TypeRunStarted, events.RunStarted{Version: Version(), Command: command})
	var out IncludesResult

	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		out.Diags.Add(errs.New("cfg.file", errs.Position{}, "cannot use the project root: "+err.Error()))
		EmitDiags(em, out.Diags)

		return out, err
	}
	loaded, _, diags := loadConfig(ctx, root, opts)
	emitWarnings(em, loaded.Warnings)
	if !diags.IsEmpty() {
		EmitDiags(em, diags)

		return out, diags
	}

	shown := config.RedactAddr(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Refused.Add(errs.New("", errs.Position{}, "includes pin takes the URL of an include:remote: "+strconv.Quote(shown)).
			WithHint("pin other forms by writing a pinned rule into .glci/config.yml"))

		return out, nil
	}
	if u.User != nil {
		out.Refused.Add(errs.New("", errs.Position{}, "includes pin does not write credentials into .glci/config.yml: "+strconv.Quote(shown)+" carries userinfo").
			WithHint("drop the userinfo and give the credentials through an http strategy with token_secret"))

		return out, nil
	}
	file, err := config.ManualCopyFile(root, name)
	if err != nil {
		out.Refused.Add(errs.New("", errs.Position{}, err.Error()))

		return out, nil
	}

	session := newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
	defer session.wipe()
	target, _ := targetOf(opts, loaded.Config.GitLab)
	limit := target.Limits.WithDefaults().CIMaxTotalYAMLSizeBytes
	ports := session.build(root, loaded, limit, includeCacheFor(root, opts, loaded.Config.Checks, limit), opts.Offline, opts.Dialer, opts.Lookup, opts.own, opts.Project)
	body, failed := resolve.FetchRemoteSource(ctx, ports.remote, includeRules(loaded.Config.Includes), rawURL, shown, !opts.Offline)
	if ctx.Err() != nil {
		out.Refused.Append(failed)

		return out, canceled(ctx, em, nil)
	}
	if out.StoreErr = session.storeErr(); out.StoreErr != nil {
		return out, nil
	}
	if !failed.IsEmpty() {
		out.Refused.Append(failed)

		return out, nil
	}

	w := config.RuleWriter{Root: root, KnownCheckID: knownCheckID}
	_, sum, err := w.Pin(config.SnapshotOf(loaded.ConfigFound, loaded.ConfigSource), rawURL, file, body)
	if err != nil {
		out.Refused.Add(errs.New("inc.remote", errs.Position{}, "remote file "+strconv.Quote(shown)+" is not pinned: "+oneLine(err.Error())))

		return out, nil
	}
	out.Pinned = append(out.Pinned, "pinned "+shown+" to "+file+", sha256 "+sum)

	return out, nil
}
