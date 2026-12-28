package model

import (
	"regexp"
	"slices"
	"time"
)

type Position struct {
	File string
	Line int
	Col  int
}

func At(file string, line, col int) Position {
	return Position{File: file, Line: line, Col: col}
}

func (p Position) IsZero() bool {
	return p.File == "" && p.Line == 0 && p.Col == 0
}

type Opaque any

type Pipeline struct {
	Spec      *Spec
	Stages    []string
	Variables Variables
	Default   *Defaults
	Workflow  *Workflow
	Jobs      map[string]*Job
	Order     []string
}

func (p *Pipeline) InheritedGlobal(name string, v Variable) bool {
	g, ok := p.Variables.Values[name]

	return ok && v.Pos == g.Pos && v.Value == g.Value && v.expands() == g.expands()
}

type OriginKind int

const (
	OriginRoot OriginKind = iota
	OriginIncludeLocal
	OriginIncludeRemote
	OriginTemplate
	OriginExtend
	OriginReference
	OriginDefault
	OriginGlobal
	OriginFlag
	OriginEnv
	OriginIncludeProject
	OriginWorkflow
)

func OriginKindLabels() []string {
	return []string{
		OriginRoot:           "root",
		OriginIncludeLocal:   "include:local",
		OriginIncludeRemote:  "include:remote",
		OriginTemplate:       "include:template",
		OriginExtend:         "extends",
		OriginReference:      "!reference",
		OriginDefault:        "default",
		OriginGlobal:         "global",
		OriginFlag:           "flag",
		OriginEnv:            "env",
		OriginIncludeProject: "include:project",
		OriginWorkflow:       "workflow:rules:variables",
	}
}

func (k OriginKind) String() string {
	labels := OriginKindLabels()
	if k < 0 || int(k) >= len(labels) || labels[k] == "" {
		return "unknown"
	}
	return labels[k]
}

type Origin struct {
	Kind     OriginKind
	Position Position
}

type Variable struct {
	Value       string
	Description string
	// Nil is expansion on, GitLab's default
	Expand  *bool
	Options []string
	Pos     Position
}

func (v Variable) expands() bool { return v.Expand == nil || *v.Expand }

type Variables struct {
	Values map[string]Variable
	Order  []string
}

type Defaults struct {
	Image         *Image
	Services      []Service
	BeforeScript  []string
	AfterScript   []string
	Cache         []Cache
	Artifacts     *Artifacts
	Tags          []string
	Timeout       time.Duration
	Retry         *Retry
	Interruptible *bool
	Hooks         *Hooks
	IDTokens      map[string]IDToken
}

type Spec struct {
	Inputs map[string]*Input
	Order  []string
}

type InputType string

const (
	InputTypeString  InputType = "string"
	InputTypeNumber  InputType = "number"
	InputTypeBoolean InputType = "boolean"
	InputTypeArray   InputType = "array"
)

func InputTypes() []InputType {
	return []InputType{
		InputTypeString, InputTypeNumber, InputTypeBoolean, InputTypeArray,
	}
}

func (t InputType) Valid() bool {
	return slices.Contains(InputTypes(), t)
}

type Input struct {
	Type       InputType
	Default    any
	HasDefault bool
	Options    []any
	Regex      string
	// Nil also when Regex does not compile: phase 3b reported it, a value check must not compile again
	Pattern     *regexp.Regexp
	Description string
	Rules       []InputRule
	Pos         Position
}

type InputRule struct {
	If         string
	Options    []any
	Default    any
	HasDefault bool
	DefaultPos Position
	Pos        Position
}

type Workflow struct {
	Rules      []WorkflowRule
	HasRules   bool
	Name       string
	AutoCancel *AutoCancel
	NamePos    Position
	Pos        Position
}

type AutoCancel struct {
	OnNewCommit  string
	OnJobFailure string
}

type WorkflowRule struct {
	If           string
	Changes      *Changes
	Exists       *Exists
	Clauses      []ClauseKind
	When         When
	Variables    Variables
	AutoCancel   *AutoCancel
	StartIn      Opaque
	AllowFailure Opaque
	Needs        Opaque
	IfPos        Position
	Pos          Position
}

type Service struct {
	Name       string
	Aliases    []string
	Entrypoint []string
	Command    []string
	PullPolicy []string
	Docker     *ImageDocker
	Variables  Variables
	Ports      []Opaque
	Kubernetes Opaque
}

type Image struct {
	Name       string
	Entrypoint []string
	PullPolicy []string
	Docker     *ImageDocker
	Kubernetes Opaque
	Ports      []Opaque
}

type ImageDocker struct {
	User     string
	Platform string
}

type AllowFailure struct {
	Allowed   bool
	ExitCodes []int
}

type Cache struct {
	Key          *CacheKey
	Paths        []string
	Policy       string
	Untracked    bool
	Unprotect    bool
	When         string
	FallbackKeys []string
}

type CacheKey struct {
	Name         string
	Files        []string
	FilesCommits []string
	Prefix       string
}

type Retry struct {
	Max       int
	When      []string
	ExitCodes []int
}

type Parallel struct {
	Count  int
	Matrix []MatrixEntry
}

type MatrixEntry struct {
	Values map[string][]string
	Order  []string
}

type When string

const (
	WhenOnSuccess When = "on_success"
	WhenOnFailure When = "on_failure"
	WhenAlways    When = "always"
	WhenManual    When = "manual"
	WhenDelayed   When = "delayed"
	WhenNever     When = "never"
)

func Whens() []When {
	return []When{WhenOnSuccess, WhenOnFailure, WhenAlways, WhenManual, WhenDelayed, WhenNever}
}

func (w When) Valid() bool {
	return slices.Contains(Whens(), w)
}

func WorkflowWhens() []When {
	return []When{WhenAlways, WhenNever}
}

func (w When) ValidWorkflow() bool {
	return slices.Contains(WorkflowWhens(), w)
}

type Rule struct {
	If      string
	Changes *Changes
	Exists  *Exists
	// As written, nil for if-changes-exists: GitLab stops at the first false clause, ADR-0172
	Clauses       []ClauseKind
	When          *When
	StartIn       *time.Duration
	AllowFailure  *AllowFailure
	Interruptible *bool
	Needs         []Need
	Variables     Variables
	IfPos         Position
	Pos           Position
}

type Changes struct {
	Paths         []string
	CompareTo     *string
	CompareToNull bool
}

type Exists struct {
	Paths   []string
	Project string
	Ref     string
}

type Need struct {
	Job string
	// Nil fetches every artifact, unlike false
	Artifacts *bool
	Optional  bool
	Pipeline  string
	Project   string
	Ref       string
	Parallel  *NeedParallel
}

type NeedParallel struct {
	Matrix []MatrixEntry
}

type Artifacts struct {
	Paths     []string
	Exclude   []string
	When      string
	ExpireIn  string
	ExposeAs  string
	Name      string
	Public    *bool
	Access    string
	Untracked bool
	Reports   *ArtifactReports
}

type ArtifactReports struct {
	JUnit                []string
	Dotenv               []string
	CoverageReport       *CoverageReport
	CodeQuality          []string
	Sast                 []string
	Dast                 []string
	SecretDetection      []string
	DependencyScanning   []string
	ContainerScanning    []string
	Terraform            []string
	CycloneDX            []string
	Annotations          []string
	Performance          []string
	BrowserPerformance   []string
	LoadPerformance      []string
	LicenseScanning      []string
	Metrics              []string
	LSIF                 []string
	Accessibility        []string
	CoverageFuzzing      []string
	APIFuzzing           []string
	ClusterImageScanning []string
	Requirements         []string
	RequirementsV2       []string
	RepositoryXray       []string
	Sarif                []string
}

type CoverageReport struct {
	CoverageFormat string
	Path           string
}

type Environment struct {
	Name           string
	URL            string
	OnStop         string
	Action         string
	AutoStopIn     string
	DeploymentTier string
	Kubernetes     Opaque
}

type Trigger struct {
	Project  string
	Branch   string
	Strategy string
	Include  []TriggerInclude
	Forward  *TriggerForward
}

type TriggerInclude struct {
	Local     string
	Project   string
	File      []string
	Ref       string
	Remote    string
	Template  string
	Component string
	Inputs    map[string]any
	Rules     []IncludeRule
	Integrity string
	Cache     Opaque
	Artifact  string
	Job       string
	Pos       Position
}

type IncludeRule struct {
	If      string
	Changes *Changes
	Exists  *Exists
	When    When
	Pos     Position
}

// Nil is unwritten, which the instance reads as true
type TriggerForward struct {
	PipelineVariables *bool
	YamlVariables     *bool
}

type Release struct {
	TagName     string
	TagMessage  string
	Name        string
	Description string
	Ref         string
	Milestones  []string
	ReleasedAt  string
	Assets      *ReleaseAssets
}

type ReleaseAssets struct {
	Links []ReleaseLink
}

type ReleaseLink struct {
	Name     string
	URL      string
	Filepath string
	LinkType string
}

type Pages struct {
	Enabled    *bool
	Publish    string
	PathPrefix string
	ExpireIn   string
}

type IDToken struct {
	Audience []string
}

type Secret struct {
	Name                 string
	File                 *bool
	Token                string
	Vault                Opaque
	AzureKeyVault        Opaque
	GCPSecretManager     Opaque
	GitLabSecretsManager Opaque
	AWSSecretsManager    Opaque
}

type Inherit struct {
	Default       *bool
	DefaultKeys   []string
	Variables     *bool
	VariableNames []string
}

type Hooks struct {
	PreGetSourcesScript []string
}

type DastConfiguration struct {
	SiteProfile    string
	ScannerProfile string
}

type Job struct {
	Name         string
	Stage        string
	Script       []string
	Run          []Opaque
	Image        *Image
	Services     []Service
	BeforeScript []string
	AfterScript  []string
	Variables    Variables
	Rules        []Rule
	HasRules     bool
	Only         *Filter
	Except       *Filter
	Needs        []Need
	Dependencies *[]string
	Artifacts    *Artifacts
	Cache        []Cache
	When         When
	StartIn      time.Duration
	// Nil survives phase 8: phase 11 takes the default from when:, SPEC §13.2
	AllowFailure  *AllowFailure
	Retry         *Retry
	Timeout       time.Duration
	Parallel      *Parallel
	Trigger       *Trigger
	Environment   *Environment
	Coverage      string
	Tags          []string
	ResourceGroup string
	Interruptible *bool
	Extends       []string
	// "template", "component" or "job"
	Kind     string
	Inherit  *Inherit
	Hooks    *Hooks
	Identity string

	IDTokens           map[string]IDToken
	Release            *Release
	Pages              *Pages
	Publish            string
	Secrets            map[string]Secret
	DastConfiguration  *DastConfiguration
	ManualConfirmation string

	Pos Position
}

// Besides trigger:, the resolver keeps a job without script: or run: only for a need on an upstream pipeline
func (j *Job) Bridge() bool {
	if j.Trigger != nil {
		return true
	}

	return len(j.Script) == 0 && j.Run == nil && slices.ContainsFunc(j.Needs, func(n Need) bool {
		return n.Pipeline != "" && n.Job == "" && n.Project == ""
	})
}

// Nil is an unwritten sub-key and no condition; a written empty refs: never holds
type Filter struct {
	Refs       []string
	Variables  []string
	Changes    []string
	Kubernetes string
}
