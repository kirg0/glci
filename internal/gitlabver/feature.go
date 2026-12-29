package gitlabver

import "strconv"

type Feature int

const (
	FeatUnaryNot Feature = iota
	FeatInputsArray
	FeatInputsArrayOptions
	FeatRulesNeeds
	FeatIncludeComponent
	FeatComponentLatest
	FeatManualConfirmation
	FeatInterpPosixEscape
	FeatInterpSplit
	FeatRunKeyword
	FeatNeedsSameStage
	FeatInputsRules
	FeatInputsStringAnyValue
	FeatComponentNameDot
	FeatTriggerStrategyMirror

	featureCount
)

type FeatureInfo struct {
	Syntax string
	Since  Version
	Note   string
}

func featureTable() []FeatureInfo {
	return []FeatureInfo{
		FeatUnaryNot: {
			Syntax: `the unary "!" of rules:if`,
			Since:  New(18, 11, 0),
			Note:   "SPEC §12.1: the operator exists in GitLab from 18.11, verified against the sources",
		},
		FeatInputsArray: {
			Syntax: "spec:inputs type: array",
			Since:  New(16, 11, 0),
			Note:   "doc/ci/inputs/_index.md at v18.11.9-ee: \"Introduced in GitLab 16.11\"; no feature flag in the history block",
		},
		FeatInputsArrayOptions: {
			Syntax: "options: on a spec:inputs input of type: array",
			Since:  New(19, 0, 0),
			Note:   "doc/ci/inputs/_index.md, \"Array inputs with options\": \"Introduced in GitLab 19.0\"; at v18.11.9-ee Ci::Inputs::ArrayInput does not override validate_options, so the base class answers \"Options can only be used with string and number inputs\", and at master it does",
		},
		FeatRulesNeeds: {
			Syntax: "rules:needs",
			Since:  New(16, 2, 0),
			Note:   "gitlab-org/gitlab!112725 adds it in 16.0 behind introduce_rules_with_needs, off by default; !125223 enables it in 16.2, which is the first release a default instance accepts the key",
		},
		FeatIncludeComponent: {
			Syntax: "include:component",
			Since:  New(16, 3, 0),
			Note:   "doc/ci/components/_index.md history: 16.0 experimental behind ci_namespace_catalog_experimental, flag removed in 16.3, beta in 16.6, GA in 17.0; 16.3 is the first release without the flag",
		},
		FeatComponentLatest: {
			Syntax: "the ~latest component version",
			Since:  New(16, 11, 0),
			Note:   "doc/ci/components/_index.md at v18.11.9-ee: partial semver and ~latest \"Introduced in GitLab 16.11\"",
		},
		FeatManualConfirmation: {
			Syntax: "manual_confirmation:",
			Since:  New(17, 0, 0),
			Note:   "gitlab-org/gitlab!148778, milestone 17.0, adds manual_confirmation to the job keywords",
		},
		FeatInterpPosixEscape: {
			Syntax: "the posix_escape interpolation function",
			Since:  New(18, 6, 0),
			Note:   "doc/ci/inputs/_index.md history: \"Introduced in GitLab 18.6\" (issue #568289); no flag",
		},
		FeatInterpSplit: {
			Syntax: "the split interpolation function",
			Since:  New(19, 2, 0),
			Note:   "doc/ci/inputs/_index.md history: introduced in 19.2 behind ci_interpolation_split_function, off by default; the release without the flag is not established, so the gate takes the introduction release and accepts too much rather than too little (ADR-0021)",
		},
		FeatRunKeyword: {
			Syntax: "run:",
			Since:  New(17, 4, 0),
			Note:   "bisected over gitlab-org/gitlab tags: doc/ci/yaml/index.md has no run in the job keywords at v17.3.0-ee and has it at v17.4.0-ee; the 17.5 of SPEC §9.9 is the wording of an example diagnostic, not a fact",
		},
		FeatNeedsSameStage: {
			Syntax: "needs: on a job of the same stage",
			Since:  New(14, 2, 0),
			Note:   "gitlab-org/gitlab!68844 \"Move stage warning for needs reference\", milestone 14.2, closing gitlab-org/gitlab#30632 \"Allow needs: (DAG) to refer to a job in the same stage\"; the rule it relaxed is lib/gitlab/ci/yaml_processor.rb validate_job_dependency!, which at v18.11.0-ee reads dependency_stage_index <= job_stage_index - non-strict, so the same stage passes, while up to 14.1 the target had to sit in a strictly earlier one",
		},
		FeatInputsRules: {
			Syntax: "rules: on a spec:inputs input",
			Since:  New(18, 7, 0),
			Note:   "gitlab-org/gitlab!205726 adds the key in 18.6 behind ci_dynamic_pipeline_inputs, default_enabled: false; the flag is enabled by default in 18.7 and its definition file is removed between 18.7 and 18.8 by !215951, so 18.7 is the first release where an instance with default settings takes the key (ADR-0077)",
		},
		FeatInputsStringAnyValue: {
			Syntax: "a value of any type for a spec:inputs input of type: string",
			Since:  New(17, 11, 0),
			Note:   "bisected over gitlab-org/gitlab tags: at v17.10.0-ee lib/ci/pipeline_creation/inputs/base_input.rb:79-82 validates without coercion, string_input.rb:25-30 refuses a value that is not a String and :43 skips the regex for it; at v17.11.0-ee base_input.rb:81-87 run_validations calls coerced_value before validate_type and string_input.rb:55-58 coerces with super.to_s",
		},
		FeatComponentNameDot: {
			Syntax: "a dot in a CI/CD component name",
			Since:  New(19, 2, 0),
			Note:   `gitlab-org/gitlab 8baf5438 "Allow dots in CI/CD component template filenames", !243843, merged 2026-07-06; no feature flag; first tag carrying it v19.2.0-ee; v18.11.9-ee components_project.rb:10 TEMPLATE_PATH_REGEX '^templates\/[\w-]+(?:\/template)?\.yml$'`,
		},
		FeatTriggerStrategyMirror: {
			Syntax: "trigger:strategy: mirror",
			Since:  New(18, 2, 0),
			Note:   "lib/gitlab/ci/config/entry/trigger.rb: at v18.1.0-ee the entry takes depend alone, at v18.2.0-ee it takes depend and mirror",
		},
	}
}

func Features() []Feature {
	out := make([]Feature, 0, featureCount)
	for f := Feature(0); f < featureCount; f++ {
		out = append(out, f)
	}
	return out
}

func (f Feature) Info() FeatureInfo {
	table := featureTable()
	if f < 0 || int(f) >= len(table) {
		return FeatureInfo{}
	}
	return table[f]
}

func (f Feature) String() string {
	if info := f.Info(); info.Syntax != "" {
		return info.Syntax
	}
	return "feature(" + strconv.Itoa(int(f)) + ")"
}
