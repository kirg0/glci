package check

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	templatesDir  = "templates"
	componentFile = "template.yml"
	componentExt  = ".yml"
	rivalExt      = ".yaml"
	readmeFile    = "README.md"
	latestVersion = "~latest"
	latestTag     = "latest"
	versionPrefix = "v?"
)

func ComponentChecks() []Check {
	return []Check{
		envCheck(CompLayout, nil, nil, runCompLayout),
		envCheck(CompSpec, nil, nil, runCompSpec),
		envCheck(CompVersion, []ID{EnvGit}, componentGitResources, runCompVersion),
		envCheck(CompReadme, nil, nil, runCompReadme),
	}
}

func componentGitResources(e *Env) []ResourceKey {
	if e.opts.Root == "" {
		return nil
	}

	return gitResources(gitContextKey, gitTagsKey)(e)
}

func (e *Env) target() gitlabver.Target {
	if e.opts.Target.Version.IsZero() {
		return gitlabver.Target{Version: gitlabver.LatestKnown(), Source: gitlabver.SourceLatestKnown}
	}

	return e.opts.Target
}

const (
	nameWithDot    = `^[\w.-]+$`
	nameWithoutDot = `^[\w-]+$`
)

func componentName(target gitlabver.Target) *regexp.Regexp {
	if target.Supports(gitlabver.FeatComponentNameDot) {
		return regexp.MustCompile(nameWithDot)
	}

	return regexp.MustCompile(nameWithoutDot)
}

func fullVersion() *regexp.Regexp {
	return regexp.MustCompile(`^` + versionPrefix + `((?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*))(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
}

func partialVersion() *regexp.Regexp {
	return regexp.MustCompile(`^(\d+(?:\.\d+)?)$`)
}

func versionReference() *regexp.Regexp {
	return regexp.MustCompile("(\\$CI_SERVER_FQDN|\\$\\{CI_SERVER_FQDN\\}|[\\w.-]+)(?::\\d+)?/((?:[\\w.-]+/)*[\\w.-]+)/([\\w.-]+)@([^\\s\"'`<>()\\[\\]{},;]+)")
}

type origin struct {
	host    string
	project string
}

func (o origin) names(host, project string) bool {
	if project != o.project {
		return false
	}
	if strings.HasPrefix(host, "$") {
		return true
	}

	return strings.EqualFold(host, o.host)
}

type component struct {
	name string
	path string
}

type finding struct {
	path string
	msg  string
	warn bool
}

type componentLayout struct {
	components []component
	findings   []finding
	flat       map[string]bool
	target     gitlabver.Target
	paths      int
}

func (e *Env) templateFiles() ([]string, Result, bool) {
	if e.opts.Root == "" {
		return nil, notApplicable("no repository root was given"), false
	}
	dir, err := fsguard.ResolveInRepo(e.opts.Root, templatesDir)
	if err != nil {
		return nil, failed(templatesDir+"/ could not be listed: "+err.Error(), ""), false
	}
	found, err := fsguard.GlobInRepo(dir, "**")
	if err != nil {
		return nil, failed(templatesDir+"/ could not be listed: "+err.Error(), ""), false
	}

	files := make([]string, 0, len(found))
	for _, f := range found {
		if rel, err := filepath.Rel(dir, f); err == nil && rel != "." {
			files = append(files, filepath.ToSlash(rel))
		}
	}
	if len(files) == 0 {
		return nil, notApplicable("the repository root has no templates/ directory with files in it"), false
	}
	slices.Sort(files)

	return files, Result{}, true
}

func (e *Env) readmePath() (string, error) {
	names, err := fsguard.FilesInRepo(e.opts.Root, ".")
	if err != nil || !slices.Contains(names, readmeFile) {
		return "", err
	}

	return fsguard.ResolveInRepo(e.opts.Root, readmeFile)
}

func layoutOf(files []string, target gitlabver.Target) componentLayout {
	l := componentLayout{flat: make(map[string]bool), target: target}
	nested := make(map[string][]string)
	var dirs []string
	for _, f := range files {
		dir, rest, inDir := strings.Cut(f, "/")
		if !inDir {
			l.flatFile(f)

			continue
		}
		if _, seen := nested[dir]; !seen {
			dirs = append(dirs, dir)
		}
		nested[dir] = append(nested[dir], rest)
	}
	for _, dir := range dirs {
		l.directory(dir, nested[dir])
	}
	if len(l.components) == 0 {
		l.findings = append(l.findings, finding{
			path: templatesDir + "/",
			msg:  "holds no component: neither templates/<name>.yml nor templates/<name>/template.yml exists",
		})
	}

	slices.SortFunc(l.components, func(a, b component) int { return strings.Compare(a.path, b.path) })
	slices.SortFunc(l.findings, func(a, b finding) int {
		return cmp.Or(strings.Compare(a.path, b.path), strings.Compare(a.msg, b.msg))
	})

	return l
}

func (l *componentLayout) flatFile(f string) {
	at := templatesDir + "/" + f
	switch path.Ext(f) {
	case componentExt:
		name := strings.TrimSuffix(f, componentExt)
		if problem := l.nameProblem(name); problem != "" {
			l.findings = append(l.findings, finding{path: at, msg: problem})

			return
		}
		l.flat[name] = true
		l.paths++
		l.components = append(l.components, component{name: name, path: at})
	case rivalExt:
		l.findings = append(l.findings, finding{path: at, msg: rivalMsg})
	}
}

const rivalMsg = "GitLab takes a component from a .yml file only, so this .yaml file is not one"

func (l *componentLayout) directory(dir string, rest []string) {
	at := templatesDir + "/" + dir + "/"
	rival := strings.TrimSuffix(componentFile, componentExt) + rivalExt
	switch {
	case slices.Contains(rest, componentFile):
		entry := at + componentFile
		problem := l.nameProblem(dir)
		if problem == "" {
			l.paths++
		}
		switch {
		case problem != "":
			l.findings = append(l.findings, finding{path: entry, msg: problem})
		case l.flat[dir]:
			l.findings = append(l.findings, finding{
				path: entry,
				msg:  fmt.Sprintf("%s/%s%s has the same component name %s and wins, so this file is never used", templatesDir, dir, componentExt, strconv.Quote(dir)),
			})
		default:
			l.components = append(l.components, component{name: dir, path: entry})
		}
	case slices.Contains(rest, rival):
		l.findings = append(l.findings, finding{path: at + rival, msg: rivalMsg})
	case slices.ContainsFunc(rest, isYAMLFile):
		l.findings = append(l.findings, finding{
			path: at,
			msg:  "holds YAML files but no " + componentFile + ", so GitLab sees no component in it",
			warn: true,
		})
	}
}

func isYAMLFile(p string) bool {
	ext := path.Ext(p)

	return ext == componentExt || ext == rivalExt
}

func (l *componentLayout) nameProblem(name string) string {
	switch {
	case componentName(l.target).MatchString(name):
		return ""
	case regexp.MustCompile(nameWithDot).MatchString(name):
		if gate := l.target.Require(gitlabver.FeatComponentNameDot); gate != nil {
			return fmt.Sprintf("the component name %s: %s", strconv.Quote(name), gate.Error())
		}
	}

	return badName(name)
}

func badName(name string) string {
	return fmt.Sprintf("the component name %s is not made of letters, digits, _, . and -, so GitLab does not take it as a component", strconv.Quote(name))
}

func (l componentLayout) names() []string {
	names := make([]string, 0, len(l.components))
	for _, c := range l.components {
		names = append(names, c.name)
	}

	return names
}

func findingsResult(lines []string, pass string) Result {
	if len(lines) == 0 {
		return passed(pass)
	}
	detail := lines[0]
	if len(lines) > 1 {
		detail = fmt.Sprintf("%s and %d more", detail, len(lines)-1)
	}

	return failed(detail, strings.Join(lines, "\n"))
}

func runCompLayout(_ context.Context, e *Env) Result {
	files, r, ok := e.templateFiles()
	if !ok {
		return r
	}
	target := e.target()
	l := layoutOf(files, target)

	lines := make([]string, 0, len(l.findings)+1)
	failing := false
	if limit := target.ComponentsLimit(); l.paths > limit {
		lines = append(lines, fmt.Sprintf("templates/ holds %d components and a CI/CD Catalog release of GitLab %s takes at most %d; "+
			"GitLab refuses the release: Release cannot contain more than %d components", l.paths, target.Version, limit, limit))
		failing = true
	}
	for _, f := range l.findings {
		lines = append(lines, f.path+": "+f.msg)
		failing = failing || !f.warn
	}

	res := findingsResult(lines, count(len(l.components), "component")+": "+shortList(l.names()))
	if res.Status == StatusFail && !failing {
		res.Status = StatusWarn
	}

	return res
}

func runCompSpec(_ context.Context, e *Env) Result {
	files, r, ok := e.templateFiles()
	if !ok {
		return r
	}
	l := layoutOf(files, e.target())
	if len(l.components) == 0 {
		return notApplicable("templates/ holds no component")
	}

	var lines []string
	unread := 0
	for _, c := range l.components {
		found, read := e.specFindings(c.path)
		if !read {
			unread++

			continue
		}
		lines = append(lines, found...)
	}
	if unread == len(l.components) {
		return notApplicable("no component file could be read as YAML")
	}

	pass := "every component has a spec: header and a description for every input"
	var note string
	if unread > 0 {
		note = count(unread, "component file") + " not readable as YAML left to cfg.*"
		pass += "; " + note
	}

	res := findingsResult(lines, pass)
	if res.Status == StatusFail && note != "" {
		res.Long += "\n" + note
	}

	return res
}

func (e *Env) specFindings(rel string) ([]string, bool) {
	abs, err := fsguard.ResolveInRepo(e.opts.Root, rel)
	if err != nil {
		return nil, false
	}
	src, err := parser.ReadFile(abs)
	if err != nil {
		return nil, false
	}
	parsed, diags := yamlutil.Parse(rel, src)
	if !diags.IsEmpty() || parsed == nil {
		return nil, false
	}
	if parsed.Specs == nil {
		return []string{rel + ": no spec: header document, so the consumer sees no declared input"}, true
	}

	target := e.target()
	res, _ := resolve.Spec(parsed.Specs, resolve.SpecOptions{Target: target})
	if res.Spec == nil {
		return nil, true
	}

	var lines []string
	for _, name := range res.Spec.Order {
		in := res.Spec.Inputs[name]
		if in != nil && strings.TrimSpace(in.Description) != "" {
			continue
		}
		at := rel
		if in != nil && in.Pos.Line > 0 {
			at = fmt.Sprintf("%s:%d:%d", rel, in.Pos.Line, in.Pos.Col)
		}
		lines = append(lines, fmt.Sprintf("%s: input %s has no description", at, strconv.Quote(name)))
	}

	return lines, true
}

func runCompReadme(_ context.Context, e *Env) Result {
	if _, r, ok := e.templateFiles(); !ok {
		return r
	}
	readme, err := e.readmePath()
	if err != nil {
		return failed("the repository root could not be listed: "+err.Error(), "")
	}
	if readme == "" {
		return failed("the repository root has no README.md, which the CI/CD catalog requires of a component project",
			"The name is case-sensitive: readme.md or README.MD does not count.")
	}

	return passed("README.md is in the repository root")
}

type versionRef struct {
	line    int
	name    string
	version string
}

func runCompVersion(ctx context.Context, e *Env) Result {
	files, r, ok := e.templateFiles()
	if !ok {
		return r
	}
	if e.opts.NoGit {
		return notApplicable(noGitDetail)
	}
	l := layoutOf(files, e.target())
	if len(l.components) == 0 {
		return notApplicable("templates/ holds no component to take a version of")
	}
	readme, err := e.readmePath()
	if err != nil {
		return failed("the repository root could not be listed: "+err.Error(), "")
	}
	if readme == "" {
		return notApplicable("there is no README.md in the repository root to take component versions from")
	}

	c, r, ok := e.repoContext(ctx)
	if !ok {
		return r
	}
	var own origin
	switch c.RemoteURL.State {
	case gitctx.ValuePresent:
		own = origin{host: vars.RemoteHost(c.RemoteURL.Text), project: vars.RemoteProjectPath(c.RemoteURL.Text)}
		if own.project == "" {
			return notApplicable("the URL of origin names no project, so references to this project cannot be told from others")
		}
	case gitctx.ValueAbsent:
		return notApplicable("the repository has no origin remote, so references to this project cannot be told from others")
	default:
		return failed("git did not say whether origin exists: "+c.RemoteURL.Reason, "")
	}

	src, err := parser.ReadFile(readme)
	if err != nil {
		return failed("README.md could not be read: "+err.Error(), "")
	}
	refs := versionRefs(string(src), own, l.names())
	if len(refs) == 0 {
		return notApplicable("README.md references no version of a component of " + own.project)
	}

	tags, err := fetch(ctx, e, gitTagsKey, func(pctx context.Context) ([]string, error) {
		g, err := e.gitReader()
		if err != nil {
			return nil, err
		}

		return g.Tags(pctx)
	})
	if err != nil {
		return failed("git did not list the tags: "+err.Error(), "")
	}

	var lines []string
	judged := 0
	for _, ref := range refs {
		v := judgeVersion(ref.version, tags)
		if !v.judged {
			continue
		}
		judged++
		if v.problem == "" {
			continue
		}
		line := fmt.Sprintf("%s:%d: %s@%s %s", readmeFile, ref.line, ref.name, ref.version, v.problem)
		if v.hint != "" {
			line += "; " + v.hint
		}
		lines = append(lines, line)
	}

	pass := count(judged, "component reference") + " to " + own.project + " in README.md name ~latest or an existing tag"
	if rest := len(refs) - judged; rest > 0 {
		pass += "; " + count(rest, "reference") + " to a branch, a commit or another ref not judged"
	}

	return findingsResult(lines, pass)
}

func versionRefs(text string, own origin, names []string) []versionRef {
	re := versionReference()
	var refs []versionRef
	for i, line := range strings.Split(text, "\n") {
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			if !own.names(m[1], m[2]) || !slices.Contains(names, m[3]) {
				continue
			}
			refs = append(refs, versionRef{line: i + 1, name: m[3], version: strings.TrimRight(m[4], ".:")})
		}
	}

	return refs
}

type versionVerdict struct {
	judged  bool
	problem string
	hint    string
}

func judgeVersion(version string, tags []string) versionVerdict {
	full, partial := fullVersion(), partialVersion()
	switch {
	case strings.Contains(version, "$"):
		return versionVerdict{}
	case version == latestVersion:
		return versionVerdict{judged: true}
	case version == latestTag:
		if slices.Contains(tags, latestTag) {
			return versionVerdict{judged: true}
		}

		return versionVerdict{
			judged:  true,
			problem: "names no local git tag",
			hint:    "write ~latest for the newest version; @latest is a ref named latest",
		}
	case full.MatchString(version):
		switch {
		case slices.Contains(tags, version):
			return versionVerdict{judged: true}
		case !strings.HasPrefix(version, "v") && slices.Contains(tags, "v"+version):
			return versionVerdict{
				judged:  true,
				problem: "names no local git tag",
				hint:    "the catalog takes the tag name exactly: tag v" + version + " exists",
			}
		default:
			return versionVerdict{judged: true, problem: "names no local git tag"}
		}
	case partial.MatchString(version):
		prefix := version + "."
		if slices.ContainsFunc(tags, func(tag string) bool {
			m := full.FindStringSubmatch(tag)

			return m != nil && m[2] == "" && strings.HasPrefix(m[1], prefix)
		}) {
			return versionVerdict{judged: true}
		}

		return versionVerdict{judged: true, problem: "matches no local semantic-version tag"}
	default:
		return versionVerdict{}
	}
}
