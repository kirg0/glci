package pathmap

import (
	"runtime"
	"testing"
)

func TestForOS(t *testing.T) {
	t.Parallel()

	const notAbs = "is not an absolute host path"

	tests := []struct {
		name    string
		goos    string
		in      string
		want    string
		wantErr string
		why     string
	}{
		{name: "windows backslash drive", goos: "windows", in: `C:\a\b`, want: `C:\a\b`, why: "plain absolute path is kept"},
		{name: "windows forward slash drive", goos: "windows", in: `C:/a/b`, want: `C:\a\b`, why: "separators become backslashes"},
		{name: "windows messy path", goos: "windows", in: `C:/a//b/./c/../d`, want: `C:\a\b\d`, why: "filepath.Clean semantics"},
		{name: "windows dotdot above root", goos: "windows", in: `C:\..\x`, want: `C:\x`, why: "dotdot stays at root"},
		{name: "windows root with slash", goos: "windows", in: `C:/`, want: `C:\`, why: "root keeps trailing separator"},
		{name: "windows root with backslash", goos: "windows", in: `C:\`, want: `C:\`, why: "root keeps trailing separator"},
		{name: "windows lowercase drive", goos: "windows", in: `c:\x`, want: `c:\x`, why: "drive letter case is preserved"},
		{name: "windows extended prefix", goos: "windows", in: `\\?\C:\a`, want: `C:\a`, why: "extended-length prefix is stripped"},
		{name: "windows extended prefix lowercase drive", goos: "windows", in: `\\?\d:\a\..\b`, want: `d:\b`, why: "prefix stripped, then cleaned"},
		{name: "windows empty", goos: "windows", in: ``, wantErr: `bind source "" is not an absolute host path`, why: "empty source is rejected; text not fixed by the brief"},
		{name: "windows extended UNC", goos: "windows", in: `\\?\UNC\srv\share`, wantErr: `bind source "\\\\?\\UNC\\srv\\share": UNC paths are not supported`, why: "extended UNC is still UNC"},
		{name: "windows UNC backslash", goos: "windows", in: `\\host\share\dir`, wantErr: `bind source "\\\\host\\share\\dir": UNC paths are not supported`, why: "UNC share"},
		{name: "windows UNC forward slash", goos: "windows", in: `//host/share/dir`, wantErr: `bind source "//host/share/dir": UNC paths are not supported`, why: "UNC share with forward slashes"},
		{name: "windows device pipe", goos: "windows", in: `\\.\pipe\docker_engine`, wantErr: `bind source "\\\\.\\pipe\\docker_engine": UNC paths are not supported`, why: "device namespace"},
		{name: "windows wsl dollar", goos: "windows", in: `\\wsl$\Ubuntu\home\u`, wantErr: `bind source "\\\\wsl$\\Ubuntu\\home\\u": UNC paths are not supported`, why: "WSL share"},
		{name: "windows wsl localhost", goos: "windows", in: `\\wsl.localhost\Ubuntu\home\u`, wantErr: `bind source "\\\\wsl.localhost\\Ubuntu\\home\\u": UNC paths are not supported`, why: "WSL share"},
		{name: "windows relative", goos: "windows", in: `rel\dir`, wantErr: `bind source "rel\\dir" ` + notAbs, why: "no drive, no root"},
		{name: "windows drive relative", goos: "windows", in: `C:rel`, wantErr: `bind source "C:rel" ` + notAbs, why: "drive without separator"},
		{name: "windows rooted without drive", goos: "windows", in: `\abs-no-drive`, wantErr: `bind source "\\abs-no-drive" ` + notAbs, why: "root of the current drive"},
		{name: "windows msys style", goos: "windows", in: `/c/Users`, wantErr: `bind source "/c/Users" ` + notAbs, why: "no translation to msys form"},
		{name: "linux absolute", goos: "linux", in: `/a//b/../c`, want: `/a/c`, why: "path.Clean semantics"},
		{name: "linux root", goos: "linux", in: `/`, want: `/`, why: "root stays"},
		{name: "darwin absolute", goos: "darwin", in: `/Users/u/./p/`, want: `/Users/u/p`, why: "path.Clean semantics"},
		{name: "linux relative", goos: "linux", in: `rel/dir`, wantErr: `bind source "rel/dir" ` + notAbs, why: "relative"},
		{name: "linux empty", goos: "linux", in: ``, wantErr: `bind source "" ` + notAbs, why: "empty is not absolute"},
		{name: "linux windows drive", goos: "linux", in: `C:\x`, wantErr: `bind source "C:\\x" ` + notAbs, why: "drive paths mean nothing off Windows"},
		{name: "darwin windows drive", goos: "darwin", in: `C:/x`, wantErr: `bind source "C:/x" ` + notAbs, why: "drive paths mean nothing off Windows"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := ForOS(tt.goos, tt.in)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("ForOS(%q, %q) = %q, want error %q (%s)", tt.goos, tt.in, got, tt.wantErr, tt.why)
				}
				if err.Error() != tt.wantErr {
					t.Errorf("ForOS(%q, %q) error = %q, want %q (%s)", tt.goos, tt.in, err.Error(), tt.wantErr, tt.why)
				}
				return
			}
			if err != nil {
				t.Fatalf("ForOS(%q, %q): %v (%s)", tt.goos, tt.in, err, tt.why)
			}
			if got != tt.want {
				t.Errorf("ForOS(%q, %q) = %q, want %q (%s)", tt.goos, tt.in, got, tt.want, tt.why)
			}
		})
	}
}

func TestBindSourceUsesBuildOS(t *testing.T) {
	t.Parallel()

	for _, in := range []string{`/a//b/../c`, `C:/a//b`, `rel/dir`, ``, `\\host\share`} {
		want, wantErr := ForOS(runtime.GOOS, in)
		got, err := BindSource(in)
		if got != want {
			t.Errorf("BindSource(%q) = %q, want %q", in, got, want)
		}
		if (err == nil) != (wantErr == nil) || (err != nil && err.Error() != wantErr.Error()) {
			t.Errorf("BindSource(%q) error = %v, want %v", in, err, wantErr)
		}
	}
}
