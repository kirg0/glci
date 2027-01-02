package cli

import (
	"runtime"

	"github.com/kirg0/glci/internal/app"
)

type FlagType string

// A slice splits on commas, --var A=1,2 into two: every repeatable free-text flag is an array
const (
	FlagString      FlagType = "string"
	FlagBool        FlagType = "bool"
	FlagInt         FlagType = "int"
	FlagStringArray FlagType = "stringArray"
)

// Implemented is per flag, not per command, ADR-0026: a flag only some commands honour stays true and the rest
// refuse it in runnerFor; docker-host, pull and privileged follow the docker build tag, ADR-0300
type FlagSpec struct {
	Name        string
	Shorthand   string
	Type        FlagType
	Default     any
	Usage       string
	Command     string
	Implemented bool
}

// No default SPEC does not state: a non-empty pflag default would outrank config.yml, SPEC §6.1
func Flags() []FlagSpec {
	return append(globalFlags(), subcommandFlags()...)
}

func globalFlags() []FlagSpec {
	return []FlagSpec{
		// SPEC §4.2 writes "./.gitlab-ci.yml"; printed everywhere without the "./"
		{Name: "file", Shorthand: "f", Type: FlagStringArray, Default: []string{".gitlab-ci.yml"}, Usage: "path or glob of the pipeline configuration, repeatable", Implemented: true},
		{Name: "cwd", Shorthand: "C", Type: FlagString, Default: "", Usage: "project root", Implemented: true},
		{Name: "no-git", Type: FlagBool, Default: false, Usage: "do not read the git context; set CI_* by hand", Implemented: true},
		{Name: "as-template", Type: FlagBool, Default: false, Usage: "treat the file as a template or component, not as a pipeline", Implemented: true},
		{Name: "fixtures", Type: FlagStringArray, Default: []string{}, Usage: "glob of consumer fixtures to run against, repeatable", Implemented: true},
		{Name: "input", Type: FlagStringArray, Default: []string{}, Usage: "spec:inputs value as KEY=VAL or KEY:json=VAL, repeatable", Implemented: true},
		{Name: "input-file", Type: FlagStringArray, Default: []string{}, Usage: "YAML file of spec:inputs values, repeatable", Implemented: true},

		{Name: "profile", Shorthand: "p", Type: FlagString, Default: "default", Usage: "profile to resolve for", Implemented: true},
		{Name: "source", Type: FlagString, Default: "", Usage: "override CI_PIPELINE_SOURCE", Implemented: true},
		{Name: "ref", Type: FlagString, Default: "", Usage: "override the branch or tag", Implemented: true},
		{Name: "var", Type: FlagStringArray, Default: []string{}, Usage: "variable as KEY=VAL, repeatable", Implemented: true},
		{Name: "var-file", Type: FlagStringArray, Default: []string{}, Usage: "YAML or dotenv file of variables, repeatable", Implemented: true},
		{Name: "host-env", Type: FlagBool, Default: false, Usage: "let the environment of the host act as a variable source", Implemented: true},
		{Name: "strict-vars", Type: FlagBool, Default: false, Usage: "expanding an unknown variable is an error, not an empty string", Implemented: true},
		{Name: "ignore-var", Type: FlagStringArray, Default: []string{}, Usage: "pattern of variables never reported as undefined, repeatable", Implemented: true},
		{Name: "base-ref", Type: FlagString, Default: "", Usage: "base of the comparison for rules:changes", Implemented: true},
		{Name: "changed", Type: FlagStringArray, Default: []string{}, Usage: "treat this path as changed for rules:changes, repeatable", Implemented: true},

		{Name: "offline", Type: FlagBool, Default: false, Usage: "do not use the network; take unreachable includes from the cache", Implemented: true},
		{Name: "refresh-includes", Type: FlagBool, Default: false, Usage: "fetch includes again past the cache and overwrite it", Implemented: true},
		{Name: "allow-unknown-keys", Type: FlagBool, Default: false, Usage: "an unknown configuration key warns instead of failing", Implemented: true},
		{Name: "explain", Type: FlagBool, Default: false, Usage: "print the resolution trace: where every key came from", Implemented: true},
		{Name: "gitlab-version", Type: FlagString, Default: "", Usage: "target GitLab version; overrides gitlab.version of the configuration", Implemented: true},

		{Name: "stage", Type: FlagString, Default: "", Usage: "run this stage only", Implemented: true},
		{Name: "no-needs", Type: FlagBool, Default: false, Usage: "ignore needs when selecting jobs", Implemented: true},
		{Name: "manual", Type: FlagStringArray, Default: []string{}, Usage: "treat this manual job as started, repeatable", Implemented: true},
		{Name: "no-delay", Type: FlagBool, Default: false, Usage: "do not wait out start_in of when: delayed", Implemented: true},
		{Name: "concurrency", Type: FlagInt, Default: runtime.NumCPU(), Usage: "maximum number of jobs running at once", Implemented: true},
		{Name: "workspace", Type: FlagString, Default: "isolated", Usage: "working tree isolation of a job: isolated or shared", Implemented: true},
		{Name: "workspace-source", Type: FlagString, Default: "worktree", Usage: "what goes into an isolated workspace: head or worktree", Implemented: true},
		{Name: "runtime", Type: FlagString, Default: "", Usage: "container runtime: docker, podman or auto"},
		{Name: "docker-host", Type: FlagString, Default: "", Usage: "override the endpoint of the container runtime", Implemented: app.RuntimeInBuild},
		{Name: "pull", Type: FlagString, Default: "", Usage: "image pull policy: always, missing or never", Implemented: app.RuntimeInBuild},
		{Name: "privileged", Type: FlagBool, Default: false, Usage: "allow privileged services, which docker-in-docker needs", Implemented: app.RuntimeInBuild},
		{Name: "keep-containers", Type: FlagBool, Default: false, Usage: "do not remove the containers of a job when it ends", Implemented: true},
		{Name: "no-cache", Type: FlagBool, Default: false, Usage: "ignore cache:", Implemented: true},
		{Name: "no-artifacts", Type: FlagBool, Default: false, Usage: "neither save nor restore artifacts", Implemented: true},
		{Name: "pipeline-id", Type: FlagInt, Default: 0, Usage: "fix CI_PIPELINE_ID and CI_PIPELINE_IID instead of using the counter", Implemented: true},

		{Name: "recheck", Type: FlagBool, Default: false, Usage: "ask the network again instead of using the answers kept in state.json", Implemented: true},
		{Name: "skip-checks", Type: FlagStringArray, Default: []string{}, Usage: "comma-separated check IDs to skip, repeatable", Implemented: true},
		{Name: "fail-on", Type: FlagString, Default: "block", Usage: "what counts as a failure on exit: block or warn", Implemented: true},
		{Name: "non-interactive", Type: FlagBool, Default: false, Usage: "never ask; missing input counts at the severity of its check", Implemented: true},
		{Name: "password-command", Type: FlagString, Default: "", Usage: "command printing the master password on stdout", Implemented: true},

		{Name: "check-baseline", Type: FlagString, Default: "", Usage: "compare the pipeline composition against this baseline", Implemented: true},

		{Name: "output", Type: FlagString, Default: "", Usage: "output form: tui, pretty, plain, json or json-brief", Implemented: true},
		{Name: "tree-view", Type: FlagString, Default: "", Usage: "tree view: stages or graph; defaults to the width of the terminal", Implemented: true},
		{Name: "json", Type: FlagString, Default: "", Usage: "write the full glci.v1 event stream to this file", Implemented: true},
		{Name: "junit", Type: FlagString, Default: "", Usage: "write a JUnit XML report to this file", Implemented: true},
		{Name: "no-color", Type: FlagBool, Default: false, Usage: "disable colour, as NO_COLOR does", Implemented: true},

		{Name: "version", Type: FlagBool, Default: false, Usage: "print the version of glci and exit", Implemented: true},
	}
}

func subcommandFlags() []FlagSpec {
	return []FlagSpec{
		{Command: "clean", Name: "all", Type: FlagBool, Default: false, Usage: "also remove .glci/includes/ except its manual/", Implemented: true},
		{Command: "graph", Name: "format", Type: FlagString, Default: "", Usage: "output format: dot, mermaid or ascii", Implemented: true},
		{Command: "dump", Name: "form", Type: FlagString, Default: "", Usage: "form of the dump: merged or typed", Implemented: true},
		{Command: "baseline write", Name: "to", Type: FlagString, Default: "", Usage: "path to write the baseline to", Implemented: true},
		{Command: "baseline check", Name: "from", Type: FlagString, Default: "", Usage: "path to read the baseline from", Implemented: true},
		{Command: "diff", Name: "baseline", Type: FlagString, Default: "", Usage: "compare against this baseline or revision instead of two profiles", Implemented: true},
		{Command: "secrets set", Name: "from-file", Type: FlagString, Default: "", Usage: "read the value from this file", Implemented: true},
		{Command: "secrets export", Name: "format", Type: FlagString, Default: "", Usage: "export format: dotenv or json", Implemented: true},
		{Command: "secrets passwd", Name: "kdf-memory", Type: FlagInt, Default: 0, Usage: "lower the memory cost of Argon2id, in MiB", Implemented: true},
		{Command: "agent start", Name: "ttl", Type: FlagString, Default: "8h", Usage: "how long the agent lives, from 1m to 24h", Implemented: true},
		{Command: "agent start", Name: "foreground", Type: FlagBool, Default: false, Usage: "stay in this process instead of the background", Implemented: true},
		{Command: "profiles suggest", Name: "max", Type: FlagInt, Default: 0, Usage: "maximum number of profiles to generate, the base included; 0 is no limit", Implemented: true},
	}
}
