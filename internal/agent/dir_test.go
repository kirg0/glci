package agent_test

import (
	"testing"

	"github.com/kirg0/glci/internal/agent"
)

func TestDir(t *testing.T) {
	t.Parallel()

	const noHome = `no place for the socket of the agent: HOME is "", want an absolute path`
	tests := []struct {
		name string
		goos string
		env  map[string]string
		want string
		err  string
	}{
		{name: "linux runtime dir", goos: "linux", env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/1", "XDG_CACHE_HOME": "/c", "HOME": "/h"}, want: "/run/user/1/glci"},
		{name: "linux cache home", goos: "linux", env: map[string]string{"XDG_CACHE_HOME": "/c", "HOME": "/h"}, want: "/c/glci"},
		{name: "linux home", goos: "linux", env: map[string]string{"HOME": "/h"}, want: "/h/.cache/glci"},
		{name: "linux relative values are skipped", goos: "linux", env: map[string]string{"XDG_RUNTIME_DIR": "run", "XDG_CACHE_HOME": "c", "HOME": "/h"}, want: "/h/.cache/glci"},
		{name: "linux empty values are skipped", goos: "linux", env: map[string]string{"XDG_RUNTIME_DIR": "", "HOME": "/h"}, want: "/h/.cache/glci"},
		{name: "linux no home", goos: "linux", err: noHome},
		{name: "linux relative home", goos: "linux", env: map[string]string{"HOME": "h"}, err: `no place for the socket of the agent: HOME is "h", want an absolute path`},
		{name: "darwin", goos: "darwin", env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/1", "HOME": "/Users/u"}, want: "/Users/u/Library/Caches/glci"},
		{name: "darwin no home", goos: "darwin", env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/1"}, err: noHome},
		{name: "windows", goos: "windows", env: map[string]string{"LocalAppData": `C:\Users\u\AppData\Local`, "HOME": "/h"}, want: `C:\Users\u\AppData\Local\glci`},
		{name: "windows trailing separator", goos: "windows", env: map[string]string{"LocalAppData": `C:\a\`}, want: `C:\a\glci`},
		{name: "windows share", goos: "windows", env: map[string]string{"LocalAppData": `\\s\share\a`}, want: `\\s\share\a\glci`},
		{name: "windows unset", goos: "windows", env: map[string]string{"HOME": "/h"}, err: `no place for the socket of the agent: LocalAppData is "", want an absolute path`},
		{name: "windows relative", goos: "windows", env: map[string]string{"LocalAppData": `C:a`}, err: `no place for the socket of the agent: LocalAppData is "C:a", want an absolute path`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := agent.Dir(tc.goos, func(name string) (string, bool) {
				v, ok := tc.env[name]

				return v, ok
			})
			text := ""
			if err != nil {
				text = err.Error()
			}
			if got != tc.want || text != tc.err {
				t.Errorf("Dir = %q, %q; want %q, %q", got, text, tc.want, tc.err)
			}
		})
	}
}
