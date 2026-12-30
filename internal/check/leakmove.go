package check

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
)

const (
	LeakMove      = "move"
	LeakKeep      = "keep"
	LeakNameField = "name"

	leakFormObstacle = "only a header value written plain or quoted on one line is moved, not a comment, a key, an anchor, a private key or a value that holds @secret: already"
)

type HeaderLeak struct {
	config.Header
	Kinds []secrets.LeakKind

	obstacle string
}

// The offer and the move must read the same rule
func MovableLeaks(doc config.Document) []HeaderLeak {
	return slices.DeleteFunc(headerLeaks(doc, secrets.ScanLeaks(doc.Source())), func(h HeaderLeak) bool { return h.obstacle != "" })
}

func headerLeaks(doc config.Document, leaks []secrets.Leak) []HeaderLeak {
	var out []HeaderLeak
	for _, header := range doc.Headers() {
		h := HeaderLeak{Header: header}
		for _, l := range leaks {
			if header.Holds(l.Line, l.Column) && !slices.Contains(h.Kinds, l.Kind) {
				h.Kinds = append(h.Kinds, l.Kind)
			}
		}
		if len(h.Kinds) > 0 {
			h.obstacle = h.obstacleIn(doc)
			out = append(out, h)
		}
	}

	return out
}

func (h HeaderLeak) obstacleIn(doc config.Document) string {
	const placeholder = "NAME"
	trial, err := doc.MoveHeader(h.Key, placeholder)
	trial.Wipe()
	// The key of the header is the field of the fix, which nothing masks
	if err != nil || slices.Contains(h.Kinds, secrets.LeakPEMPrivateKey) || len(secrets.ScanLeaks([]byte(h.Name))) > 0 {
		return leakFormObstacle
	}
	hint, _ := refusedEgress{SecretEgress: config.SecretEgress{Secret: placeholder, Host: h.Host, Addr: h.Addr}}.manualStep()

	return hint
}

func (s SecretsState) moveObstacle() string {
	switch {
	case !s.StorePresent:
		return "there is no " + config.DefaultDir + "/" + config.SecretsFileName + ", and check does not create one"
	case s.Err != nil && (!s.FormPassword || !errors.Is(s.Err, secrets.ErrWrongPassword)):
		return "the secrets store does not open, see " + SecStore.String()
	default:
		return ""
	}
}

func leakFixes(sec SecretsState, file string, src []byte, leaks []secrets.Leak) []Fix {
	doc, _ := config.ReadDocument(file, src)
	headers := headerLeaks(doc, leaks)
	for i := range headers {
		headers[i].obstacle = cmp.Or(headers[i].obstacle, sec.moveObstacle())
	}
	taken := slices.Concat(sec.present(), sec.Declared, sec.Session)
	offered := map[string]bool{}
	var fixes []Fix
	for _, l := range leaks {
		hint := leakHint(l.Kind)
		i := slices.IndexFunc(headers, func(h HeaderLeak) bool { return h.Holds(l.Line, l.Column) })
		switch {
		case i < 0 && !doc.InHeaders(l.Line, l.Column):
		case i < 0:
			hint = headerLeakHint(leakFormObstacle)
		case headers[i].obstacle != "":
			hint = headerLeakHint(headers[i].obstacle)
		default:
			h := headers[i]
			if !offered[h.Key] {
				offered[h.Key] = true
				name := exampleSecretName(h.Host+"_"+h.Name, taken)
				taken = append(taken, name)
				fixes = append(fixes, h.moveFix(file, name))
			}

			continue
		}
		fixes = append(fixes, Fix{
			Kind:  FixManual,
			Field: fmt.Sprintf("%s:%d:%d", file, l.Line, l.Column),
			Label: fmt.Sprintf("%s in %s", l.Kind, config.ConfigFileName),
			Hint:  hint,
			Store: StoreSecrets,
		})
	}

	return fixes
}

func headerLeakHint(obstacle string) string {
	return obstacle + ". Set a new value with glci secrets set NAME and write @secret:NAME in place of the old one; " +
		"revoke the old one if config.yml was ever committed or shared: git history keeps it"
}

func (h HeaderLeak) moveFix(file, example string) Fix {
	kinds := make([]string, len(h.Kinds))
	for i, k := range h.Kinds {
		kinds[i] = string(k)
	}

	return Fix{
		Kind:  FixPromptChoice,
		Field: h.Key,
		Label: strings.Join(kinds, ", ") + " in " + h.Key,
		Hint: fmt.Sprintf("%s:%d, sent to %s; if config.yml was ever committed or shared, revoke the value: git history keeps it and the move does not change that",
			file, h.Line, config.EgressOrigin(h.Addr)),
		Store: StoreSecrets,
		Choices: []Choice{
			{Value: LeakMove, Label: "Move to secrets.enc", Hint: "config.yml keeps @secret:NAME; the name is not added to secrets:, so jobs do not get it", Fields: []ChoiceField{
				{Field: LeakNameField, Label: "Secret name", Hint: "a new name, for example " + example, Required: true},
			}},
			{Value: LeakKeep, Label: "Leave in config.yml", Hint: SecLeak.String() + " stays failed"},
		},
	}
}

func exampleSecretName(text string, taken []string) string {
	base := strings.Map(func(r rune) rune {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return '_'
		}

		return r
	}, strings.ToUpper(text))
	if base[0] >= '0' && base[0] <= '9' {
		base = "_" + base
	}
	name := base
	for n := 2; slices.Contains(taken, name); n++ {
		name = base + "_" + strconv.Itoa(n)
	}

	return name
}

func movedNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	set := "NAME"
	if len(names) == 1 {
		set = names[0]
	}

	return "; moved to secrets.enc in this session: " + strings.Join(names, ", ") +
		"; if config.yml was ever committed or shared, revoke the old value and set the new one with glci secrets set " + set
}
