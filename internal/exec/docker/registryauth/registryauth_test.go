package registryauth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec/docker/registryauth"
	"github.com/kirg0/glci/internal/testfs"
)

const resolveCasesFile = "../../../../testdata/registryauth/resolve.json"

const notFound = "credentials not found in native keychain"

func TestMain(m *testing.M) {
	if strings.HasPrefix(filepath.Base(os.Args[0]), "docker-credential-") {
		os.Exit(runAsHelper())
	}
	os.Exit(m.Run())
}

func runAsHelper() int {
	in, _ := io.ReadAll(os.Stdin)
	if len(os.Args) < 2 {
		return 2
	}
	switch os.Args[1] {
	case "get":
		if strings.TrimSpace(string(in)) == "absent.example" {
			_, _ = fmt.Fprintln(os.Stdout, notFound)

			return 1
		}
		out, _ := json.Marshal(map[string]string{"Username": strings.TrimSpace(string(in)), "Secret": "s3cret-from-process"})
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", out)

		return 0
	case "list":
		_, _ = fmt.Fprint(os.Stdout, `{"reg.example":"someone"}`)

		return 0
	}
	_, _ = fmt.Fprint(os.Stdout, "boom")
	_, _ = fmt.Fprint(os.Stderr, "stderr-only-text")

	return 1
}

type resolveCase struct {
	Name          string   `json:"name"`
	Why           string   `json:"why"`
	Config        string   `json:"config"`
	Image         string   `json:"image"`
	Found         bool     `json:"found"`
	Username      string   `json:"username"`
	Password      string   `json:"password"`
	IdentityToken string   `json:"identitytoken"`
	ServerAddress string   `json:"serveraddress"`
	Warnings      int      `json:"warnings"`
	WarningHas    string   `json:"warning_has"`
	Secrets       []string `json:"secrets"`
}

func loadResolveCases(t *testing.T) []resolveCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(resolveCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []resolveCase
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("decode %s: %v", resolveCasesFile, err)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", resolveCasesFile)
	}
	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Config == "" || row.Image == "" || row.Why == "":
			t.Fatalf("row %d: name, why, config and image are required", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()

	file := filepath.Join(testfs.TempDir(t), "config.json")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	return file
}

func neverHelper(t *testing.T) registryauth.Helper {
	t.Helper()

	return func(_ context.Context, program, action, stdin string) ([]byte, error) {
		t.Errorf("helper %s %s %q was run, want no helper call", program, action, stdin)

		return nil, errors.New("unexpected helper call")
	}
}

func warningTexts(ws []error) string {
	var b strings.Builder
	for _, w := range ws {
		b.WriteString(w.Error())
		b.WriteByte('\n')
	}

	return b.String()
}

func TestResolveStaticTable(t *testing.T) {
	t.Parallel()

	for _, row := range loadResolveCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			for _, secret := range row.Secrets {
				if !strings.Contains(row.Config, secret) {
					t.Fatalf("marker %q is not in the fixture config; the leak check would prove nothing", secret)
				}
			}
			r := registryauth.Resolver{ConfigPath: writeConfig(t, row.Config), Helper: neverHelper(t)}

			got, warns, err := r.Resolve(context.Background(), row.Image)
			if err != nil {
				t.Fatalf("Resolve(%q) error = %v, want nil (%s)", row.Image, err, row.Why)
			}
			again, warnsAgain, errAgain := r.Resolve(context.Background(), row.Image)
			if errAgain != nil || cmp.Diff(got, again) != "" || warningTexts(warns) != warningTexts(warnsAgain) {
				t.Errorf("second Resolve differs: (%+v, %q, %v) vs (%+v, %q, %v)", got, warningTexts(warns), err, again, warningTexts(warnsAgain), errAgain)
			}

			var want *registryauth.AuthConfig
			if row.Found {
				want = &registryauth.AuthConfig{Username: row.Username, Password: row.Password, IdentityToken: row.IdentityToken, ServerAddress: row.ServerAddress}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Resolve(%q) mismatch (-want +got), %s:\n%s", row.Image, row.Why, diff)
			}
			if len(warns) != row.Warnings {
				t.Fatalf("Resolve(%q) gave %d warnings %q, want %d (%s)", row.Image, len(warns), warningTexts(warns), row.Warnings, row.Why)
			}
			text := warningTexts(warns)
			if !strings.Contains(text, row.WarningHas) {
				t.Errorf("warnings %q lack %q (%s)", text, row.WarningHas, row.Why)
			}
			for _, secret := range row.Secrets {
				if strings.Contains(text, secret) {
					t.Errorf("warnings %q leak %q", text, secret)
				}
			}
		})
	}
}

type helperCall struct {
	Program string
	Action  string
	Stdin   string
}

type helperReply struct {
	out string
	err error
}

type fakeHelper struct {
	t       *testing.T
	replies map[helperCall]helperReply
	mu      sync.Mutex
	calls   []helperCall
}

func newFakeHelper(t *testing.T, replies map[helperCall]helperReply) *fakeHelper {
	t.Helper()

	return &fakeHelper{t: t, replies: replies}
}

func (f *fakeHelper) run(_ context.Context, program, action, stdin string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	call := helperCall{program, action, stdin}
	f.calls = append(f.calls, call)
	reply, ok := f.replies[call]
	if !ok {
		f.t.Fatalf("unexpected helper question %+v", call)
	}

	return []byte(reply.out), reply.err
}

func getReply(user, secret string) string {
	out, _ := json.Marshal(map[string]string{"ServerURL": "ignored", "Username": user, "Secret": secret})

	return string(out)
}

var errExit = errors.New("exit status 1")

func TestResolveHelpers(t *testing.T) {
	t.Parallel()

	const staticBob = `"reg.example":{"auth":"Ym9iOnB3LWJvYg=="}`
	tests := []struct {
		name      string
		config    string
		replies   map[helperCall]helperReply
		image     string
		want      *registryauth.AuthConfig
		calls     []helperCall
		warnings  int
		warnHas   string
		noLeaking []string
		why       string
	}{
		{
			name:   "store listed then asked per registry",
			config: `{"credsStore":"desktop"}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-desktop", "list", "unused"}:                     {out: `{"https://index.docker.io/v1/":"alice"}`},
				{"docker-credential-desktop", "get", "https://index.docker.io/v1/"}: {out: getReply("alice", "pw-alice")},
			},
			image: "alpine",
			want:  &registryauth.AuthConfig{Username: "alice", Password: "pw-alice", ServerAddress: "https://index.docker.io/v1/"},
			calls: []helperCall{
				{"docker-credential-desktop", "list", "unused"},
				{"docker-credential-desktop", "get", "https://index.docker.io/v1/"},
			},
			why: "credsStore means list, then get for every listed registry",
		},
		{
			name:   "credHelpers asks only its helper",
			config: `{"credHelpers":{"reg.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "reg.example"}: {out: getReply("AWS", "pw-aws")},
			},
			image: "reg.example/team/app:1",
			want:  &registryauth.AuthConfig{Username: "AWS", Password: "pw-aws", ServerAddress: "reg.example"},
			calls: []helperCall{{"docker-credential-ecr", "get", "reg.example"}},
			why:   "no list call for a per-registry helper",
		},
		{
			name:   "token user becomes an identity token",
			config: `{"credHelpers":{"reg.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "reg.example"}: {out: getReply("<token>", "tok-from-helper")},
			},
			image: "reg.example/x",
			want:  &registryauth.AuthConfig{IdentityToken: "tok-from-helper", ServerAddress: "reg.example"},
			calls: []helperCall{{"docker-credential-ecr", "get", "reg.example"}},
			why:   "Username <token> moves Secret to IdentityToken",
		},
		{
			name:   "not found is a silent empty entry",
			config: `{"credHelpers":{"reg.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "reg.example"}: {out: notFound + "\n", err: errExit},
			},
			image: "reg.example/x",
			calls: []helperCall{{"docker-credential-ecr", "get", "reg.example"}},
			why:   "non-zero exit plus the not-found phrase on stdout is not an error",
		},
		{
			name:   "not found erases the static entry with the same key",
			config: `{"auths":{` + staticBob + `},"credHelpers":{"reg.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "reg.example"}: {out: notFound, err: errExit},
			},
			image: "reg.example/x",
			calls: []helperCall{{"docker-credential-ecr", "get", "reg.example"}},
			why:   "gitlab-runner auth.go: the empty helper entry overwrites auths[k]",
		},
		{
			name:   "static entry stays when the helper covers another registry",
			config: `{"auths":{` + staticBob + `},"credHelpers":{"other.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "other.example"}: {out: notFound, err: errExit},
			},
			image: "reg.example/x",
			want:  &registryauth.AuthConfig{Username: "bob", Password: "pw-bob", ServerAddress: "reg.example"},
			calls: []helperCall{{"docker-credential-ecr", "get", "other.example"}},
			why:   "control for the erasing case: different key, no erasing",
		},
		{
			name:   "store wins over a static entry",
			config: `{"auths":{` + staticBob + `},"credsStore":"desktop"}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-desktop", "list", "unused"}:     {out: `{"reg.example":"alice"}`},
				{"docker-credential-desktop", "get", "reg.example"}: {out: getReply("alice", "pw-alice")},
			},
			image: "reg.example/x",
			want:  &registryauth.AuthConfig{Username: "alice", Password: "pw-alice", ServerAddress: "reg.example"},
			calls: []helperCall{
				{"docker-credential-desktop", "list", "unused"},
				{"docker-credential-desktop", "get", "reg.example"},
			},
			why: "auths, overlaid by the store",
		},
		{
			name:   "credHelpers wins over the store",
			config: `{"credsStore":"desktop","credHelpers":{"reg.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-desktop", "list", "unused"}:     {out: `{"reg.example":"alice"}`},
				{"docker-credential-desktop", "get", "reg.example"}: {out: getReply("alice", "pw-alice")},
				{"docker-credential-ecr", "get", "reg.example"}:     {out: getReply("AWS", "pw-aws")},
			},
			image: "reg.example/x",
			want:  &registryauth.AuthConfig{Username: "AWS", Password: "pw-aws", ServerAddress: "reg.example"},
			calls: []helperCall{
				{"docker-credential-desktop", "list", "unused"},
				{"docker-credential-desktop", "get", "reg.example"},
				{"docker-credential-ecr", "get", "reg.example"},
			},
			why: "store overlaid by credHelpers",
		},
		{
			name:   "helper failure disables the whole config",
			config: `{"auths":{` + staticBob + `},"credHelpers":{"other.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "other.example"}: {out: "Secret=pw-leak", err: errExit},
			},
			image:     "reg.example/x",
			calls:     []helperCall{{"docker-credential-ecr", "get", "other.example"}},
			warnings:  1,
			warnHas:   "docker-credential-ecr get other.example",
			noLeaking: []string{"pw-leak", "pw-bob", "Ym9iOnB3LWJvYg=="},
			why:       "a failing helper drops the static entry of an unrelated registry too",
		},
		{
			name:   "list failure disables the whole config",
			config: `{"credsStore":"desktop"}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-desktop", "list", "unused"}: {out: "", err: errExit},
			},
			image:    "reg.example/x",
			calls:    []helperCall{{"docker-credential-desktop", "list", "unused"}},
			warnings: 1,
			warnHas:  "docker-credential-desktop list",
			why:      "list is fatal for the file",
		},
		{
			name:   "list with broken JSON disables the whole config",
			config: `{"credsStore":"desktop"}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-desktop", "list", "unused"}: {out: `{"reg.example":`},
			},
			image:    "reg.example/x",
			calls:    []helperCall{{"docker-credential-desktop", "list", "unused"}},
			warnings: 1,
			warnHas:  "truncated JSON",
			why:      "list reply must be a JSON object",
		},
		{
			name:   "get with broken JSON does not echo the reply",
			config: `{"credHelpers":{"reg.example":"ecr"}}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-ecr", "get", "reg.example"}: {out: `{"Username":"alice","Secret":"pw-leak",}`},
			},
			image:     "reg.example/x",
			calls:     []helperCall{{"docker-credential-ecr", "get", "reg.example"}},
			warnings:  1,
			warnHas:   "invalid JSON at offset",
			noLeaking: []string{"pw-leak", "alice"},
			why:       "decoder errors never carry the reply body",
		},
		{
			name:   "store get failure disables the whole config",
			config: `{"credsStore":"desktop"}`,
			replies: map[helperCall]helperReply{
				{"docker-credential-desktop", "list", "unused"}:     {out: `{"reg.example":"alice"}`},
				{"docker-credential-desktop", "get", "reg.example"}: {out: "pw-leak", err: errExit},
			},
			image:     "reg.example/x",
			calls:     []helperCall{{"docker-credential-desktop", "list", "unused"}, {"docker-credential-desktop", "get", "reg.example"}},
			warnings:  1,
			warnHas:   "docker-credential-desktop get reg.example",
			noLeaking: []string{"pw-leak"},
			why:       "get after list is fatal for the file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeHelper(t, tt.replies)
			r := registryauth.Resolver{ConfigPath: writeConfig(t, tt.config), Helper: fake.run}

			got, warns, err := r.Resolve(context.Background(), tt.image)
			if err != nil {
				t.Fatalf("Resolve error = %v, want nil (%s)", err, tt.why)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Resolve mismatch (-want +got), %s:\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(tt.calls, fake.calls); diff != "" {
				t.Errorf("helper calls mismatch (-want +got), %s:\n%s", tt.why, diff)
			}
			if len(warns) != tt.warnings {
				t.Fatalf("got %d warnings %q, want %d (%s)", len(warns), warningTexts(warns), tt.warnings, tt.why)
			}
			text := warningTexts(warns)
			if !strings.Contains(text, tt.warnHas) {
				t.Errorf("warnings %q lack %q", text, tt.warnHas)
			}
			for _, secret := range tt.noLeaking {
				if strings.Contains(text, secret) {
					t.Errorf("warnings %q leak %q", text, secret)
				}
			}
		})
	}
}

func TestResolveHelperNameTraversal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		why    string
	}{
		{"credsStore parent", `{"credsStore":"../evil"}`, "a store name climbs out of PATH lookup"},
		{"credsStore slash", `{"credsStore":"a/b"}`, "a store name with a separator is a path"},
		{"credsStore backslash", `{"credsStore":"a\\b"}`, "a Windows separator is a path"},
		{"credsStore dotdot", `{"credsStore":".."}`, "a bare .. is a path"},
		{"credHelpers parent", `{"credHelpers":{"reg.example":"../evil"}}`, "a helper name climbs out of PATH lookup"},
		{"credHelpers slash", `{"credHelpers":{"reg.example":"a/b"}}`, "a helper name with a separator is a path"},
		{"credHelpers backslash", `{"credHelpers":{"reg.example":"a\\b"}}`, "a Windows separator is a path"},
		{"credHelpers dotdot", `{"credHelpers":{"reg.example":".."}}`, "a bare .. is a path"},
		{"credHelpers empty", `{"credHelpers":{"reg.example":""}}`, "an empty helper name"},
		{"credHelpers drive", `{"credHelpers":{"reg.example":"C:\\evil"}}`, "a drive-letter path"},
		{"bad name after a good one", `{"credHelpers":{"a.example":"ecr","b.example":"../evil"}}`, "no helper runs before every name is checked"},
		{"bad store with a good helper", `{"credsStore":"../evil","credHelpers":{"a.example":"ecr"}}`, "no helper runs before every name is checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := registryauth.Resolver{ConfigPath: writeConfig(t, tt.config), Helper: neverHelper(t)}

			got, warns, err := r.Resolve(context.Background(), "reg.example/x")
			if !errors.Is(err, registryauth.ErrPathTraversal) {
				t.Errorf("Resolve error = %v, want ErrPathTraversal (%s)", err, tt.why)
			}
			if got != nil || len(warns) != 0 {
				t.Errorf("Resolve = (%+v, %q), want no credentials and no warnings on a fatal error", got, warningTexts(warns))
			}
		})
	}
}

func TestResolveAcceptsPlainHelperNames(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"osxkeychain", "desktop.exe", "ecr-login", "pass"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeHelper(t, map[helperCall]helperReply{
				{"docker-credential-" + name, "get", "reg.example"}: {out: getReply("alice", "pw-alice")},
			})
			cfg := fmt.Sprintf(`{"credHelpers":{"reg.example":%q}}`, name)
			r := registryauth.Resolver{ConfigPath: writeConfig(t, cfg), Helper: fake.run}

			got, warns, err := r.Resolve(context.Background(), "reg.example/x")
			if err != nil || len(warns) != 0 {
				t.Fatalf("Resolve = (%+v, %q, %v), want success", got, warningTexts(warns), err)
			}
			if want := (&registryauth.AuthConfig{Username: "alice", Password: "pw-alice", ServerAddress: "reg.example"}); cmp.Diff(want, got) != "" {
				t.Errorf("Resolve = %+v, want %+v", got, want)
			}
		})
	}
}

func TestResolveConfigFileStates(t *testing.T) {
	t.Parallel()

	t.Run("missing file", func(t *testing.T) {
		t.Parallel()

		r := registryauth.Resolver{ConfigPath: filepath.Join(testfs.TempDir(t), "config.json"), Helper: neverHelper(t)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if got != nil || len(warns) != 0 || err != nil {
			t.Errorf("Resolve = (%+v, %q, %v), want nothing", got, warningTexts(warns), err)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		t.Parallel()

		r := registryauth.Resolver{ConfigPath: filepath.Join(testfs.TempDir(t), "no-such-dir", "config.json"), Helper: neverHelper(t)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if got != nil || len(warns) != 0 || err != nil {
			t.Errorf("Resolve = (%+v, %q, %v), want nothing", got, warningTexts(warns), err)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		t.Parallel()

		r := registryauth.Resolver{ConfigPath: writeConfig(t, ""), Helper: neverHelper(t)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if got != nil || len(warns) != 0 || err != nil {
			t.Errorf("Resolve = (%+v, %q, %v), want nothing", got, warningTexts(warns), err)
		}
	})
	t.Run("directory in place of the file", func(t *testing.T) {
		t.Parallel()

		r := registryauth.Resolver{ConfigPath: testfs.TempDir(t), Helper: neverHelper(t)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if got != nil || err != nil || len(warns) != 1 {
			t.Errorf("Resolve = (%+v, %q, %v), want one warning and no error", got, warningTexts(warns), err)
		}
	})
	t.Run("dangling symlink", func(t *testing.T) {
		t.Parallel()

		dir := testfs.TempDir(t)
		file := filepath.Join(dir, "config.json")
		if err := os.Symlink(filepath.Join(dir, "no-such-target.json"), file); err != nil {
			t.Skipf("cannot create a symlink (Developer Mode off on Windows?): %v", err)
		}
		r := registryauth.Resolver{ConfigPath: file, Helper: neverHelper(t)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if got != nil || len(warns) != 0 || err != nil {
			t.Errorf("Resolve = (%+v, %q, %v), want nothing, as for a missing file", got, warningTexts(warns), err)
		}
	})
	t.Run("symlink to a config outside the directory", func(t *testing.T) {
		t.Parallel()

		base := testfs.TempDir(t)
		target := filepath.Join(base, "dotfiles", "config.json")
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(`{"auths":{"reg.example":{"auth":"Ym9iOnB3LWJvYg=="}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(base, "home", ".docker")
		if err := os.MkdirAll(linkDir, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(linkDir, "config.json")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("cannot create a symlink (Developer Mode off on Windows?): %v", err)
		}
		r := registryauth.Resolver{ConfigPath: link, Helper: neverHelper(t)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if err != nil || len(warns) != 0 {
			t.Fatalf("Resolve = (%+v, %q, %v), want the linked file read", got, warningTexts(warns), err)
		}
		want := &registryauth.AuthConfig{Username: "bob", Password: "pw-bob", ServerAddress: "reg.example"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Resolve mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestEncode(t *testing.T) {
	t.Parallel()

	t.Run("nil gives empty", func(t *testing.T) {
		t.Parallel()

		got, err := registryauth.Encode(nil)
		if got != "" || err != nil {
			t.Errorf("Encode(nil) = (%q, %v), want empty and no error", got, err)
		}
	})
	t.Run("url alphabet over moby JSON with a newline", func(t *testing.T) {
		t.Parallel()

		in := &registryauth.AuthConfig{Username: "u", Password: "????????????", ServerAddress: "reg.example", IdentityToken: "tok"}
		const wantJSON = `{"username":"u","password":"????????????","serveraddress":"reg.example","identitytoken":"tok"}` + "\n"
		if std := base64.StdEncoding.EncodeToString([]byte(wantJSON)); !strings.ContainsAny(std, "+/") {
			t.Fatalf("fixture %q encodes without + or /, so it cannot tell URL from standard base64", wantJSON)
		}

		got, err := registryauth.Encode(in)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		raw, err := base64.URLEncoding.DecodeString(got)
		if err != nil {
			t.Fatalf("Encode gave %q, not base64url: %v", got, err)
		}
		if string(raw) != wantJSON {
			t.Errorf("decoded Encode = %q, want %q", raw, wantJSON)
		}
	})
	t.Run("empty fields are omitted", func(t *testing.T) {
		t.Parallel()

		got, err := registryauth.Encode(&registryauth.AuthConfig{IdentityToken: "tok"})
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		raw, err := base64.URLEncoding.DecodeString(got)
		if err != nil {
			t.Fatalf("not base64url: %v", err)
		}
		if want := `{"identitytoken":"tok"}` + "\n"; string(raw) != want {
			t.Errorf("decoded Encode = %q, want %q", raw, want)
		}
	})
}

func copyTestBinary(t *testing.T, dir, name string) string {
	t.Helper()

	self, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatalf("open the test binary: %v", err)
	}
	defer func() { _ = self.Close() }()

	file := filepath.Join(dir, "docker-credential-"+name)
	if filepath.Ext(os.Args[0]) == ".exe" {
		file += ".exe"
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatalf("create the helper binary: %v", err)
	}
	if _, err := io.Copy(out, self); err != nil {
		t.Fatalf("copy the test binary: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close the helper binary: %v", err)
	}

	return file
}

func TestRunHelperRealProcess(t *testing.T) {
	t.Parallel()

	program := copyTestBinary(t, testfs.TempDir(t), "fake")

	t.Run("stdin reaches the process and stdout returns", func(t *testing.T) {
		t.Parallel()

		out, err := registryauth.RunHelper(context.Background(), program, "get", "reg.example")
		if err != nil {
			t.Fatalf("RunHelper get: %v", err)
		}
		var got struct{ Username, Secret string }
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("stdout %q is not JSON: %v", out, err)
		}
		if got.Username != "reg.example" {
			t.Errorf("helper saw stdin %q, want %q", got.Username, "reg.example")
		}
	})
	t.Run("failure returns stdout and an error but not stderr", func(t *testing.T) {
		t.Parallel()

		out, err := registryauth.RunHelper(context.Background(), program, "erase", "reg.example")
		if err == nil {
			t.Fatal("RunHelper erase error = nil, want a non-zero exit")
		}
		if string(out) != "boom" {
			t.Errorf("stdout = %q, want %q", out, "boom")
		}
		if strings.Contains(err.Error(), "stderr-only-text") || strings.Contains(string(out), "stderr-only-text") {
			t.Errorf("stderr text leaked into (%q, %v)", out, err)
		}
	})
	t.Run("missing program fails", func(t *testing.T) {
		t.Parallel()

		if _, err := registryauth.RunHelper(context.Background(), filepath.Join(testfs.TempDir(t), "docker-credential-none"), "get", "x"); err == nil {
			t.Error("RunHelper of a missing program error = nil")
		}
	})
}

func TestResolveWithDefaultHelperFindsProgramInPath(t *testing.T) {
	dir := testfs.TempDir(t)
	copyTestBinary(t, dir, "fake")
	t.Setenv("PATH", dir)

	t.Run("credential found", func(t *testing.T) {
		r := registryauth.Resolver{ConfigPath: writeConfig(t, `{"credHelpers":{"reg.example":"fake"}}`)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if err != nil || len(warns) != 0 {
			t.Fatalf("Resolve = (%+v, %q, %v), want success", got, warningTexts(warns), err)
		}
		want := &registryauth.AuthConfig{Username: "reg.example", Password: "s3cret-from-process", ServerAddress: "reg.example"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Resolve mismatch (-want +got):\n%s", diff)
		}
	})
	t.Run("not found through the process", func(t *testing.T) {
		r := registryauth.Resolver{ConfigPath: writeConfig(t, `{"credHelpers":{"absent.example":"fake"}}`)}

		got, warns, err := r.Resolve(context.Background(), "absent.example/x")
		if got != nil || err != nil || len(warns) != 0 {
			t.Errorf("Resolve = (%+v, %q, %v), want nothing and no warning", got, warningTexts(warns), err)
		}
	})
	t.Run("store listed through the process", func(t *testing.T) {
		r := registryauth.Resolver{ConfigPath: writeConfig(t, `{"credsStore":"fake"}`)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if err != nil || len(warns) != 0 {
			t.Fatalf("Resolve = (%+v, %q, %v), want success", got, warningTexts(warns), err)
		}
		if got == nil || got.Password != "s3cret-from-process" {
			t.Errorf("Resolve = %+v, want the store entry", got)
		}
	})
	t.Run("program absent from PATH warns", func(t *testing.T) {
		r := registryauth.Resolver{ConfigPath: writeConfig(t, `{"credHelpers":{"reg.example":"not-installed"}}`)}

		got, warns, err := r.Resolve(context.Background(), "reg.example/x")
		if got != nil || err != nil || len(warns) != 1 {
			t.Errorf("Resolve = (%+v, %q, %v), want one warning and no error", got, warningTexts(warns), err)
		}
	})
}
