package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

type LeakMoveAnswer struct {
	Field string
	Name  string
}

func ParseLeakField(field string) (include int, header string, ok bool) {
	return config.ParseHeaderKey(field)
}

func (s *StrategyAnswers) movedNames() []string {
	if s == nil {
		return nil
	}
	var out []string
	for _, m := range s.moved {
		if !slices.Contains(out, m.Name) {
			out = append(out, m.Name)
		}
	}

	return out
}

// Runs ahead of saveStrategies: a rule goes in first and renumbers the includes the answers name
func moveLeaks(ctx context.Context, opts LintOptions, store *secretSource, session *SessionSecrets, s *StrategyAnswers) errs.List {
	var warnings errs.List
	if s == nil || len(s.Moves) == 0 || s.movesTried {
		return warnings
	}
	s.movesTried = true
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return warnings
	}
	// A refusal does not repeat the name typed: a token may have been pasted into it
	refuse := func(field string, reason error) {
		warnings.Addf(string(check.SecLeak), errs.Position{}, "%s is not moved: %s", field, oneLine(reason.Error()))
	}

	w := config.RuleWriter{Root: root, KnownCheckID: knownCheckID}
	doc, unread := w.Open(s.seen)
	if !s.known {
		unread = errors.New("no earlier run read config.yml")
	}
	plan := leakPlan{doc: doc, session: session, typed: store.typed, values: map[string][]byte{}}
	defer plan.wipe()
	offered := check.MovableLeaks(doc)
	for _, m := range s.Moves {
		at := slices.IndexFunc(offered, func(h check.HeaderLeak) bool { return h.Key == m.Field })
		if at < 0 && slices.ContainsFunc(s.moved, func(done LeakMoveAnswer) bool { return done.Field == m.Field }) {
			continue
		}
		var err error
		switch {
		case unread != nil:
			err = unread
		case at < 0:
			err = errors.New("config.yml holds no value to move there any more")
		case s.stale():
			err = errors.New("the include rules changed after it was picked; pick it again")
		default:
			if plan.vault, err = openForMoves(store, root); err == nil {
				err = plan.add(m, offered[at])
			}
		}
		if err != nil {
			refuse(m.Field, err)
		}
	}
	if len(plan.moves) == 0 {
		return warnings
	}

	err = plan.save(ctx, root)
	if _, marked := errors.AsType[serialMarkError](err); marked {
		warnings.Addf(string(check.SecStore), errs.Position{}, "saved %s to secrets.enc, but the %s mark is not updated: %s", strings.Join(plan.fresh, ", "), config.SecretsSerialFileName, oneLine(err.Error()))
	} else if err != nil {
		for _, m := range plan.moves {
			refuse(m.Field, err)
		}

		return warnings
	}
	seen, err := w.Save(s.seen, plan.doc)
	if err != nil {
		for _, m := range plan.moves {
			warnings.Addf(string(check.SecLeak), errs.Position{}, "%s: the value is in secrets.enc as %s, but config.yml still holds it: %s; pick the move again with the same name", m.Field, m.Name, oneLine(err.Error()))
		}

		return warnings
	}
	s.seen = seen
	s.moved = append(s.moved, plan.moves...)

	return warnings
}

func openForMoves(store *secretSource, root string) (*secrets.Vault, error) {
	st, err := store.open(root)
	switch {
	case err != nil:
		return nil, err
	case !st.StorePresent:
		return nil, fmt.Errorf("there is no %s/%s", config.DefaultDir, config.SecretsFileName)
	case st.Vault != nil:
		return st.Vault, nil
	case st.Err != nil && !errors.Is(st.Err, secrets.ErrWrongPassword):
		return nil, errors.New("the secrets store does not open, see " + check.SecStore.String())
	default:
		return nil, errors.New("the secrets store is closed")
	}
}

type leakPlan struct {
	doc     config.Document
	vault   *secrets.Vault
	session *SessionSecrets
	typed   map[string][]byte

	moves  []LeakMoveAnswer
	values map[string][]byte
	fresh  []string
}

func (p *leakPlan) add(m LeakMoveAnswer, leak check.HeaderLeak) error {
	value := leak.Secret()
	defer clear(value)
	if !vars.ValidName(m.Name) || len(secrets.ScanLeaks([]byte(m.Name))) > 0 || m.Name == string(value) {
		return errors.New("the secret name must match [A-Za-z_][A-Za-z0-9_]* and must not look like a secret itself")
	}
	stored, err := p.holds(m.Name, value)
	if !stored && p.doc.DeclaresSecret(m.Name) {
		return errors.New("the name is declared under secrets:, so every job would get the value; type another name")
	}
	if err != nil {
		return err
	}
	doc, err := p.doc.MoveHeader(m.Field, m.Name)
	if err != nil {
		return err
	}
	p.doc.Wipe()
	p.doc = doc
	p.moves = append(p.moves, m)
	if !stored {
		p.values[m.Name] = bytes.Clone(value)
		p.fresh = append(p.fresh, m.Name)
	}

	return nil
}

func (p *leakPlan) holds(name string, value []byte) (bool, error) {
	other := errors.New("the secret name already belongs to another value; pick a new one")
	if typed, ok := p.typed[name]; ok && !bytes.Equal(typed, value) {
		return false, other
	}
	if p.session != nil && slices.ContainsFunc(p.session.Save, func(e SessionSecret) bool { return e.Name == name && !bytes.Equal(e.Value, value) }) {
		return false, other
	}
	if planned, ok := p.values[name]; ok {
		if !bytes.Equal(planned, value) {
			return false, other
		}

		return true, nil
	}
	held, ok, err := p.vault.Get(name)
	defer clear(held.Value)
	switch {
	case err != nil:
		return false, errors.New("the secret name is taken by an entry of secrets.enc that does not open")
	case ok && !bytes.Equal(held.Value, value):
		return false, other
	}

	return ok, nil
}

func (p *leakPlan) save(ctx context.Context, root string) error {
	if len(p.fresh) == 0 {
		return nil
	}
	now := time.Now().UTC()
	entries := make([]namedSecret, len(p.fresh))
	for i, name := range p.fresh {
		entries[i] = namedSecret{name: name, secret: secrets.Secret{Value: p.values[name], Updated: now}}
	}
	err := saveSecrets(ctx, root, p.vault, false, entries)
	if _, marked := errors.AsType[serialMarkError](err); err != nil && !marked {
		for _, name := range p.fresh {
			p.vault.Unset(name)
		}
	}

	return err
}

func (p *leakPlan) wipe() {
	p.doc.Wipe()
	for _, value := range p.values {
		clear(value)
	}
}
