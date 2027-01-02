package cli_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
)

// NO_COLOR, TERM and COLORTERM are read from the process environment, so ones inherited from the shell would turn every tree golden to ASCII or paint it;
// CI, CI_* and GITLAB_* of a GitLab job running these tests would switch glci into its inside-CI mode (GITLAB_CI=true);
// GLCI_MASTER_PASSWORD would decide the outcome of every secrets command line the parallel tests run;
// HOME, USERPROFILE and DOCKER_CONFIG point at an empty directory, so ~/.docker/config.json of the machine decides nothing;
// HTTPS_PROXY points env.network at a local listener instead of the internet
func TestMain(m *testing.M) {
	if os.Getenv(childEnv) == "1" {
		os.Exit(cli.Execute())
	}
	// A child of glci agent start without the marker would run the whole suite again
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		os.Exit(97)
	}
	finish := guardNames()
	names := []string{"NO_COLOR", "TERM", "COLORTERM", "GLCI_MASTER_PASSWORD", "CI"}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "CI_") || strings.HasPrefix(name, "GITLAB_") {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if err := os.Unsetenv(name); err != nil {
			fmt.Fprintf(os.Stderr, "unset %s: %v\n", name, err)
			os.Exit(2)
		}
	}
	removeHome, err := isolateHome()
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate the home directory: %v\n", err)
		os.Exit(2)
	}
	stop, err := standInRuntime()
	if err != nil {
		fmt.Fprintf(os.Stderr, "stand in the container runtime: %v\n", err)
		os.Exit(2)
	}
	proxy := httptest.NewServer(http.NotFoundHandler())
	if err := os.Setenv("HTTPS_PROXY", "http://"+proxy.Listener.Addr().String()); err != nil {
		fmt.Fprintf(os.Stderr, "stand in the proxy: %v\n", err)
		os.Exit(2)
	}
	code := finish(m.Run())
	proxy.Close()
	removeHome()
	stop()
	os.Exit(code)
}
