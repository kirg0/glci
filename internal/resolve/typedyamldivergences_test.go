package resolve_test

// Ratchet: changes with knownYAMLDivergences in one diff; growth moves the border
const yamlDivergenceRatchet = 26

var yamlDivergenceReasons = map[int]string{
	213: "a sequence or a mapping as a mapping key is valid YAML; Psych reads it and the server prints it as Ruby's inspect, glci's parser refuses it",
	219: "~ and \"\" are two keys until they become strings, so the server lists two empty unknown keys; glci's tree holds one key of one text",
	220: "the number is what the server reads; glci has no upper bound for an integer at retry:, and retry: 5 passes as well",
	234: "the tag is applied; glci does not refuse a string at parallel:, and parallel: '2' passes as well",
	641: "the server splits documents at --- before parsing, so a %TAG or %YAML directive is a document of its own with libyaml's syntax error; glci's text is its own",
}

var knownYAMLDivergences = map[string]yamlDivergence{
	"001_key_sequence_job": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"002_key_mapping_job": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"003_key_sequence_in_job": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"004_key_mapping_in_job": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"005_key_empty_sequence": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"006_key_empty_mapping": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"007_key_nested_sequence": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"008_key_sequence_of_types": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"009_key_mapping_of_types": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"010_key_block_sequence": {
		tail: 213,
		errs: []string{
			"YAML syntax error: unexpected scalar value type",
		},
	},
	"011_key_block_mapping": {
		tail: 213,
		errs: []string{
			"YAML syntax error: value is not allowed in this context. map key-value is pre-defined",
		},
	},
	"012_key_sequence_in_flow": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"013_key_mapping_in_flow": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"014_key_sequence_no_value": {
		tail: 213,
		errs: []string{
			"YAML syntax error: unexpected scalar value type",
		},
	},
	"015_key_sequence_twice": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"016_key_sequence_and_its_text": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"017_key_sequence_beside_a_valid_name": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"018_key_alias_to_sequence": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"021_key_sequence_in_environment": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"022_key_sequence_hidden_job": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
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
	"041_bignum_retry": {
		tail: 220,
		merged: []string{
			"/test/retry = int 18446744073709551616",
			"/test/script/0 = string echo",
		},
	},
	"100_tag_parallel_str": {
		tail: 234,
		merged: []string{
			"/test/parallel = string 2",
			"/test/script/0 = string echo",
		},
	},
	"102_tag_directive": {
		tail: 641,
		errs: []string{
			"YAML syntax error: unexpected directive value. document not started",
		},
	},
	"140_order_sequence_key_first": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"188_directive_yaml_version": {
		tail: 641,
		errs: []string{
			"YAML syntax error: unexpected directive value. document not started",
		},
	},
}
