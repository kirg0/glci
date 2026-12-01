package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	templates    = 10
	jobIncludes  = 49
	jobsPerStage = 80
	deployJobs   = 8
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run generate.go DIR")
		os.Exit(2)
	}
	dir := os.Args[1]
	if err := generate(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(dir string) error {
	//nolint:forbidigo // DIR comes from the command line, not YAML: outside SPEC §24.6
	if err := os.MkdirAll(filepath.Join(dir, "includes"), 0o755); err != nil {
		return err
	}
	if err := write(dir, "big.yml", root()); err != nil {
		return err
	}
	if err := write(dir, "includes/inputs.yml", inputs()); err != nil {
		return err
	}
	for i := range jobIncludes {
		if err := write(dir, fmt.Sprintf("includes/job-%d.yml", i), included(i)); err != nil {
			return err
		}
	}
	return nil
}

func write(dir, name, content string) error {
	//nolint:forbidigo // DIR comes from the command line, not YAML: outside SPEC §24.6
	return os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o644)
}

func root() string {
	w := &strings.Builder{}

	fmt.Fprintln(w, "stages:")
	fmt.Fprintln(w, "  - build")
	fmt.Fprintln(w, "  - test")
	fmt.Fprintln(w, "  - deploy")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "variables:")
	fmt.Fprintln(w, "  APP_NAME: bench-app")
	fmt.Fprintln(w, "  LOG_LEVEL: info")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "default:")
	fmt.Fprintln(w, "  image: golang:1.22-bookworm")
	fmt.Fprintln(w, "  before_script:")
	fmt.Fprintln(w, "    - echo 'Setting up environment'")
	fmt.Fprintln(w, "    - go version")
	fmt.Fprintln(w, "")

	fmt.Fprintln(w, "include:")
	fmt.Fprintln(w, "  - local: 'includes/inputs.yml'")
	fmt.Fprintln(w, "    inputs:")
	fmt.Fprintln(w, "      environment: production")
	fmt.Fprintln(w, "      retry_count: 1")
	for i := range jobIncludes {
		fmt.Fprintf(w, "  - local: 'includes/job-%d.yml'\n", i)
	}
	fmt.Fprintln(w, "")

	fmt.Fprintln(w, ".ref:")
	fmt.Fprintln(w, "  script:")
	fmt.Fprintln(w, "    - echo 'referenced block'")
	fmt.Fprintln(w, "    - exit 0")
	fmt.Fprintln(w, "")

	for t := range templates {
		fmt.Fprintf(w, ".template-%d:\n", t)
		fmt.Fprintln(w, "  variables:")
		fmt.Fprintf(w, "    TEMPLATE_ID: %d\n", t)
		fmt.Fprintln(w, "  before_script:")
		for j := range 5 {
			fmt.Fprintf(w, "    - echo 'before %d.%d'\n", t, j)
		}
		fmt.Fprintln(w, "  after_script:")
		for j := range 3 {
			fmt.Fprintf(w, "    - echo 'after %d.%d'\n", t, j)
		}
		fmt.Fprintln(w, "")
	}

	for _, stage := range []string{"build", "test"} {
		for j := range jobsPerStage {
			job(w, stage, j)
		}
	}
	for j := range deployJobs {
		job(w, "deploy", j)
	}

	for j := range 5 {
		fmt.Fprintf(w, "manual-deploy-%d:\n", j)
		fmt.Fprintln(w, "  stage: deploy")
		fmt.Fprintln(w, "  script:")
		fmt.Fprintf(w, "    - echo 'manual deploy %d'\n", j)
		fmt.Fprintln(w, "  rules:")
		fmt.Fprintln(w, "    - when: manual")
		fmt.Fprintln(w, "      allow_failure: true")
		fmt.Fprintln(w, "")
	}

	fmt.Fprintln(w, "rules-validation:")
	fmt.Fprintln(w, "  stage: test")
	fmt.Fprintln(w, "  script: !reference [.ref, script]")
	fmt.Fprintln(w, "  rules:")
	fmt.Fprintln(w, "    - if: '$CI_COMMIT_MESSAGE =~ /\\[ci\\]/'")
	fmt.Fprintln(w, "      when: always")
	fmt.Fprintln(w, "    - if: '$BUILD_NUMBER =~ /[0-9]+/'")
	fmt.Fprintln(w, "      when: always")
	fmt.Fprintln(w, "    - if: '$CI_PIPELINE_ID != \"1000\"'")
	fmt.Fprintln(w, "      when: always")
	fmt.Fprintln(w, "    - if: '$CI_MERGE_REQUEST_IID != null'")
	fmt.Fprintln(w, "      when: always")
	fmt.Fprintln(w, "    - if: '$CI_MERGE_REQUEST_EVENT_TYPE == \"detached\"'")
	fmt.Fprintln(w, "      when: always")

	return w.String()
}

func job(w *strings.Builder, stage string, j int) {
	fmt.Fprintf(w, "%s-%d:\n", stage, j)
	fmt.Fprintf(w, "  stage: %s\n", stage)
	fmt.Fprintf(w, "  extends: .template-%d\n", j%templates)
	fmt.Fprintln(w, "  variables:")
	fmt.Fprintf(w, "    JOB_INDEX: \"%d\"\n", j)
	fmt.Fprintf(w, "    STAGE_NAME: %s\n", stage)
	fmt.Fprintln(w, "  script:")
	fmt.Fprintln(w, "    - echo \"running $CI_JOB_NAME\"")
	fmt.Fprintln(w, "    - echo \"index=$JOB_INDEX\"")
	fmt.Fprintln(w, "  rules:")
	fmt.Fprintln(w, "    - if: '$CI_PIPELINE_SOURCE == \"push\"'")
	fmt.Fprintln(w, "      when: always")
	fmt.Fprintln(w, "    - if: '$CI_PIPELINE_SOURCE == \"merge_request_event\"'")
	fmt.Fprintln(w, "      when: manual")
	fmt.Fprintln(w, "      allow_failure: true")
	fmt.Fprintln(w, "    - if: '$CI_COMMIT_BRANCH == \"main\"'")
	fmt.Fprintln(w, "      when: always")
	switch stage {
	case "test":
		fmt.Fprintln(w, "  needs:")
		fmt.Fprintf(w, "    - job: build-%d\n", j)
		if j > 0 {
			fmt.Fprintf(w, "    - job: build-%d\n", j-1)
		}
	case "deploy":
		fmt.Fprintln(w, "  needs:")
		fmt.Fprintf(w, "    - job: test-%d\n", j)
	}
	if stage != "deploy" {
		fmt.Fprintln(w, "  artifacts:")
		fmt.Fprintln(w, "    paths:")
		fmt.Fprintln(w, "      - build/")
		fmt.Fprintln(w, "      - test-results/")
		fmt.Fprintln(w, "    when: on_success")
		fmt.Fprintln(w, "    expire_in: 1 hour")
	}
	if stage == "test" {
		fmt.Fprintln(w, "  services:")
		fmt.Fprintln(w, "    - name: postgres:15")
		fmt.Fprintln(w, "      alias: postgres")
		fmt.Fprintln(w, "    - name: redis:7")
		fmt.Fprintln(w, "      alias: redis")
		fmt.Fprintln(w, "  retry:")
		fmt.Fprintln(w, "    max: 2")
		fmt.Fprintln(w, "    when:")
		fmt.Fprintln(w, "      - runner_system_failure")
		fmt.Fprintln(w, "      - script_failure")
	}
	fmt.Fprintln(w, "")
}

func inputs() string {
	w := &strings.Builder{}
	fmt.Fprintln(w, "spec:")
	fmt.Fprintln(w, "  inputs:")
	fmt.Fprintln(w, "    environment:")
	fmt.Fprintln(w, "      default: staging")
	fmt.Fprintln(w, "      description: Deployment environment")
	fmt.Fprintln(w, "    tags:")
	fmt.Fprintln(w, "      type: array")
	fmt.Fprintln(w, "      default: [docker]")
	fmt.Fprintln(w, "      description: Runner tags")
	fmt.Fprintln(w, "    retry_count:")
	fmt.Fprintln(w, "      type: number")
	fmt.Fprintln(w, "      default: 2")
	fmt.Fprintln(w, "      description: Retry count on failure")
	fmt.Fprintln(w, "---")
	fmt.Fprintln(w, "deploy-$[[ inputs.environment ]]:")
	fmt.Fprintln(w, "  stage: deploy")
	fmt.Fprintln(w, "  tags: $[[ inputs.tags ]]")
	fmt.Fprintln(w, "  retry: $[[ inputs.retry_count ]]")
	fmt.Fprintln(w, "  script:")
	fmt.Fprintln(w, "    - echo 'deploy to $[[ inputs.environment ]]'")
	return w.String()
}

func included(i int) string {
	w := &strings.Builder{}
	for k := range 2 {
		fmt.Fprintf(w, "included-%d-%d:\n", i, k)
		fmt.Fprintln(w, "  stage: test")
		fmt.Fprintf(w, "  extends: .template-%d\n", (i+k)%templates)
		fmt.Fprintln(w, "  variables:")
		fmt.Fprintf(w, "    INCLUDE_ID: \"%d\"\n", i)
		fmt.Fprintln(w, "  script:")
		fmt.Fprintf(w, "    - echo 'included %d.%d'\n", i, k)
		fmt.Fprintln(w, "  rules:")
		fmt.Fprintln(w, "    - if: '$CI_COMMIT_BRANCH'")
		fmt.Fprintln(w, "      changes:")
		fmt.Fprintf(w, "        - src/mod%d/**/*\n", i)
		fmt.Fprintln(w, "")
	}
	return w.String()
}
