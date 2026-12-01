package docker

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestHelperArch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		daemon string
		want   string
		why    string
	}{
		{"amd64", "x86_64", "runner helper image arch: amd64 maps to x86_64"},
		{"x86_64", "x86_64", "runner helper image arch: x86_64 stays"},
		{"aarch64", "arm64", "runner helper image arch: aarch64 maps to arm64"},
		{"arm64", "arm64", "runner helper image arch: arm64 stays"},
		{"armv6l", "arm", "runner helper image arch: armv6l maps to arm"},
		{"armv7l", "arm", "runner helper image arch: armv7l maps to arm"},
		{"s390x", "s390x", "unknown architectures pass through"},
		{"riscv64", "riscv64", "unknown architectures pass through"},
		{"", "", "empty passes through"},
		{"AMD64", "AMD64", "the daemon spelling is matched case-sensitively"},
	}
	for _, tc := range tests {
		t.Run(tc.daemon, func(t *testing.T) {
			t.Parallel()

			if got := helperArch(tc.daemon); got != tc.want {
				t.Errorf("helperArch(%q) = %q, want %q (%s)", tc.daemon, got, tc.want, tc.why)
			}
		})
	}
}

func TestHelperImage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		daemon string
		want   string
		why    string
	}{
		{"amd64", "registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:x86_64-v18.11.4", "runner 18.11.4 helper reference"},
		{"x86_64", "registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:x86_64-v18.11.4", "runner 18.11.4 helper reference"},
		{"aarch64", "registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:arm64-v18.11.4", "runner 18.11.4 helper reference"},
		{"armv7l", "registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:arm-v18.11.4", "runner 18.11.4 helper reference"},
		{"s390x", "registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:s390x-v18.11.4", "unknown architecture as is"},
	}
	for _, tc := range tests {
		t.Run(tc.daemon, func(t *testing.T) {
			t.Parallel()

			got, err := helperImage(tc.daemon)
			if err != nil {
				t.Fatalf("helperImage(%q): %v (%s)", tc.daemon, err, tc.why)
			}
			if got != tc.want {
				t.Errorf("helperImage(%q) = %q, want %q (%s)", tc.daemon, got, tc.want, tc.why)
			}
		})
	}

	t.Run("empty architecture is refused", func(t *testing.T) {
		t.Parallel()

		got, err := helperImage("")
		if err == nil {
			t.Fatalf("helperImage(\"\") = %q, want an error: a reference without arch is not pullable", got)
		}
		if got != "" {
			t.Errorf("helperImage(\"\") = %q with an error, want empty", got)
		}
	})
}

func TestProbePorts(t *testing.T) {
	t.Parallel()

	descending := make([]int, 0, 25)
	for p := 25; p >= 1; p-- {
		descending = append(descending, p)
	}
	firstTwenty := make([]int, 0, 20)
	for p := 1; p <= 20; p++ {
		firstTwenty = append(firstTwenty, p)
	}

	const invalid = "getting exposed ports: invalid health check tcp port: "
	tests := []struct {
		name    string
		env     []string
		tcp     []int
		want    []int
		wantErr string
		why     string
	}{
		{name: "exposed ports only", tcp: []int{80}, want: []int{80}, why: "no env override: the exposed port"},
		{name: "exposed ports are sorted", tcp: []int{8080, 80, 443}, want: []int{80, 443, 8080}, why: "SPEC 14.4: ascending, daemon map order is random"},
		{name: "no ports at all", want: nil, why: "no override and nothing exposed: empty, the waiter reports it"},
		{name: "empty non-nil input", env: []string{}, tcp: []int{}, want: nil, why: "same as no ports"},
		{
			name: "env overrides exposed ports",
			env:  []string{"HEALTHCHECK_TCP_PORT=5432"},
			tcp:  []int{80, 443},
			want: []int{5432},
			why:  "runner: HEALTHCHECK_TCP_PORT is the single probed port",
		},
		{
			name: "env key is case-insensitive",
			env:  []string{"healthcheck_tcp_port=6379"},
			tcp:  []int{80},
			want: []int{6379},
			why:  "runner: key compared with EqualFold",
		},
		{
			name: "mixed-case env key",
			env:  []string{"HealthCheck_Tcp_Port=11211"},
			want: []int{11211},
			why:  "runner: key compared with EqualFold",
		},
		{
			name: "first match wins",
			env:  []string{"PATH=/bin", "HEALTHCHECK_TCP_PORT=1111", "healthcheck_tcp_port=2222"},
			want: []int{1111},
			why:  "runner: first matching entry",
		},
		{
			name:    "first match wins even when invalid",
			env:     []string{"HEALTHCHECK_TCP_PORT=abc", "HEALTHCHECK_TCP_PORT=2222"},
			wantErr: invalid + "abc",
			why:     "the second entry is never consulted",
		},
		{
			name: "unrelated and prefixed keys do not match",
			env:  []string{"HEALTHCHECK_TCP_PORT_X=1", "XHEALTHCHECK_TCP_PORT=2", "HEALTHCHECK=3"},
			tcp:  []int{80},
			want: []int{80},
			why:  "the key is compared whole",
		},
		{
			name: "only the first equals sign splits",
			env:  []string{"ZZZ=HEALTHCHECK_TCP_PORT=1", "HEALTHCHECK_TCP_PORT=9"},
			want: []int{9},
			why:  "the part before the first equals sign is the key",
		},
		{name: "non-numeric", env: []string{"HEALTHCHECK_TCP_PORT=http"}, wantErr: invalid + "http", why: "runner: ParseInt error text"},
		{name: "empty value", env: []string{"HEALTHCHECK_TCP_PORT="}, wantErr: invalid, why: "empty is not a number"},
		{name: "entry without equals sign", env: []string{"HEALTHCHECK_TCP_PORT"}, wantErr: invalid, why: "a bare key has an empty value"},
		{name: "padded value", env: []string{"HEALTHCHECK_TCP_PORT= 80"}, wantErr: invalid + " 80", why: "no trimming"},
		{name: "hex is not base 10", env: []string{"HEALTHCHECK_TCP_PORT=0x50"}, wantErr: invalid + "0x50", why: "runner: ParseInt(v, 10, 32)"},
		{name: "overflows int32", env: []string{"HEALTHCHECK_TCP_PORT=2147483648"}, wantErr: invalid + "2147483648", why: "runner: bit size 32"},
		{name: "int32 maximum", env: []string{"HEALTHCHECK_TCP_PORT=2147483647"}, want: []int{2147483647}, why: "runner: bit size 32 admits it, range is not checked"},
		{name: "invalid env beats exposed ports", env: []string{"HEALTHCHECK_TCP_PORT=x"}, tcp: []int{80}, wantErr: invalid + "x", why: "the override decides before the exposed list"},
		{name: "more than twenty ports", tcp: descending, want: firstTwenty, why: "sorted first, then the first 20 kept"},
		{name: "exactly twenty ports", tcp: descending[5:], want: firstTwenty, why: "the limit is inclusive"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := probePorts(tc.env, tc.tcp)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("probePorts(%q, %v) = %v, want error %q (%s)", tc.env, tc.tcp, got, tc.wantErr, tc.why)
				}
				if err.Error() != tc.wantErr {
					t.Errorf("error = %q, want %q (%s)", err, tc.wantErr, tc.why)
				}
				if got != nil {
					t.Errorf("ports = %v with an error, want none", got)
				}

				return
			}
			if err != nil {
				t.Fatalf("probePorts(%q, %v): %v (%s)", tc.env, tc.tcp, err, tc.why)
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("ports (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestProbePortsDoesNotReorderItsInput(t *testing.T) {
	t.Parallel()

	in := []int{3, 1, 2}
	if _, err := probePorts(nil, in); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]int{3, 1, 2}, in); diff != "" {
		t.Errorf("input was modified (-want +got):\n%s", diff)
	}
}

func TestHealthCheckName(t *testing.T) {
	t.Parallel()

	if got, want := healthCheckName("p1-job-svc-0"), "p1-job-svc-0-wait-for-service"; got != want {
		t.Errorf("healthCheckName = %q, want %q", got, want)
	}
}

func TestHealthCheckEnv(t *testing.T) {
	t.Parallel()

	long := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tests := []struct {
		name  string
		id    string
		ports []int
		want  []string
		why   string
	}{
		{
			name:  "address is the first twelve characters of the id",
			id:    long,
			ports: []int{80},
			want:  []string{"WAIT_FOR_SERVICE_TCP_ADDR=0123456789ab", "WAIT_FOR_SERVICE_80_TCP_PORT=80"},
			why:   "runner: the container id short form",
		},
		{
			name:  "ports keep their order",
			id:    long,
			ports: []int{443, 80, 8080},
			want: []string{
				"WAIT_FOR_SERVICE_TCP_ADDR=0123456789ab",
				"WAIT_FOR_SERVICE_443_TCP_PORT=443",
				"WAIT_FOR_SERVICE_80_TCP_PORT=80",
				"WAIT_FOR_SERVICE_8080_TCP_PORT=8080",
			},
			why: "one variable per port, in the given order",
		},
		{
			name: "no ports leaves only the address",
			id:   long,
			want: []string{"WAIT_FOR_SERVICE_TCP_ADDR=0123456789ab"},
			why:  "nothing to probe",
		},
		{
			name:  "exactly twelve characters",
			id:    "0123456789ab",
			ports: []int{1},
			want:  []string{"WAIT_FOR_SERVICE_TCP_ADDR=0123456789ab", "WAIT_FOR_SERVICE_1_TCP_PORT=1"},
			why:   "boundary of the cut",
		},
		{
			name:  "id shorter than twelve",
			id:    "abc",
			ports: []int{1},
			want:  []string{"WAIT_FOR_SERVICE_TCP_ADDR=abc", "WAIT_FOR_SERVICE_1_TCP_PORT=1"},
			why:   "no slice panic",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, healthCheckEnv(tc.id, tc.ports)); diff != "" {
				t.Errorf("env (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestWaitingForServices(t *testing.T) {
	t.Parallel()

	tests := []struct {
		timeout time.Duration
		want    string
		why     string
	}{
		{30 * time.Second, "Waiting for services to be up and running (timeout 30 seconds)...\n", "runner: the default 30 s line"},
		{3 * time.Second, "Waiting for services to be up and running (timeout 3 seconds)...\n", "the configured timeout is printed"},
		{1500 * time.Millisecond, "Waiting for services to be up and running (timeout 1 seconds)...\n", "whole seconds, truncated"},
		{0, "Waiting for services to be up and running (timeout 0 seconds)...\n", "zero is printed as zero"},
	}
	for _, tc := range tests {
		t.Run(strconv.FormatInt(int64(tc.timeout), 10), func(t *testing.T) {
			t.Parallel()

			if got := waitingForServices(tc.timeout); got != tc.want {
				t.Errorf("waitingForServices(%v) = %q, want %q (%s)", tc.timeout, got, tc.want, tc.why)
			}
		})
	}
}

type rawError string

func (e rawError) Error() string { return string(e) }

func TestServiceWaitDefaults(t *testing.T) {
	t.Parallel()

	if defaultServiceWaitTimeout != 30*time.Second {
		t.Errorf("defaultServiceWaitTimeout = %v, want 30s (SPEC 14.4, runner: 30 seconds)", defaultServiceWaitTimeout)
	}
	if defaultServiceLogPause != 10*time.Second {
		t.Errorf("defaultServiceLogPause = %v, want 10s (runner: logs are read after a 10 s pause)", defaultServiceLogPause)
	}
}

func TestServiceWarning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		service string
		err     error
		hcLogs  string
		svcLogs string
		want    string
		why     string
	}{
		{
			name:    "with health check logs",
			service: "p-job-svc-0",
			err:     errors.New(`service "p-job-svc-0-wait-for-service" timeout`),
			hcLogs:  "waiting for tcp:80\n",
			svcLogs: "booting\n",
			want: "\n*** WARNING: Service p-job-svc-0 probably didn't start properly.\n" +
				"\nHealth check error:\nservice \"p-job-svc-0-wait-for-service\" timeout\n" +
				"\nHealth check container logs:\nwaiting for tcp:80\n\n" +
				"\nService container logs:\nbooting\n\n" +
				"\n*********\n\n",
			why: "runner v18.11.4 warning block, ANSI removed",
		},
		{
			name:    "without health check logs",
			service: "p-job-svc-1",
			err:     errors.New(`service "p-job-svc-1" has no exposed ports`),
			svcLogs: "booting\n",
			want: "\n*** WARNING: Service p-job-svc-1 probably didn't start properly.\n" +
				"\nHealth check error:\nservice \"p-job-svc-1\" has no exposed ports\n" +
				"\nService container logs:\nbooting\n\n" +
				"\n*********\n\n",
			why: "the health check logs section is omitted when empty",
		},
		{
			name:    "empty service logs keep their section",
			service: "s",
			err:     errors.New("boom"),
			want: "\n*** WARNING: Service s probably didn't start properly.\n" +
				"\nHealth check error:\nboom\n" +
				"\nService container logs:\n\n" +
				"\n*********\n\n",
			why: "runner prints the service logs section unconditionally",
		},
		{
			name:    "error text is trimmed",
			service: "s",
			err:     rawError("  boom \n\n"),
			svcLogs: "x",
			want: "\n*** WARNING: Service s probably didn't start properly.\n" +
				"\nHealth check error:\nboom\n" +
				"\nService container logs:\nx\n" +
				"\n*********\n\n",
			why: "runner trims the error text",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := serviceWarning(tc.service, tc.err, tc.hcLogs, tc.svcLogs)
			if got != tc.want {
				t.Errorf("serviceWarning = %q, want %q (%s)", got, tc.want, tc.why)
			}
		})
	}
}
