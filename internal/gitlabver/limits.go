package gitlabver

const (
	defaultCIMaxIncludes           = 150
	defaultCINeedsSizeLimit        = 50
	defaultCIMaxTotalYAMLSizeBytes = 314_572_800
	defaultDotenvVariables         = 20
	defaultDotenvSize              = 5120
	defaultMaxArtifactsSize        = 100
	defaultMaxYAMLSizeBytes        = 2_097_152
	defaultMaxYAMLDepth            = 100
)

const matrixCombinationLimit = 200

const rulePathsLimit = 50

type Limits struct {
	CIMaxIncludes           int
	CINeedsSizeLimit        *int
	CIMaxTotalYAMLSizeBytes int64
	DotenvVariables         *int
	DotenvSize              *int64
	MaxArtifactsSize        int
	MaxYAMLSizeBytes        int64
	MaxYAMLDepth            int
}

func DefaultLimits() Limits {
	return Limits{
		CIMaxIncludes:           defaultCIMaxIncludes,
		CINeedsSizeLimit:        new(defaultCINeedsSizeLimit),
		CIMaxTotalYAMLSizeBytes: defaultCIMaxTotalYAMLSizeBytes,
		DotenvVariables:         new(defaultDotenvVariables),
		DotenvSize:              new(int64(defaultDotenvSize)),
		MaxArtifactsSize:        defaultMaxArtifactsSize,
		MaxYAMLSizeBytes:        defaultMaxYAMLSizeBytes,
		MaxYAMLDepth:            defaultMaxYAMLDepth,
	}
}

func (l Limits) WithDefaults() Limits {
	out := DefaultLimits()
	if l.CIMaxIncludes > 0 {
		out.CIMaxIncludes = l.CIMaxIncludes
	}
	if stated(l.CINeedsSizeLimit) {
		out.CINeedsSizeLimit = l.CINeedsSizeLimit
	}
	if l.CIMaxTotalYAMLSizeBytes > 0 {
		out.CIMaxTotalYAMLSizeBytes = l.CIMaxTotalYAMLSizeBytes
	}
	if stated(l.DotenvVariables) {
		out.DotenvVariables = l.DotenvVariables
	}
	if stated(l.DotenvSize) {
		out.DotenvSize = l.DotenvSize
	}
	if l.MaxArtifactsSize > 0 {
		out.MaxArtifactsSize = l.MaxArtifactsSize
	}
	if l.MaxYAMLSizeBytes > 0 {
		out.MaxYAMLSizeBytes = l.MaxYAMLSizeBytes
	}
	if l.MaxYAMLDepth > 0 {
		out.MaxYAMLDepth = l.MaxYAMLDepth
	}
	return out
}

// Zero in a plan limit is GitLab's own ban, not an absent key
func stated[T int | int64](limit *T) bool {
	return limit != nil && *limit >= 0
}

type LimitClass int

const (
	ClassInstanceSetting LimitClass = iota
	ClassPlanLimit
	ClassCodeConstant
)

type LimitDefault struct {
	Key    string
	Class  LimitClass
	Value  int64
	Source string
}

func LimitDefaults() []LimitDefault {
	return []LimitDefault{
		{
			Key:    "ci_max_includes",
			Class:  ClassInstanceSetting,
			Value:  defaultCIMaxIncludes,
			Source: "documented default (docs.gitlab.com/administration/cicd/limits), confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/settings: testdata/limits/instance.json",
		},
		{
			Key:    "ci_needs_size_limit",
			Class:  ClassPlanLimit,
			Value:  defaultCINeedsSizeLimit,
			Source: "documented plan limit default, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/plan_limits: testdata/limits/instance.json",
		},
		{
			Key:    "ci_max_total_yaml_size_bytes",
			Class:  ClassInstanceSetting,
			Value:  defaultCIMaxTotalYAMLSizeBytes,
			Source: "documented default, 2 MiB times 150 includes, changed in GitLab 17.3, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/settings: testdata/limits/instance.json",
		},
		{
			Key:    "dotenv_variables",
			Class:  ClassPlanLimit,
			Value:  defaultDotenvVariables,
			Source: "documented plan limit default, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/plan_limits: testdata/limits/instance.json",
		},
		{
			Key:    "dotenv_size",
			Class:  ClassPlanLimit,
			Value:  defaultDotenvSize,
			Source: "documented plan limit default, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/plan_limits: testdata/limits/instance.json",
		},
		{
			Key:    "max_artifacts_size",
			Class:  ClassInstanceSetting,
			Value:  defaultMaxArtifactsSize,
			Source: "megabytes, Settings.artifacts['max_size'] ||= 100 of the GitLab source, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/settings: testdata/limits/instance.json",
		},
		{
			Key:    "max_yaml_size_bytes",
			Class:  ClassInstanceSetting,
			Value:  defaultMaxYAMLSizeBytes,
			Source: "default of the application setting, 2 MiB since GitLab 17.3 and 1 MiB before, here 2 MiB on every target version, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/settings: testdata/limits/instance.json",
		},
		{
			Key:    "max_yaml_depth",
			Class:  ClassInstanceSetting,
			Value:  defaultMaxYAMLDepth,
			Source: "default of the application setting, confirmed on the oracle instance GitLab 18.11.9 by GET /api/v4/application/settings: testdata/limits/instance.json",
		},
	}
}

type limitRow struct {
	since Version
	limit int
}

func (t Target) atVersion(rows []limitRow, fallback int) int {
	if t.Version.IsZero() && len(rows) > 0 {
		return rows[len(rows)-1].limit
	}
	limit := fallback
	for _, row := range rows {
		if row.since.IsZero() || t.Version.AtLeast(row.since) {
			limit = row.limit
		}
	}
	return limit
}

// PARALLEL_LIMIT of parallel.rb, bounding parallel: and parallel:matrix alike: 50 at v15.7.0-ee, 200 at v15.8.0-ee
func matrixLimits() []limitRow {
	return []limitRow{{limit: 50}, {since: New(15, 8, 0), limit: matrixCombinationLimit}}
}

func (t Target) MatrixLimit() int {
	return t.atVersion(matrixLimits(), matrixCombinationLimit)
}

// One row: MAX_PATHS of exists.rb and the literal of changes.rb, both 50 at v18.11.0-ee; release not established
func rulePathsLimits() []limitRow {
	return []limitRow{{limit: rulePathsLimit}}
}

func (t Target) RulePathsLimit() int {
	return t.atVersion(rulePathsLimits(), rulePathsLimit)
}

const tagsLimit = 50

// ci_build_tags_limit of entry/tags.rb: no such file at v14.2.0, enabled by default at v14.3.0
func tagsLimits() []limitRow {
	return []limitRow{{limit: 0}, {since: New(14, 3, 0), limit: tagsLimit}}
}

func (t Target) TagsLimit() (int, bool) {
	limit := t.atVersion(tagsLimits(), tagsLimit)

	return limit, limit > 0
}

const (
	commandsNestingLimit = 10
	CommandsNestedOnce   = 2
)

// MAX_NESTING_LEVEL of entry/commands.rb: absent at v13.8.0, 10 at v13.9.0; the older refusal of any nesting before
// 12.5 is not told apart
func commandsNestingLimits() []limitRow {
	return []limitRow{{limit: CommandsNestedOnce}, {since: New(13, 9, 0), limit: commandsNestingLimit}}
}

// CommandsNestingLimit counts the arrays around a command of a script, the outer one included
func (t Target) CommandsNestingLimit() int {
	return t.atVersion(commandsNestingLimits(), commandsNestingLimit)
}

const componentsLimit = 100

// COMPONENTS_LIMIT of components_project.rb: 10, 30 at v16.9.0, 100 at v18.5.0
func componentsLimits() []limitRow {
	return []limitRow{{limit: 10}, {since: New(16, 9, 0), limit: 30}, {since: New(18, 5, 0), limit: componentsLimit}}
}

func (t Target) ComponentsLimit() int {
	return t.atVersion(componentsLimits(), componentsLimit)
}
