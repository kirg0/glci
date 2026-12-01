package vars_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/vars"
)

func TestProjectPathFallsBackWhenTheRemoteCarriesACredential(t *testing.T) {
	t.Parallel()

	const token = "zzz-tok"
	withRemote := func(remote string) vars.Predef {
		script := fullClone("title\n", "2026-09-20T10:00:00+02:00", "Ada Author <ada@example.com>")
		script["remote get-url origin"] = remote + "\n"
		res, _ := synth(t, vars.Facts{Git: readGit(t, script)}, vars.MomentRules)

		return predef(t, res, "CI_PROJECT_PATH")
	}
	withoutRemote := func() vars.Predef {
		script := fullClone("title\n", "2026-09-20T10:00:00+02:00", "Ada Author <ada@example.com>")
		delete(script, "remote get-url origin")
		res, _ := synth(t, vars.Facts{Git: readGit(t, script)}, vars.MomentRules)

		return predef(t, res, "CI_PROJECT_PATH")
	}

	if got := withRemote("https://zzz-user:" + token + "@example.invalid/g/p.git"); got.Value != "g/p" {
		t.Fatalf("control: CI_PROJECT_PATH = %q, want g/p: the remote derives a path when it is clean", got.Value)
	}
	fallback := withoutRemote()
	if fallback.Value == "g/p" {
		t.Fatalf("control: fallback = %+v, want a value no remote gave", fallback)
	}

	for _, remote := range []string{
		"https://example.invalid/oauth2:" + token + "@example.invalid/g/p.git",
		"example.invalid:g/p@" + token + ".git",
		"example.invalid:g/p:" + token + ".git",
	} {
		got := withRemote(remote)
		if strings.Contains(got.Value, token) || strings.Contains(got.Reason, token) {
			t.Errorf("remote %q: CI_PROJECT_PATH = %q (reason %q) holds the token", remote, got.Value, got.Reason)
		}
		if got.Value != fallback.Value || got.Defined != fallback.Defined || got.Source != fallback.Source {
			t.Errorf("remote %q: CI_PROJECT_PATH = %+v, want the value, definedness and source of the run without a remote %+v", remote, got, fallback)
		}
		if !strings.HasPrefix(got.Reason, "the URL of origin names no project") {
			t.Errorf("remote %q: reason = %q, want it to open with the fallback text", remote, got.Reason)
		}
	}
}
