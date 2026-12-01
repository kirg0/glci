package docker

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	runnerVersion      = "v18.11.4"
	helperRepository   = "registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper"
	healthCheckPortEnv = "HEALTHCHECK_TCP_PORT"
	maxProbePorts      = 20

	defaultServiceWaitTimeout = 30 * time.Second
	defaultServiceLogPause    = 10 * time.Second
)

func helperArch(daemon string) string {
	switch daemon {
	case "amd64", "x86_64":
		return "x86_64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv6l", "armv7l":
		return "arm"
	}

	return daemon
}

func helperImage(daemonArch string) (string, error) {
	arch := helperArch(daemonArch)
	if arch == "" {
		return "", fmt.Errorf("the docker daemon reports no architecture to pick the %s image for", helperRepository)
	}

	return helperRepository + ":" + arch + "-" + runnerVersion, nil
}

func probePorts(env []string, tcp []int) ([]int, error) {
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		if !strings.EqualFold(name, healthCheckPortEnv) {
			continue
		}
		port, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("getting exposed ports: invalid health check tcp port: %s", value)
		}

		return []int{int(port)}, nil
	}
	ports := slices.Sorted(slices.Values(tcp))

	return ports[:min(len(ports), maxProbePorts)], nil
}

func healthCheckName(service string) string {
	return service + "-wait-for-service"
}

func healthCheckEnv(serviceID string, ports []int) []string {
	env := []string{"WAIT_FOR_SERVICE_TCP_ADDR=" + serviceID[:min(12, len(serviceID))]}
	for _, p := range ports {
		env = append(env, fmt.Sprintf("WAIT_FOR_SERVICE_%d_TCP_PORT=%d", p, p))
	}

	return env
}

func waitingForServices(timeout time.Duration) string {
	return fmt.Sprintf("Waiting for services to be up and running (timeout %d seconds)...\n", int(timeout/time.Second))
}

func serviceWarning(service string, probeErr error, healthCheckLogs, serviceLogs string) string {
	var b strings.Builder
	b.WriteString("\n*** WARNING: Service " + service + " probably didn't start properly.\n")
	b.WriteString("\nHealth check error:\n" + strings.TrimSpace(probeErr.Error()) + "\n")
	if healthCheckLogs != "" {
		b.WriteString("\nHealth check container logs:\n" + healthCheckLogs + "\n")
	}
	b.WriteString("\nService container logs:\n" + serviceLogs + "\n")
	b.WriteString("\n*********\n\n")

	return b.String()
}
