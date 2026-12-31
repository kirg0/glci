package config_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/testfs"
)

const ruleMatch = "https://zzz.example/ci/a.yml"

func ruleWriter(root string) config.RuleWriter {
	return config.RuleWriter{Root: root, KnownCheckID: func(string) bool { return true }}
}

func localRule() config.Include {
	return config.Include{Match: ruleMatch, Strategy: config.StrategyLocalFile, Path: "vendor/a.yml"}
}

func ruleItem(nl, indent string) string {
	lines := []string{`- match: "` + ruleMatch + `"`, `  strategy: "local_file"`, `  path: "vendor/a.yml"`}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(indent + l + nl)
	}

	return b.String()
}

func writeConfig(t *testing.T, root, src string) config.Snapshot {
	t.Helper()

	path := config.ConfigPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	return config.SnapshotOf(true, []byte(src))
}

func readConfig(t *testing.T, root string) string {
	t.Helper()

	got, err := os.ReadFile(config.ConfigPath(root))
	if err != nil {
		t.Fatalf("reading config.yml: %v", err)
	}

	return string(got)
}

func TestRuleWriterInsertsTextAndLeavesTheRestByteForByte(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		before string
		want   string
		why    string
	}{
		{
			name:   "block list at two spaces among comments",
			before: "# head\nversion: 1\nincludes:\n  # lead\n  - match: \"old\"\n    strategy: \"skip\"\n# tail\n",
			want:   "# head\nversion: 1\nincludes:\n" + ruleItem("\n", "  ") + "  # lead\n  - match: \"old\"\n    strategy: \"skip\"\n# tail\n",
			why:    "D6: the rule is the first element, indented like its siblings",
		},
		{
			name:   "block list flush with the key",
			before: "includes:\n- match: \"old\"\n  strategy: \"skip\"\nversion: 1\n",
			want:   "includes:\n" + ruleItem("\n", "") + "- match: \"old\"\n  strategy: \"skip\"\nversion: 1\n",
			why:    "D6: an item flush with the key is a valid block list, the rule keeps that indent",
		},
		{
			name:   "key with a trailing comment",
			before: "includes:   # rules\n  - match: \"old\"\n    strategy: \"skip\"\n",
			want:   "includes:   # rules\n" + ruleItem("\n", "  ") + "  - match: \"old\"\n    strategy: \"skip\"\n",
			why:    "D6: a comment after the key does not make it a flow form",
		},
		{
			name:   "empty block before another key",
			before: "includes:\nversion: 1\n",
			want:   "includes:\n" + ruleItem("\n", "  ") + "version: 1\n",
			why:    "D6: a key without items takes the rule at key indent plus two",
		},
		{
			name:   "key on the last line without a newline",
			before: "version: 1\nincludes:",
			want:   "version: 1\nincludes:\n" + ruleItem("\n", "  "),
			why:    "D6: the line break the file lacked is added before the rule",
		},
		{
			name:   "CRLF file",
			before: "version: 1\r\nincludes:\r\n  - match: \"old\"\r\n    strategy: \"skip\"\r\n",
			want:   "version: 1\r\nincludes:\r\n" + ruleItem("\r\n", "  ") + "  - match: \"old\"\r\n    strategy: \"skip\"\r\n",
			why:    "D6: inserted lines follow the line ending of the file and every old byte stays",
		},
		{
			name:   "CRLF file with comment lines before the key",
			before: "# zzz\r\nversion: 1\r\nincludes:\r\n  - match: \"old\"\r\n    strategy: \"skip\"\r\n",
			want:   "# zzz\r\nversion: 1\r\nincludes:\r\n" + ruleItem("\r\n", "  ") + "  - match: \"old\"\r\n    strategy: \"skip\"\r\n",
			why:    "D6: inserted lines follow the line ending of the file and every old byte stays",
		},
		{
			name:   "BOM before the key",
			before: "\xEF\xBB\xBFincludes:\n  - match: \"old\"\n    strategy: \"skip\"\n",
			want:   "\xEF\xBB\xBFincludes:\n" + ruleItem("\n", "  ") + "  - match: \"old\"\n    strategy: \"skip\"\n",
			why:    "D6: a BOM on the key line is neither dropped nor taken for indent",
		},
		{
			name:   "no key, file with a final newline",
			before: "# zzz\nversion: 1\n",
			want:   "# zzz\nversion: 1\nincludes:\n" + ruleItem("\n", "  "),
			why:    "D6: without the key the block goes to the end",
		},
		{
			name:   "no key, file without a final newline",
			before: "version: 1",
			want:   "version: 1\nincludes:\n" + ruleItem("\n", "  "),
			why:    "D6: the end of a file without a newline gets one before the block",
		},
		{
			name:   "no key, CRLF file without a final newline",
			before: "version: 1\r\n# zzz",
			want:   "version: 1\r\n# zzz\r\nincludes:\r\n" + ruleItem("\r\n", "  "),
			why:    "D6: the added newline is the file's own",
		},
		{
			name:   "empty file",
			before: "",
			want:   "includes:\n" + ruleItem("\n", "  "),
			why:    "D6: an empty file takes the bare block",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, tt.before)

			next, err := ruleWriter(root).Insert(seen, localRule())

			if err != nil {
				t.Fatalf("Insert: %v\nwhy: %s", err, tt.why)
			}
			if got := readConfig(t, root); got != tt.want {
				t.Errorf("config.yml = %q\nwant         %q\nwhy: %s", got, tt.want, tt.why)
			}
			if want := config.SnapshotOf(true, []byte(tt.want)); next != want {
				t.Errorf("returned snapshot = %+v, want the snapshot of the bytes written %+v", next, want)
			}
		})
	}
}

func TestRuleWriterCreatesAMissingFile(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)

	next, err := ruleWriter(root).Insert(config.Snapshot{}, localRule())

	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	want := "includes:\n" + ruleItem("\n", "  ")
	if got := readConfig(t, root); got != want {
		t.Errorf("config.yml = %q, want %q", got, want)
	}
	if wantSnap := config.SnapshotOf(true, []byte(want)); next != wantSnap {
		t.Errorf("returned snapshot = %+v, want %+v", next, wantSnap)
	}
	cfg, _, d := config.ParseConfig("config.yml", []byte(readConfig(t, root)))
	if !d.Errors.IsEmpty() {
		t.Fatalf("the created file does not load: %v", d.Errors)
	}
	if diff := cmp.Diff([]config.Include{localRule()}, cfg.Includes); diff != "" {
		t.Errorf("includes (-want +got):\n%s", diff)
	}
}

func TestRuleWriterQuotesScalars(t *testing.T) {
	t.Parallel()

	values := []string{
		`a"b`,
		`a\b`,
		`yes`,
		`a: b # c`,
		"- dash",
		"Ünï köde",
		"tab\there",
		"two\nlines",
		`'single'`,
		`{flow}`,
	}
	for _, v := range values {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, "includes:\n  - match: \"old\"\n    strategy: \"skip\"\n")
			rule := config.Include{Match: v, Strategy: config.StrategySkip, Reason: v}

			if _, err := ruleWriter(root).Insert(seen, rule); err != nil {
				t.Fatalf("Insert: %v", err)
			}

			cfg, _, d := config.ParseConfig("config.yml", []byte(readConfig(t, root)))
			if !d.Errors.IsEmpty() {
				t.Fatalf("config.yml does not load: %v", d.Errors)
			}
			if len(cfg.Includes) != 2 {
				t.Fatalf("includes = %+v, want the new rule and the old one", cfg.Includes)
			}
			if got := cfg.Includes[0]; got.Match != v || got.Reason != v || got.Strategy != config.StrategySkip {
				t.Errorf("first rule = %+v, want match and reason %q read back as written", got, v)
			}
			if got := cfg.Includes[1].Match; got != "old" {
				t.Errorf("second rule match = %q, want the old rule second", got)
			}
		})
	}
}

func TestRuleWriterWritesEveryStrategyItIsOffered(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rule config.Include
		want string
	}{
		{
			name: "local_file",
			rule: config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: "vendor/a.yml"},
			want: "- match: \"m\"\n  strategy: \"local_file\"\n  path: \"vendor/a.yml\"\n",
		},
		{
			name: "http with a token and a certificate authority",
			rule: config.Include{Match: "m", Strategy: config.StrategyHTTP, TokenSecret: "ZZZ_TOKEN", TLS: config.TLS{CAFile: "ca/zzz.pem"}},
			want: "- match: \"m\"\n  strategy: \"http\"\n  token_secret: \"ZZZ_TOKEN\"\n  tls:\n    ca_file: \"ca/zzz.pem\"\n",
		},
		{
			name: "gitlab_api",
			rule: config.Include{Match: "m", Strategy: config.StrategyGitLabAPI, URL: "https://gitlab.zzz.example", TokenSecret: "ZZZ_TOKEN"},
			want: "- match: \"m\"\n  strategy: \"gitlab_api\"\n  url: \"https://gitlab.zzz.example\"\n  token_secret: \"ZZZ_TOKEN\"\n",
		},
		{
			name: "proxy",
			rule: config.Include{Match: "m", Strategy: config.StrategyProxy, Proxy: "socks5://127.0.0.1:1080"},
			want: "- match: \"m\"\n  strategy: \"proxy\"\n  proxy: \"socks5://127.0.0.1:1080\"\n",
		},
		{
			name: "mirror",
			rule: config.Include{Match: "m", Strategy: config.StrategyMirror, URL: "https://mirror.zzz.example/a.yml", TokenSecret: "ZZZ_TOKEN"},
			want: "- match: \"m\"\n  strategy: \"mirror\"\n  url: \"https://mirror.zzz.example/a.yml\"\n  token_secret: \"ZZZ_TOKEN\"\n",
		},
		{
			name: "cached",
			rule: config.Include{Match: "m", Strategy: config.StrategyCached},
			want: "- match: \"m\"\n  strategy: \"cached\"\n",
		},
		{
			name: "skip with a reason",
			rule: config.Include{Match: "m", Strategy: config.StrategySkip, Reason: "zzz"},
			want: "- match: \"m\"\n  strategy: \"skip\"\n  reason: \"zzz\"\n",
		},
		{
			name: "skip without a reason",
			rule: config.Include{Match: "m", Strategy: config.StrategySkip},
			want: "- match: \"m\"\n  strategy: \"skip\"\n",
		},
	}
	const secrets = "secrets:\n  - name: ZZZ_TOKEN\n"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, secrets)

			if _, err := ruleWriter(root).Insert(seen, tt.rule); err != nil {
				t.Fatalf("Insert: %v", err)
			}

			if got, want := readConfig(t, root), secrets+"includes:\n  "+strings.ReplaceAll(strings.TrimSuffix(tt.want, "\n"), "\n", "\n  ")+"\n"; got != want {
				t.Errorf("config.yml = %q\nwant         %q", got, want)
			}
		})
	}
}

func TestRuleWriterRecordsTheSumOfTheFilePinned(t *testing.T) {
	t.Parallel()

	copies := map[string]string{
		"lf":   "zzz_copy:\n  script: [echo zzz]\n",
		"crlf": "zzz_copy:\r\n  script: [echo zzz]\r\n",
		"bom":  "\xEF\xBB\xBFzzz_copy:\n  script: [echo zzz]\n",
	}
	for name, body := range copies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := scratchRepo(t, map[string]string{"vendor/a.yml": body})
			seen := writeConfig(t, root, "version: 1\n")
			raw := sha256.Sum256([]byte(body))
			rule := config.Include{Match: "m", Strategy: config.StrategyPinned, File: "vendor/a.yml", SHA256: strings.Repeat("0", 64)}

			if _, err := ruleWriter(root).Insert(seen, rule); err != nil {
				t.Fatalf("Insert: %v", err)
			}

			cfg, _, d := config.ParseConfig("config.yml", []byte(readConfig(t, root)))
			if !d.Errors.IsEmpty() {
				t.Fatalf("config.yml does not load: %v", d.Errors)
			}
			if got, want := cfg.Includes[0].SHA256, hex.EncodeToString(raw[:]); got != want {
				t.Errorf("sha256 = %s, want %s of the bytes of the file, whatever the caller put in the rule", got, want)
			}
		})
	}
}

func TestRuleWriterRefuses(t *testing.T) {
	t.Parallel()

	const declared = "secrets:\n  - name: ZZZ_DECLARED\n"
	tests := []struct {
		name   string
		before string
		rule   config.Include
		files  map[string]string
		reason string
		why    string
	}{
		{
			name: "empty flow list", before: "includes: []\n", rule: localRule(),
			reason: "is not a block list the rule can be inserted into as text",
			why:    "D6: a flow form is refused, not rewritten",
		},
		{
			name: "flow list with items", before: "includes: [{match: old, strategy: skip}]\n", rule: localRule(),
			reason: "is not a block list the rule can be inserted into as text",
			why:    "D6: a flow form is refused, not rewritten",
		},
		{
			name: "match empty", before: "version: 1\n", rule: config.Include{Strategy: config.StrategySkip},
			reason: "an include rule needs a match", why: "D6: the config validator speaks",
		},
		{
			name: "local_file without a path", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: config.StrategyLocalFile},
			reason: `includes[0].path is required by strategy "local_file"`, why: "D6: the config validator speaks",
		},
		{
			name: "proxy with credentials", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: config.StrategyProxy, Proxy: "http://u:p@127.0.0.1:3128"},
			reason: "must not carry a user or a password", why: "D6: the config validator speaks",
		},
		{
			name: "mirror with a non-http url", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: config.StrategyMirror, URL: "ftp://zzz.example"},
			reason: "must be an http or https URL", why: "D6: the config validator speaks",
		},
		{
			name: "unknown strategy", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: "zzz"},
			reason: `unknown include strategy "zzz"`, why: "D6: the config validator speaks",
		},
		{
			name: "headers", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: config.StrategyHTTP, Headers: map[string]string{"X-Zzz": "zzz"}},
			reason: "headers are not written", why: "D6: header values never go through a prompt into a committed file",
		},
		{
			name: "undeclared token_secret", before: declared, rule: config.Include{Match: "m", Strategy: config.StrategyHTTP, TokenSecret: "ZZZ_UNDECLARED"},
			reason: `token_secret names a secret that is not declared under secrets: of config.yml: declare it there, then pick the strategy again`,
			why:    "D6: the exact refusal text",
		},
		{
			name: "token_secret with no secrets block", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: config.StrategyMirror, URL: "https://m.zzz.example", TokenSecret: "ZZZ_DECLARED"},
			reason: `token_secret names a secret that is not declared under secrets:`, why: "D6: a file without secrets: declares nothing",
		},
		{
			name: "pinned file missing", before: "version: 1\n", rule: config.Include{Match: "m", Strategy: config.StrategyPinned, File: "vendor/none.yml"},
			reason: `pinned copy "vendor/none.yml" cannot be read`, why: "D6: sha256 is computed from the file, which must exist",
		},
		{
			name: "config.yml that does not load", before: "includes: [\n", rule: localRule(),
			reason: "does not load", why: "D6: a file that fails the validator is not written into",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := scratchRepo(t, tt.files)
			seen := writeConfig(t, root, tt.before)

			next, err := ruleWriter(root).Insert(seen, tt.rule)

			if err == nil {
				t.Fatalf("Insert = nil, want a refusal\nwhy: %s", tt.why)
			}
			if !strings.Contains(err.Error(), tt.reason) {
				t.Errorf("error = %q, want it to contain %q\nwhy: %s", err, tt.reason, tt.why)
			}
			if got := readConfig(t, root); got != tt.before {
				t.Errorf("config.yml = %q after a refusal, want it untouched %q", got, tt.before)
			}
			if next != seen {
				t.Errorf("snapshot after a refusal = %+v, want the one given %+v", next, seen)
			}
		})
	}
}

func TestRuleWriterRefusesAPathOutsideTheRepository(t *testing.T) {
	t.Parallel()

	paths := []struct {
		name   string
		path   string
		reason fsguard.Reason
	}{
		{"parent segment", "../x.yml", fsguard.ReasonEscapesRoot},
		{"nested parent segment", "vendor/../../x.yml", fsguard.ReasonEscapesRoot},
		{"drive letter", `C:\x.yml`, fsguard.ReasonDriveLetter},
		{"unc path", `\\host\share\x.yml`, fsguard.ReasonAbsolute},
		{"glob that climbs out", "**/../../*", fsguard.ReasonEscapesRoot},
	}
	fields := []struct {
		name string
		rule func(p string) config.Include
	}{
		{"local_file path", func(p string) config.Include {
			return config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: p}
		}},
		{"pinned file", func(p string) config.Include {
			return config.Include{Match: "m", Strategy: config.StrategyPinned, File: p}
		}},
	}
	for _, f := range fields {
		for _, p := range paths {
			t.Run(f.name+"/"+p.name, func(t *testing.T) {
				t.Parallel()

				root := testfs.TempDir(t)
				seen := writeConfig(t, root, "version: 1\n")

				next, err := ruleWriter(root).Insert(seen, f.rule(p.path))

				var pe *fsguard.PathError
				if !errors.As(err, &pe) {
					t.Fatalf("Insert error = %v, want a *fsguard.PathError", err)
				}
				if pe.Reason != p.reason {
					t.Errorf("reason = %q, want %q", pe.Reason, p.reason)
				}
				if got := readConfig(t, root); got != "version: 1\n" {
					t.Errorf("config.yml = %q after a refusal, want it untouched", got)
				}
				if next != seen {
					t.Errorf("snapshot after a refusal = %+v, want the one given", next)
				}
			})
		}
	}
}

func TestRuleWriterRefusesASymlinkLeavingTheRepository(t *testing.T) {
	t.Parallel()

	for _, form := range []struct {
		name string
		rule config.Include
	}{
		{"local_file", config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: "link/a.yml"}},
		{"pinned", config.Include{Match: "m", Strategy: config.StrategyPinned, File: "link/a.yml"}},
	} {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			root := filepath.Join(base, "repo")
			outside := filepath.Join(base, "outside")
			for _, dir := range []string{root, outside} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(outside, "a.yml"), []byte("zzz:\n  script: [echo zzz]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
				t.Skipf("symlinks are not available here (Windows without Developer Mode?): %v; the Linux CI job must run this case", err)
			}
			seen := writeConfig(t, root, "version: 1\n")

			_, err := ruleWriter(root).Insert(seen, form.rule)

			var pe *fsguard.PathError
			if !errors.As(err, &pe) {
				t.Fatalf("Insert error = %v, want a *fsguard.PathError", err)
			}
			if pe.Reason != fsguard.ReasonSymlinkEscapesRoot {
				t.Errorf("reason = %q, want %q", pe.Reason, fsguard.ReasonSymlinkEscapesRoot)
			}
			if got := readConfig(t, root); got != "version: 1\n" {
				t.Errorf("config.yml = %q after a refusal, want it untouched", got)
			}
		})
	}
}

func TestRuleWriterRefusesAConfigThatChangedSinceItWasRead(t *testing.T) {
	t.Parallel()

	const read = "version: 1\n"
	tests := []struct {
		name string
		seen func(src string) config.Snapshot
		disk *string
	}{
		{name: "other bytes", seen: func(string) config.Snapshot { return config.SnapshotOf(true, []byte(read)) }, disk: strPtr("version: 1\n# edited\n")},
		{name: "found when the run saw none", seen: func(string) config.Snapshot { return config.Snapshot{} }, disk: strPtr(read)},
		{name: "missing when the run saw one", seen: func(string) config.Snapshot { return config.SnapshotOf(true, []byte(read)) }, disk: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			if tt.disk != nil {
				writeConfig(t, root, *tt.disk)
			}
			seen := tt.seen(read)

			next, err := ruleWriter(root).Insert(seen, localRule())

			if err == nil || !strings.Contains(err.Error(), "changed on disk since this run read it") {
				t.Fatalf("Insert error = %v, want the changed-on-disk refusal", err)
			}
			if next != seen {
				t.Errorf("snapshot after a refusal = %+v, want the one given", next)
			}
			if tt.disk != nil {
				if got := readConfig(t, root); got != *tt.disk {
					t.Errorf("config.yml = %q, want it untouched %q", got, *tt.disk)
				}
			} else if _, err := os.Stat(config.ConfigPath(root)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused write created config.yml: stat error = %v", err)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func TestRuleWriterTakesADeclaredSecretAndLeavesSecretsAlone(t *testing.T) {
	t.Parallel()

	const before = "# zzz\nsecrets:\n  - name: ZZZ_DECLARED\n    description: \"zzz\"\n    masked: true\nversion: 1\n"
	root := testfs.TempDir(t)
	seen := writeConfig(t, root, before)
	rule := config.Include{Match: "m", Strategy: config.StrategyHTTP, TokenSecret: "ZZZ_DECLARED"}

	if _, err := ruleWriter(root).Insert(seen, rule); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	want := before + "includes:\n  - match: \"m\"\n    strategy: \"http\"\n    token_secret: \"ZZZ_DECLARED\"\n"
	if got := readConfig(t, root); got != want {
		t.Errorf("config.yml = %q\nwant         %q", got, want)
	}
}

func TestRuleWriterSnapshotAllowsTheNextWriteAndOnlyThat(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	first := writeConfig(t, root, "version: 1\n")
	one := config.Include{Match: "one", Strategy: config.StrategySkip}
	two := config.Include{Match: "two", Strategy: config.StrategyCached}

	afterOne, err := ruleWriter(root).Insert(first, one)
	if err != nil {
		t.Fatalf("first Insert: %v", err)
	}
	afterTwo, err := ruleWriter(root).Insert(afterOne, two)
	if err != nil {
		t.Fatalf("second Insert with the returned snapshot: %v", err)
	}
	if _, err := ruleWriter(root).Insert(afterOne, one); err == nil {
		t.Errorf("third Insert with a stale snapshot = nil, want a refusal")
	}

	cfg, _, d := config.ParseConfig("config.yml", []byte(readConfig(t, root)))
	if !d.Errors.IsEmpty() {
		t.Fatalf("config.yml does not load: %v", d.Errors)
	}
	var order []string
	for _, inc := range cfg.Includes {
		order = append(order, inc.Match)
	}
	if diff := cmp.Diff([]string{"two", "one"}, order); diff != "" {
		t.Errorf("rule order (-want +got):\n%s", diff)
	}
	if want := config.SnapshotOf(true, []byte(readConfig(t, root))); afterTwo != want {
		t.Errorf("snapshot after two writes = %+v, want the snapshot of the file %+v", afterTwo, want)
	}
}

func TestRuleWriterKeepsTheModeOfTheFile(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not kept on Windows")
	}
	root := testfs.TempDir(t)
	seen := writeConfig(t, root, "version: 1\n")
	if err := os.Chmod(config.ConfigPath(root), 0o640); err != nil {
		t.Fatal(err)
	}

	if _, err := ruleWriter(root).Insert(seen, localRule()); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	info, err := os.Stat(config.ConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("mode = %o, want 640", got)
	}
	entries, err := os.ReadDir(filepath.Dir(config.ConfigPath(root)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf(".glci holds %d entries after a write, want only config.yml", len(entries))
	}
}

func TestRuleWriterAcceptsAPathInsideTheRepository(t *testing.T) {
	t.Parallel()

	for _, p := range []string{"vendor/a.yml", "./vendor/a.yml", "/vendor/a.yml", `vendor\a.yml`} {
		t.Run(p, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, "version: 1\n")
			rule := config.Include{Match: "m", Strategy: config.StrategyLocalFile, Path: p}

			if _, err := ruleWriter(root).Insert(seen, rule); err != nil {
				t.Fatalf("Insert with path %q: %v", p, err)
			}
		})
	}
}

func scratchRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
	}

	return root
}
