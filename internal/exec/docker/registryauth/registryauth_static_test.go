package registryauth_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec/docker/registryauth"
	"github.com/kiril/glci/internal/testfs"
)

const staticCasesFile = "../../../../testdata/registryauth/static.json"

type staticCase struct {
	Name          string   `json:"name"`
	Why           string   `json:"why"`
	Config        string   `json:"config"`
	Image         string   `json:"image"`
	Helper        string   `json:"helper"`
	Found         bool     `json:"found"`
	Username      string   `json:"username"`
	Password      string   `json:"password"`
	IdentityToken string   `json:"identitytoken"`
	RegistryToken string   `json:"registrytoken"`
	ServerAddress string   `json:"serveraddress"`
	Warnings      int      `json:"warnings"`
	WarningHas    string   `json:"warning_has"`
	Secrets       []string `json:"secrets"`
}

func loadStaticCases(t *testing.T) []staticCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(staticCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []staticCase
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("decode %s: %v", staticCasesFile, err)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", staticCasesFile)
	}
	seen := map[string]bool{}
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

func TestResolveStaticNeverRunsAHelper(t *testing.T) {
	t.Parallel()

	rows := loadStaticCases(t)
	helpers := 0
	for _, row := range rows {
		if row.Helper != "" {
			helpers++
		}
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			for _, secret := range row.Secrets {
				if !strings.Contains(row.Config, secret) {
					t.Fatalf("marker %q is not in the fixture config; the leak check would prove nothing", secret)
				}
			}
			r := registryauth.Resolver{ConfigPath: writeConfig(t, row.Config), Helper: neverHelper(t)}

			auth, helper, warns, err := r.ResolveStatic(row.Image)
			if err != nil {
				t.Fatalf("ResolveStatic(%q) error = %v, want nil (%s)", row.Image, err, row.Why)
			}
			again, helperAgain, warnsAgain, errAgain := r.ResolveStatic(row.Image)
			if errAgain != nil || helperAgain != helper || cmp.Diff(auth, again) != "" || warningTexts(warns) != warningTexts(warnsAgain) {
				t.Errorf("second ResolveStatic differs: (%+v, %q, %q) vs (%+v, %q, %q)", auth, helper, warningTexts(warns), again, helperAgain, warningTexts(warnsAgain))
			}

			var want *registryauth.AuthConfig
			if row.Found {
				want = &registryauth.AuthConfig{
					Username: row.Username, Password: row.Password, IdentityToken: row.IdentityToken,
					RegistryToken: row.RegistryToken, ServerAddress: row.ServerAddress,
				}
			}
			if diff := cmp.Diff(want, auth); diff != "" {
				t.Errorf("ResolveStatic(%q) credentials (-want +got), %s:\n%s", row.Image, row.Why, diff)
			}
			if helper != row.Helper {
				t.Errorf("ResolveStatic(%q) helper = %q, want %q (%s)", row.Image, helper, row.Helper, row.Why)
			}
			if len(warns) != row.Warnings {
				t.Fatalf("ResolveStatic(%q) gave %d warnings %q, want %d (%s)", row.Image, len(warns), warningTexts(warns), row.Warnings, row.Why)
			}
			text := warningTexts(warns)
			if !strings.Contains(text, row.WarningHas) {
				t.Errorf("warnings %q lack %q (%s)", text, row.WarningHas, row.Why)
			}
			for _, secret := range row.Secrets {
				if strings.Contains(text, secret) || strings.Contains(helper, secret) {
					t.Errorf("warnings %q or helper %q leak %q", text, helper, secret)
				}
			}
		})
	}
	if helpers == 0 {
		t.Error("no row names a helper, so the no-run guard proves nothing")
	}
}

func TestResolveStaticMissingConfig(t *testing.T) {
	t.Parallel()

	r := registryauth.Resolver{ConfigPath: filepath.Join(testfs.TempDir(t), "absent", "config.json"), Helper: neverHelper(t)}

	auth, helper, warns, err := r.ResolveStatic("reg.example/img:1")
	if auth != nil || helper != "" || len(warns) != 0 || err != nil {
		t.Errorf("ResolveStatic without a config = (%+v, %q, %q, %v), want nothing", auth, helper, warningTexts(warns), err)
	}
}

func TestResolveStaticHelperNameTraversal(t *testing.T) {
	t.Parallel()

	for name, config := range map[string]string{
		"credsStore":  `{"credsStore":"../evil"}`,
		"credHelpers": `{"credHelpers":{"reg.example":"a/b"}}`,
		"drive":       `{"credHelpers":{"reg.example":"C:\u005cevil"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := registryauth.Resolver{ConfigPath: writeConfig(t, config), Helper: neverHelper(t)}

			auth, helper, warns, err := r.ResolveStatic("reg.example/img:1")
			if !errors.Is(err, registryauth.ErrPathTraversal) {
				t.Errorf("error = %v, want ErrPathTraversal", err)
			}
			if auth != nil || helper != "" || len(warns) != 0 {
				t.Errorf("got (%+v, %q, %q), want nothing next to a fatal error", auth, helper, warningTexts(warns))
			}
		})
	}
}
