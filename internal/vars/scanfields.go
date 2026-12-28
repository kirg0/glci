package vars

import (
	"maps"
	"slices"

	"github.com/kirg0/glci/internal/model"
)

type fieldKind uint8

const (
	kindText fieldKind = iota
	kindIf
)

type fieldValue struct {
	key  string
	text string
	pos  model.Position
}

type field[T any] struct {
	kind   fieldKind
	side   Side
	scope  string
	values func(T) []fieldValue
}

const (
	scopeMain  = "main"
	scopeAfter = "after"
	scopeHooks = "hooks"
)

func pipelineFields() []field[*model.Pipeline] {
	return []field[*model.Pipeline]{
		{side: SideGitLab, values: func(p *model.Pipeline) []fieldValue {
			return variableValues("variables", p.Variables, model.Position{})
		}},
		{side: SideInclude, values: func(p *model.Pipeline) []fieldValue {
			if p.Workflow == nil {
				return nil
			}
			return one("workflow:name", p.Workflow.Name, p.Workflow.NamePos)
		}},
		{kind: kindIf, values: workflowRules(func(r model.WorkflowRule) []fieldValue {
			return one("workflow:rules:if", r.If, r.IfPos)
		})},
		{side: SidePattern, values: workflowRules(func(r model.WorkflowRule) []fieldValue {
			return changesPaths("workflow:rules:changes", r.Changes, r.Pos)
		})},
		{side: SidePattern, values: workflowRules(func(r model.WorkflowRule) []fieldValue {
			return changesCompareTo("workflow:rules:changes:compare_to", r.Changes, r.Pos)
		})},
		{side: SidePattern, values: workflowRules(func(r model.WorkflowRule) []fieldValue {
			return existsPaths("workflow:rules:exists", r.Exists, r.Pos)
		})},
		{side: SideGitLab, values: workflowRules(func(r model.WorkflowRule) []fieldValue {
			return variableValues("workflow:rules:variables", r.Variables, r.Pos)
		})},
	}
}

func jobFields(p *model.Pipeline) []field[*model.Job] {
	return []field[*model.Job]{
		{side: SideShell, scope: scopeMain, values: func(j *model.Job) []fieldValue {
			return each("before_script", j.BeforeScript, j.Pos)
		}},
		{side: SideShell, scope: scopeMain, values: func(j *model.Job) []fieldValue {
			return each("script", j.Script, j.Pos)
		}},
		{side: SideShell, scope: scopeAfter, values: func(j *model.Job) []fieldValue {
			return each("after_script", j.AfterScript, j.Pos)
		}},
		{side: SideShell, scope: scopeHooks, values: func(j *model.Job) []fieldValue {
			if j.Hooks == nil {
				return nil
			}
			return each("hooks:pre_get_sources_script", j.Hooks.PreGetSourcesScript, j.Pos)
		}},
		{side: SideRunner, values: func(j *model.Job) []fieldValue {
			if j.Image == nil {
				return nil
			}
			return one("image", j.Image.Name, j.Pos)
		}},
		{side: SideRunner, values: func(j *model.Job) []fieldValue {
			var out []fieldValue
			for _, s := range j.Services {
				out = append(out, one("services", s.Name, j.Pos)...)
			}
			return out
		}},
		{side: SideRunner, values: func(j *model.Job) []fieldValue {
			if j.Artifacts == nil {
				return nil
			}
			return one("artifacts:name", j.Artifacts.Name, j.Pos)
		}},
		{side: SideRunner, values: func(j *model.Job) []fieldValue {
			if j.Artifacts == nil {
				return nil
			}
			return each("artifacts:paths", j.Artifacts.Paths, j.Pos)
		}},
		{side: SideRunner, values: func(j *model.Job) []fieldValue {
			if j.Artifacts == nil {
				return nil
			}
			return each("artifacts:exclude", j.Artifacts.Exclude, j.Pos)
		}},
		{side: SideRunner, values: caches(func(c model.Cache, at model.Position) []fieldValue {
			if c.Key == nil {
				return nil
			}
			return one("cache:key", c.Key.Name, at)
		})},
		{side: SideRunner, values: caches(func(c model.Cache, at model.Position) []fieldValue {
			if c.Key == nil {
				return nil
			}
			return one("cache:key:prefix", c.Key.Prefix, at)
		})},
		{side: SideRunner, values: caches(func(c model.Cache, at model.Position) []fieldValue {
			return each("cache:paths", c.Paths, at)
		})},
		{side: SideRunner, values: caches(func(c model.Cache, at model.Position) []fieldValue {
			return each("cache:fallback_keys", c.FallbackKeys, at)
		})},
		{side: SideRunner, values: caches(func(c model.Cache, at model.Position) []fieldValue {
			return one("cache:policy", c.Policy, at)
		})},
		{side: SideGitLab, values: func(j *model.Job) []fieldValue {
			return variableValues("variables", ownVariables(p, j.Variables), j.Pos)
		}},
		{side: SideGitLab, values: environment(func(e *model.Environment, at model.Position) []fieldValue {
			return one("environment:name", e.Name, at)
		})},
		{side: SideGitLab, values: environment(func(e *model.Environment, at model.Position) []fieldValue {
			return one("environment:url", e.URL, at)
		})},
		{side: SideGitLab, values: environment(func(e *model.Environment, at model.Position) []fieldValue {
			return one("environment:deployment_tier", e.DeploymentTier, at)
		})},
		{side: SideGitLab, values: environment(func(e *model.Environment, at model.Position) []fieldValue {
			return one("environment:auto_stop_in", e.AutoStopIn, at)
		})},
		{side: SideGitLab, values: func(j *model.Job) []fieldValue {
			var out []fieldValue
			for _, name := range slices.Sorted(maps.Keys(j.IDTokens)) {
				out = append(out, each("id_tokens:"+name+":aud", j.IDTokens[name].Audience, j.Pos)...)
			}
			return out
		}},
		{side: SideGitLab, values: func(j *model.Job) []fieldValue {
			return one("resource_group", j.ResourceGroup, j.Pos)
		}},
		{side: SideGitLab, values: func(j *model.Job) []fieldValue {
			return each("tags", j.Tags, j.Pos)
		}},
		{side: SideGitLab, values: func(j *model.Job) []fieldValue {
			if j.Trigger == nil {
				return nil
			}
			return one("trigger:project", j.Trigger.Project, j.Pos)
		}},
		{kind: kindIf, values: jobRules(func(r model.Rule) []fieldValue {
			return one("rules:if", r.If, r.IfPos)
		})},
		{side: SidePattern, values: jobRules(func(r model.Rule) []fieldValue {
			return changesPaths("rules:changes", r.Changes, r.Pos)
		})},
		{side: SidePattern, values: jobRules(func(r model.Rule) []fieldValue {
			return changesCompareTo("rules:changes:compare_to", r.Changes, r.Pos)
		})},
		{side: SidePattern, values: jobRules(func(r model.Rule) []fieldValue {
			return existsPaths("rules:exists", r.Exists, r.Pos)
		})},
		{side: SideGitLab, values: jobRules(func(r model.Rule) []fieldValue {
			return variableValues("rules:variables", r.Variables, r.Pos)
		})},
		{kind: kindIf, values: func(j *model.Job) []fieldValue {
			if j.Only == nil {
				return nil
			}
			return each("only:variables", j.Only.Variables, j.Pos)
		}},
		{kind: kindIf, values: func(j *model.Job) []fieldValue {
			if j.Except == nil {
				return nil
			}
			return each("except:variables", j.Except.Variables, j.Pos)
		}},
	}
}

func one(key, text string, at model.Position) []fieldValue {
	if text == "" {
		return nil
	}
	return []fieldValue{{key: key, text: text, pos: at}}
}

func each(key string, texts []string, at model.Position) []fieldValue {
	var out []fieldValue
	for _, t := range texts {
		out = append(out, one(key, t, at)...)
	}
	return out
}

func variableValues(prefix string, vs model.Variables, fallback model.Position) []fieldValue {
	order := vs.Order
	if len(order) == 0 {
		order = slices.Sorted(maps.Keys(vs.Values))
	}
	var out []fieldValue
	for _, name := range order {
		v, ok := vs.Values[name]
		if !ok || (v.Expand != nil && !*v.Expand) {
			continue
		}
		at := v.Pos
		if at.IsZero() {
			at = fallback
		}
		out = append(out, one(prefix+":"+name, v.Value, at)...)
	}
	return out
}

func ownVariables(p *model.Pipeline, vs model.Variables) model.Variables {
	own := make(map[string]model.Variable, len(vs.Values))
	for name, v := range vs.Values {
		if !p.InheritedGlobal(name, v) {
			own[name] = v
		}
	}

	return model.Variables{Values: own, Order: vs.Order}
}

func changesPaths(key string, c *model.Changes, at model.Position) []fieldValue {
	if c == nil {
		return nil
	}
	return each(key, c.Paths, at)
}

func changesCompareTo(key string, c *model.Changes, at model.Position) []fieldValue {
	if c == nil || c.CompareTo == nil {
		return nil
	}
	return one(key, *c.CompareTo, at)
}

func existsPaths(key string, e *model.Exists, at model.Position) []fieldValue {
	if e == nil {
		return nil
	}
	return each(key, e.Paths, at)
}

func jobRules(of func(model.Rule) []fieldValue) func(*model.Job) []fieldValue {
	return func(j *model.Job) []fieldValue {
		var out []fieldValue
		for _, r := range j.Rules {
			if r.Pos.IsZero() {
				r.Pos = j.Pos
			}
			out = append(out, of(r)...)
		}
		return out
	}
}

func workflowRules(of func(model.WorkflowRule) []fieldValue) func(*model.Pipeline) []fieldValue {
	return func(p *model.Pipeline) []fieldValue {
		if p.Workflow == nil {
			return nil
		}
		var out []fieldValue
		for _, r := range p.Workflow.Rules {
			if r.Pos.IsZero() {
				r.Pos = p.Workflow.Pos
			}
			out = append(out, of(r)...)
		}
		return out
	}
}

func caches(of func(model.Cache, model.Position) []fieldValue) func(*model.Job) []fieldValue {
	return func(j *model.Job) []fieldValue {
		var out []fieldValue
		for _, c := range j.Cache {
			out = append(out, of(c, j.Pos)...)
		}
		return out
	}
}

func environment(of func(*model.Environment, model.Position) []fieldValue) func(*model.Job) []fieldValue {
	return func(j *model.Job) []fieldValue {
		if j.Environment == nil {
			return nil
		}
		return of(j.Environment, j.Pos)
	}
}
