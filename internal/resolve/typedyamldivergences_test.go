package resolve_test

// Ratchet: changes with knownYAMLDivergences in one diff; growth moves the border
const yamlDivergenceRatchet = 113

var yamlDivergenceReasons = map[int]string{
	213: "a sequence or a mapping as a mapping key is valid YAML; Psych reads it and the server prints it as Ruby's inspect, glci's parser refuses it",
	218: "a quoted key Psych would read as something other than a string is printed bare, so it is read back as a number",
	219: "the server keeps nil, 1 and true apart from their texts until the keys become strings, where the key that is not a string wins; glci keeps the last written",
	220: "an integer past 64 bits or a float past the range of a double is Ruby's own number, glci keeps the text or wraps it",
	233: "a tag on a mapping key is applied by the server, glci reads the tag itself as the key",
	234: "an explicit tag on a value is applied, ignored or refused by Psych, glci carries it to the printer",
	638: "an alias as a mapping key is the scalar it names, glci reads the asterisk as the key",
	639: "a key :a is a Ruby symbol and loses its colon among the string keys",
	640: "a merge key whose value is not a mapping stays an ordinary key named <<, and one tagged !!str is never a merge",
	641: "the server splits documents at --- before parsing, so a %TAG directive is a document of its own with libyaml's syntax error; glci's text is its own",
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
		merged: []string{
			"/.x/0 = string a",
			"/.x/1 = string b",
			"/test/script/0 = string echo",
			"/variables/* = string x",
		},
	},
	"019_key_alias_to_scalar": {
		tail: 638,
		merged: []string{
			"/.x = string NAME",
			"/test/script/0 = string echo",
			"/variables/* = string x",
		},
	},
	"020_key_alias_to_bool": {
		tail: 638,
		merged: []string{
			"/.x = bool true",
			"/test/script/0 = string echo",
			"/variables/* = string x",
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
	"023_keys_null_then_empty": {
		tail: 219,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/ = string y",
		},
	},
	"025_keys_null_and_empty_in_job": {
		tail: 219,
		errs: []string{
			"jobs:test config contains unknown keys: ",
		},
		merged: []string{
			"/test/ = string y",
			"/test/script/0 = string echo",
		},
	},
	"026_keys_null_and_empty_jobs": {
		tail: 219,
		errs: []string{
			"jobs:job name can't be blank",
		},
		merged: []string{
			"//script/0 = string echo",
			"/test/script/0 = string echo",
		},
	},
	"027_keys_null_and_empty_hidden": {
		tail: 219,
		merged: []string{
			"/.h/ = string y",
			"/test/script/0 = string echo",
		},
	},
	"029_keys_bool_and_its_text": {
		tail: 219,
		merged: []string{
			"/.h/true = string y",
			"/test/script/0 = string echo",
		},
	},
	"030_keys_int_and_its_text": {
		tail: 219,
		merged: []string{
			"/.h/1 = string y",
			"/test/script/0 = string echo",
		},
	},
	"033_keys_int_and_its_text_variables": {
		tail: 219,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/1 = string y",
		},
	},
	"036_bignum_notations": {
		tail: 220,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/A = string 0xFFFFFFFFFFFFFFFFFF",
			"/variables/B = string 07777777777777777777777777",
			"/variables/C = string 0b1111111111111111111111111111111111111111111111111111111111111111111111",
			"/variables/D = string 123_456_789_012_345_678_901_234_567_890",
			"/variables/E = string 123,456,789,012,345,678,901,234",
			"/variables/F = string +18446744073709551616",
		},
	},
	"037_bignum_sexagesimal": {
		tail: 220,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/A = int -1800",
		},
	},
	"039_bignum_key_hidden": {
		tail: 220,
		merged: []string{
			"/.h/0xFFFFFFFFFFFFFFFFFF = string y",
			"/.h/18446744073709551616 = string x",
			"/test/script/0 = string echo",
		},
	},
	"040_bignum_parallel": {
		tail: 220,
		merged: []string{
			"/test/parallel = string 18446744073709551616",
			"/test/script/0 = string echo",
		},
	},
	"041_bignum_retry": {
		tail: 220,
		merged: []string{
			"/test/retry = string 18446744073709551616",
			"/test/script/0 = string echo",
		},
	},
	"042_bignum_script": {
		tail: 220,
		merged: []string{
			"/test/before_script/0 = string 18446744073709551616",
			"/test/script/0 = string echo",
		},
	},
	"043_float_overflow": {
		tail: 220,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/A = string 1.0e+400",
			"/variables/B = string -1.0e+400",
			"/variables/C = float64 0",
		},
	},
	"045_quoted_keys_hidden": {
		tail: 640,
		errs: []string{
			"merge key << takes an alias or a sequence of aliases",
		},
	},
	"047_quoted_key_variables": {
		tail: 218,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/1000 = string x",
		},
	},
	"049_symbol_key": {
		tail: 639,
		merged: []string{
			"/.h/:a = string v",
			"/test/script/0 = string echo",
		},
	},
	"051_tag_value_str_true": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!str survived phase 5",
		},
	},
	"052_tag_value_str_int": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!str survived phase 5",
		},
	},
	"053_tag_value_str_null": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!str survived phase 5",
		},
	},
	"054_tag_value_str_empty": {
		tail: 234,
		errs: []string{
			"YAML syntax error: unexpected scalar value",
		},
	},
	"055_tag_value_str_date": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!str survived phase 5",
		},
	},
	"056_tag_value_str_octal": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!str survived phase 5",
		},
	},
	"057_tag_value_bool_yes": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!bool survived phase 5",
		},
	},
	"058_tag_value_bool_quoted": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!bool survived phase 5",
		},
	},
	"059_tag_value_bool_other": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!bool survived phase 5",
		},
	},
	"060_tag_value_int_quoted": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!int survived phase 5",
		},
	},
	"061_tag_value_int_other": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!int survived phase 5",
		},
	},
	"062_tag_value_int_float": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!int survived phase 5",
		},
	},
	"063_tag_value_float_quoted": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!float survived phase 5",
		},
	},
	"064_tag_value_float_int": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!float survived phase 5",
		},
	},
	"065_tag_value_float_other": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!float survived phase 5",
		},
	},
	"066_tag_value_null_text": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!null survived phase 5",
		},
	},
	"067_tag_value_null_empty": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!null survived phase 5",
		},
	},
	"068_tag_value_binary": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!binary survived phase 5",
		},
	},
	"069_tag_value_timestamp": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!timestamp survived phase 5",
		},
	},
	"070_tag_value_timestamp_text": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!timestamp survived phase 5",
		},
	},
	"071_tag_value_unknown_local": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !foo survived phase 5",
		},
	},
	"072_tag_value_unknown_local_int": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !foo survived phase 5",
		},
	},
	"073_tag_value_unknown_global": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!foo survived phase 5",
		},
	},
	"074_tag_value_nonspecific": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag ! survived phase 5",
		},
	},
	"075_tag_value_nonspecific_true": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag ! survived phase 5",
		},
	},
	"076_tag_value_verbatim_str": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !<tag:yaml.org,2002:str> survived phase 5",
		},
	},
	"077_tag_value_local_str": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !str survived phase 5",
		},
	},
	"078_tag_value_local_int": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !int survived phase 5",
		},
	},
	"079_tag_value_local_float": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !float survived phase 5",
		},
	},
	"080_tag_value_ruby_symbol": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/symbol survived phase 5",
		},
	},
	"081_tag_value_ruby_sym": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/sym survived phase 5",
		},
	},
	"082_tag_value_ruby_regexp": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/regexp survived phase 5",
		},
	},
	"083_tag_value_ruby_range": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/range survived phase 5",
		},
	},
	"084_tag_value_ruby_class": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/class survived phase 5",
		},
	},
	"085_tag_value_ruby_object": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/object:Object survived phase 5",
		},
	},
	"086_tag_value_ruby_string": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !ruby/string survived phase 5",
		},
	},
	"087_tag_value_str_sequence": {
		tail: 234,
		errs: []string{
			"YAML syntax error: unexpected scalar value type",
		},
	},
	"089_tag_script_seq": {
		tail: 234,
		merged: []string{
			"render: test.script: tag !!seq survived phase 5",
		},
	},
	"090_tag_job_map": {
		tail: 234,
		merged: []string{
			"render: test: tag !!map survived phase 5",
		},
	},
	"091_tag_job_unknown": {
		tail: 234,
		merged: []string{
			"render: test: tag !foo survived phase 5",
		},
	},
	"092_tag_script_unknown": {
		tail: 234,
		merged: []string{
			"render: test.script: tag !foo survived phase 5",
		},
	},
	"093_tag_script_set": {
		tail: 234,
		merged: []string{
			"render: .h: tag !!set survived phase 5",
		},
	},
	"094_tag_omap": {
		tail: 234,
		merged: []string{
			"render: .h: tag !!omap survived phase 5",
		},
	},
	"095_tag_script_item": {
		tail: 234,
		errs: []string{
			"jobs:test:script config should be a string or a nested array of strings up to 10 levels deep",
		},
		merged: []string{
			"render: test.script[0]: tag !!str survived phase 5",
		},
	},
	"096_tag_when_str": {
		tail: 234,
		merged: []string{
			"render: test.when: tag !!str survived phase 5",
		},
	},
	"097_tag_allow_failure_str": {
		tail: 234,
		merged: []string{
			"render: test.allow_failure: tag !!str survived phase 5",
		},
	},
	"098_tag_allow_failure_bool": {
		tail: 234,
		errs: []string{
			"jobs:test allow failure should be a hash or a boolean value",
		},
		merged: []string{
			"render: test.allow_failure: tag !!bool survived phase 5",
		},
	},
	"099_tag_parallel_int": {
		tail: 234,
		merged: []string{
			"render: test.parallel: tag !!int survived phase 5",
		},
	},
	"100_tag_parallel_str": {
		tail: 234,
		merged: []string{
			"render: test.parallel: tag !!str survived phase 5",
		},
	},
	"101_tag_anchored": {
		tail: 234,
		merged: []string{
			"render: variables.A: tag !!str survived phase 5",
		},
	},
	"102_tag_directive": {
		tail: 641,
		errs: []string{
			"YAML syntax error: unexpected directive value. document not started",
		},
	},
	"103_tag_root_map": {
		tail: 234,
		merged: []string{
			"render: document root: tag !!map survived phase 5",
		},
	},
	"104_tag_key_str_no": {
		tail: 233,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/!!str = string x",
		},
	},
	"105_tag_key_str_int": {
		tail: 233,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/!!str = string x",
		},
	},
	"106_tag_key_bool": {
		tail: 233,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/!!bool = string x",
		},
	},
	"107_tag_key_int": {
		tail: 233,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/!!int = string x",
		},
	},
	"108_tag_key_unknown": {
		tail: 233,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/!foo = string x",
		},
	},
	"109_tag_key_job": {
		tail: 233,
		merged: []string{
			"/!!str/script/0 = string echo",
		},
	},
	"110_tag_key_job_keyword": {
		tail: 233,
		errs: []string{
			"jobs test config should implement the script:, run:, or trigger: keyword",
			"jobs config should contain at least one visible job",
		},
		merged: []string{
			"/test/!!str/0 = string echo",
		},
	},
	"111_tag_key_root_keyword": {
		tail: 233,
		errs: []string{
			"jobs !!str config should implement the script:, run:, or trigger: keyword",
		},
		merged: []string{
			"/!!str/A = string x",
			"/test/script/0 = string echo",
		},
	},
	"112_tag_key_null": {
		tail: 233,
		merged: []string{
			"/test/script/0 = string echo",
			"/variables/!!null = string x",
		},
	},
	"113_tag_key_hidden": {
		tail: 233,
		merged: []string{
			"/.h/!!str = string x",
			"/.h/false = string y",
			"/test/script/0 = string echo",
		},
	},
	"140_order_sequence_key_first": {
		tail: 213,
		errs: []string{
			"YAML syntax error: found an invalid key for this map",
		},
	},
	"143_order_symbol_key": {
		tail: 639,
		merged: []string{
			"/.h/:s = string x",
			"/.h/a = string y",
			"/.h/false = string z",
			"/test/script/0 = string echo",
		},
	},
	"144_keys_symbol_and_its_text": {
		tail: 639,
		merged: []string{
			"/.h/:a = string x",
			"/.h/a = string y",
			"/test/script/0 = string echo",
		},
	},
	"145_keys_text_and_its_symbol": {
		tail: 639,
		merged: []string{
			"/.h/:a = string x",
			"/.h/a = string y",
			"/test/script/0 = string echo",
		},
	},
	"146_keys_text_then_bool_nested_values": {
		tail: 219,
		merged: []string{
			"/.h/true/b = int 2",
			"/test/script/0 = string echo",
		},
	},
	"147_keys_int_and_text_extends": {
		tail: 219,
		merged: []string{
			"/.b/variables/1 = string x",
			"/test/extends = string .b",
			"/test/script/0 = string echo",
			"/test/variables/1 = string y",
		},
	},
	"150_keys_merge_text_over_int": {
		tail: 219,
		merged: []string{
			"/.b/1 = string x",
			"/.h/1 = string y",
			"/test/script/0 = string echo",
		},
	},
	"152_tag_merge_key_str": {
		tail: 640,
		errs: []string{
			"YAML syntax error: unexpected scalar value",
		},
	},
	"155_quoted_keys_without_merge": {
		tail: 218,
		merged: []string{
			"/.h/+Inf = string v",
			"/.h/010 = string v",
			"/.h/0x1F = string v",
			"/.h/1.5 = string v",
			"/.h/1000 = string v",
			"/.h/1:30 = string v",
			"/.h/1_0 = string v",
			"/.h/2024-01-01 = string v",
			"/.h/:a = string v",
			"/.h/= = string v",
			"/.h/no = string v",
			"/.h/null = string v",
			"/.h/true = string v",
			"/.h/y = string v",
			"/.h/~ = string v",
			"/test/script/0 = string echo",
		},
	},
	"156_merge_key_quoted_scalar": {
		tail: 640,
		errs: []string{
			"merge key << takes an alias or a sequence of aliases",
		},
	},
	"157_merge_key_plain_scalar": {
		tail: 640,
		errs: []string{
			"merge key << takes an alias or a sequence of aliases",
		},
	},
	"158_merge_key_list_of_scalars": {
		tail: 640,
		errs: []string{
			"merge key << source is not a mapping",
		},
	},
}
