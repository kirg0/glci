package resolve_test

// Ratchet: changes with knownYAMLDivergences in one diff; growth moves the border
const yamlDivergenceRatchet = 3

var yamlDivergenceReasons = map[int]string{
	219: "~ and \"\" are two keys until they become strings, so the server lists two empty unknown keys; glci's tree holds one key of one text",
	641: "the server splits documents at --- before parsing, so a %TAG or %YAML directive is a document of its own with libyaml's syntax error; glci's text is its own",
}

var knownYAMLDivergences = map[string]yamlDivergence{
	"025_keys_null_and_empty_in_job": {
		tail: 219,
		errs: []string{
			"jobs:test config contains unknown keys: ",
		},
		merged: []string{
			"/test/ = string x",
			"/test/script/0 = string echo",
		},
	},
	"102_tag_directive": {
		tail: 641,
		errs: []string{
			"YAML syntax error: unexpected directive value. document not started",
		},
	},
	"188_directive_yaml_version": {
		tail: 641,
		errs: []string{
			"YAML syntax error: unexpected directive value. document not started",
		},
	},
}
