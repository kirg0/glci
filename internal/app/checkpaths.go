package app

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

const (
	unnamedProjectDir  = "/builds/project"
	environmentNameVar = "CI_ENVIRONMENT_NAME"
)

func pathExpander(res CheckResult, opts LintOptions) func(rj *model.ResolvedJob, path string) (string, bool) {
	facts := res.variables.facts()
	tables := sync.OnceValue(func() jobTables {
		// Without an origin remote the directory has no name, yet a path under it is a project path under any name
		if vars.ProjectDir(facts) == "" {
			facts.ProjectDir = unnamedProjectDir
		}

		return newJobTables(res, opts, facts)
	})
	var mu sync.Mutex
	jobs := map[*model.ResolvedJob]*jobPathValues{}

	return func(rj *model.ResolvedJob, path string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		v, ok := jobs[rj]
		if !ok {
			v = newJobPathValues(tables(), rj)
			jobs[rj] = v
		}

		return v.expand(path)
	}
}

type jobPathValues struct {
	final              vars.Collection
	raw                vars.Collection
	masked             []string
	projectDir         string
	writtenEnvironment string
	usable             map[string]bool
}

func newJobPathValues(t jobTables, rj *model.ResolvedJob) *jobPathValues {
	v, _ := t.of(rj, 0, time.Time{})
	var environment string
	if rj.Environment != nil {
		environment = rj.Environment.Name
	}

	return &jobPathValues{
		final:              v.values,
		raw:                v.raw,
		masked:             v.masked,
		projectDir:         jobValue(v.values, "CI_PROJECT_DIR"),
		writtenEnvironment: environment,
		// No job has an id before the run, and the tables state 0 for it
		usable: map[string]bool{"CI_JOB_ID": false, "CI_JOB_URL": false},
	}
}

func (v *jobPathValues) expand(path string) (string, bool) {
	for _, name := range namesExpandedIn(path) {
		if !v.isUsable(name) {
			return "", false
		}
	}

	return projectRelative(runnerExpand(v.final, path), v.projectDir), true
}

// An undefined name inside a value expands to nothing, so the final value does not tell that one was missing
func (v *jobPathValues) isUsable(name string) bool {
	if known, ok := v.usable[name]; ok {
		return known
	}
	v.usable[name] = false
	value, ok := v.final.Value(name)
	if !ok || v.holdsSecret(value) {
		return false
	}
	defs := v.raw.Stack(name)
	v.usable[name] = len(defs) == 0 || v.isUsableDefinition(name, defs)

	return v.usable[name]
}

func (v *jobPathValues) isUsableDefinition(name string, defs []vars.Var) bool {
	if len(defs) == 0 || defs[0].Source == vars.SourceUnknown || defs[0].Masked {
		return false
	}
	if from := transformedFrom(defs[0]); from != "" && !v.isUsablePredefined(from) {
		return false
	}
	for _, ref := range v.namesIn(defs[0]) {
		if ref == name {
			if !v.isUsableDefinition(name, defs[1:]) {
				return false
			}
		} else if !v.isUsable(ref) {
			return false
		}
	}

	return true
}

// A slug, a hash or a part of a value does not hold the secret that the value holds
func transformedFrom(d vars.Var) string {
	if d.Level != vars.LevelPredefined {
		return ""
	}
	switch d.Name {
	case "CI_ENVIRONMENT_SLUG", "CI_ENVIRONMENT_ID":
		return environmentNameVar
	case "CI_ENVIRONMENT_TIER":
		if d.Source == vars.SourceDerived {
			return environmentNameVar
		}
	case "CI_COMMIT_REF_SLUG":
		return "CI_COMMIT_REF_NAME"
	case "CI_DEFAULT_BRANCH_SLUG":
		return "CI_DEFAULT_BRANCH"
	case "CI_JOB_NAME_SLUG", "CI_JOB_GROUP_NAME":
		return "CI_JOB_NAME"
	case "CI_COMMIT_TITLE", "CI_COMMIT_DESCRIPTION":
		return "CI_COMMIT_MESSAGE"
	case "CI_MERGE_REQUEST_TITLE":
		if d.Source == vars.SourceMergeRequest {
			return "CI_COMMIT_MESSAGE"
		}
	case "CI_PROJECT_ID", "CI_PROJECT_NAMESPACE_ID":
		if d.Source == vars.SourceSynthetic {
			return "CI_PROJECT_PATH"
		}
	case "CI_PROJECT_NAME", "CI_PROJECT_NAMESPACE", "CI_PROJECT_ROOT_NAMESPACE", "CI_PROJECT_PATH_SLUG", "CI_PROJECT_NAMESPACE_SLUG",
		"CI_PAGES_HOSTNAME", "CI_PAGES_URL",
		"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX", "CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX":
		return "CI_PROJECT_PATH"
	}

	return ""
}

func (v *jobPathValues) isUsablePredefined(name string) bool {
	defs := v.raw.Stack(name)
	i := slices.IndexFunc(defs, func(d vars.Var) bool { return d.Level == vars.LevelPredefined })

	return i >= 0 && !v.holdsSecret(defs[i].Value) && v.isUsableDefinition(name, defs[i:])
}

func (v *jobPathValues) namesIn(d vars.Var) []string {
	text, raw := d.Value, d.Raw || d.File
	if d.Level == vars.LevelPredefined {
		switch d.Name {
		case environmentNameVar:
			text, raw = v.writtenEnvironment, false
		case "CI_ENVIRONMENT_URL", "CI_JOB_IMAGE":
			raw = false
		}
	}
	if raw {
		return nil
	}
	names := namesExpandedIn(text)
	for _, ref := range vars.Refs(text, vars.SideGitLab) {
		names = append(names, ref.Name)
	}
	slices.Sort(names)

	return slices.Compact(names)
}

func (v *jobPathValues) holdsSecret(value string) bool {
	return slices.ContainsFunc(v.masked, func(secret string) bool { return strings.Contains(value, secret) })
}

func namesExpandedIn(text string) []string {
	var names []string
	_, _, _ = vars.Expand(text, vars.SideRunner, func(name string) (string, bool) {
		names = append(names, name)

		return "", true
	}, vars.Options{})

	return names
}
