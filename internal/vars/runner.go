package vars

import (
	"slices"
	"strconv"

	"github.com/kirg0/glci/internal/errs"
)

const tempProjectDirVar = "RUNNER_TEMP_PROJECT_DIR"

type FeatureFlag struct {
	Name    string
	Default bool
}

// The registry of GitLab Runner 18.11.0, helpers/featureflags/flags.go
func FeatureFlags() []FeatureFlag {
	return []FeatureFlag{
		{"FF_CLEAN_UP_FAILED_CACHE_EXTRACT", false},
		{"FF_CONCRETE", false},
		{"FF_DISABLE_AUTOMATIC_TOKEN_ROTATION", false},
		{"FF_DISABLE_POWERSHELL_STDIN", false},
		{"FF_DISABLE_UMASK_FOR_DOCKER_EXECUTOR", false},
		{"FF_DISABLE_UMASK_FOR_KUBERNETES_EXECUTOR", false},
		{"FF_ENABLE_BASH_EXIT_CODE_CHECK", false},
		{"FF_ENABLE_JOB_CLEANUP", false},
		{"FF_ENABLE_JOB_INPUTS_INTERPOLATION", true},
		{"FF_EXPORT_HIGH_CARDINALITY_METRICS", false},
		{"FF_GIT_URLS_WITHOUT_TOKENS", false},
		{"FF_HASH_CACHE_KEYS", false},
		{"FF_KUBERNETES_HONOR_ENTRYPOINT", false},
		{"FF_LOG_IMAGES_CONFIGURED_FOR_JOB", false},
		{"FF_MASK_ALL_DEFAULT_TOKENS", true},
		{"FF_NETWORK_PER_BUILD", false},
		{"FF_POSIXLY_CORRECT_ESCAPES", false},
		{"FF_PRINT_POD_EVENTS", false},
		{"FF_RESOLVE_FULL_TLS_CHAIN", false},
		{"FF_SCRIPT_SECTIONS", false},
		{"FF_SCRIPT_TO_STEP_MIGRATION", false},
		{"FF_SECRET_RESOLVING_FAILS_IF_MISSING", true},
		{"FF_SET_PERMISSIONS_BEFORE_CLEANUP", true},
		{"FF_SKIP_NOOP_BUILD_STAGES", true},
		{"FF_TEST_FEATURE", false},
		{"FF_TIMESTAMPS", true},
		{"FF_USE_ADAPTIVE_REQUEST_CONCURRENCY", true},
		{"FF_USE_ADVANCED_POD_SPEC_CONFIGURATION", false},
		{"FF_USE_DIRECT_DOWNLOAD", true},
		{"FF_USE_DOCKER_AUTOSCALER_DIAL_STDIO", true},
		{"FF_USE_DUMB_INIT_WITH_KUBERNETES_EXECUTOR", false},
		{"FF_USE_DYNAMIC_TRACE_FORCE_SEND_INTERVAL", false},
		{"FF_USE_EXPONENTIAL_BACKOFF_STAGE_RETRY", true},
		{"FF_USE_FASTZIP", false},
		{"FF_USE_FLEETING_ACQUIRE_HEARTBEATS", false},
		{"FF_USE_GITALY_CORRELATION_ID", true},
		{"FF_USE_GIT_BUNDLE_URIS", true},
		{"FF_USE_GIT_NATIVE_CLONE", false},
		{"FF_USE_GIT_PROACTIVE_AUTH", false},
		{"FF_USE_INIT_WITH_DOCKER_EXECUTOR", false},
		{"FF_USE_JOB_ROUTER", false},
		{"FF_USE_LEGACY_GCS_CACHE_ADAPTER", false},
		{"FF_USE_LEGACY_KUBERNETES_EXECUTION_STRATEGY", false},
		{"FF_USE_LEGACY_S3_CACHE_ADAPTER", false},
		{"FF_USE_NEW_BASH_EVAL_STRATEGY", false},
		{"FF_USE_POD_ACTIVE_DEADLINE_SECONDS", true},
		{"FF_USE_POWERSHELL_PATH_RESOLVER", false},
		{"FF_USE_WINDOWS_JOB_OBJECT", false},
		{"FF_USE_WINDOWS_LEGACY_PROCESS_STRATEGY", false},
		{"FF_WAIT_FOR_POD_TO_BE_REACHABLE", false},
	}
}

// The runner sets one of CI_DISPOSABLE_ENVIRONMENT and CI_SHARED_ENVIRONMENT, never both: the second is for an executor
// without a container per job
func RunnerOverrides() []string {
	return []string{
		"CI_DISPOSABLE_ENVIRONMENT",
		"CI_RUNNER_EXECUTABLE_ARCH",
		"CI_RUNNER_REVISION",
		"CI_RUNNER_VERSION",
		tempProjectDirVar,
	}
}

func RunnerNames() []string {
	flags := FeatureFlags()
	out := make([]string, 0, len(flags)+1)
	for _, f := range flags {
		out = append(out, f.Name)
	}
	out = append(out, tempProjectDirVar)
	slices.Sort(out)
	return out
}

func runnerVar(name, value string) Var {
	return Var{
		Name:   name,
		Value:  value,
		Raw:    true,
		Level:  LevelPredefined,
		Source: SourceSynthetic,
		Origin: SourceSynthetic.String(),
	}
}

// The server may have put a replaced value into another variable, so the caller has to go on masking the replaced ones
func LayRunner(server Collection, predef Result, tempDir func(projectDir string) string) (laid, replaced []Var, warnings errs.List) {
	defs := server.Vars()
	for i, v := range defs {
		if v.Level == LevelPredefined && (v.Name == "CI_ENVIRONMENT_URL" || v.Name == "CI_JOB_IMAGE") {
			defs[i].Raw = false
		}
	}
	replaced = slices.Clone(server.maskOnly)
	var over []Var
	owned := map[string]bool{}
	for _, name := range RunnerOverrides() {
		owned[name] = true
		if p, _ := predef.Lookup(name); p.Defined {
			over = append(over, runnerVar(name, p.Value))
		}
	}
	flags, warnings := resolvedFlags(server.maskOnly, defs, over)
	for _, f := range flags {
		owned[f.Name] = true
	}
	for _, v := range defs {
		if owned[v.Name] {
			replaced = append(replaced, v)
		} else {
			laid = append(laid, v)
		}
	}
	laid = slices.Concat(laid, flags, over)
	if dir, _ := NewCollection(RunnerPass(laid, nil)).Value("CI_PROJECT_DIR"); dir != "" {
		laid = append(laid, runnerVar(tempProjectDirVar, tempDir(dir)))
	}
	return laid, replaced, warnings
}

func resolvedFlags(hidden, defs, over []Var) ([]Var, errs.List) {
	table := FeatureFlags()
	flags := make([]Var, 0, len(table))
	for _, f := range table {
		flags = append(flags, runnerVar(f.Name, strconv.FormatBool(f.Default)))
	}
	// The runner reads a reference to a file variable as a path, and no path is a boolean
	asWritten := func(name string) string { return "$" + name }
	server := slices.Concat(hidden, flags, defs, over)
	passed := RunnerPass(server, asWritten)
	users := map[string]Var{}
	from := len(hidden) + len(flags)
	for _, v := range passed[from : from+len(defs)] {
		users[v.Name] = v
	}
	var warnings errs.List
	for i, f := range table {
		v, ok := users[f.Name]
		if !ok {
			continue
		}
		on, err := strconv.ParseBool(v.Value)
		if err != nil || v.File {
			shown := MaskText
			if !v.File {
				shown = MaskIn(v.Value, slices.Concat(server, passed))
			}
			warnings.Addf("", v.Pos, "%s %q is not a boolean, the default %t is used", f.Name, shown, f.Default)
			continue
		}
		flags[i].Value = strconv.FormatBool(on)
	}
	return flags, warnings
}
