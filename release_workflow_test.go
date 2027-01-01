// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var shellVarRefPattern = regexp.MustCompile(`\$\{([A-Z0-9_]+)\}`)

func missingDigestSummaryVars(jobEnv, stepEnv map[string]string, run string) []string {
	var missing []string
	seen := make(map[string]bool)
	for _, match := range shellVarRefPattern.FindAllStringSubmatch(run, -1) {
		name := match[1]
		if name == "GITHUB_STEP_SUMMARY" || seen[name] {
			continue
		}
		seen[name] = true
		if _, ok := jobEnv[name]; ok {
			continue
		}
		if _, ok := stepEnv[name]; ok {
			continue
		}
		missing = append(missing, name)
	}
	return missing
}

// TestReleaseWorkflowDigestSummaryDeclaresEveryVar pins the release workflow's
// digest-summary step so dropping or renaming a job/step env var (such as
// TAG_NAME) fails in CI instead of printing an empty tag in the job summary.
func TestReleaseWorkflowDigestSummaryDeclaresEveryVar(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow workflowFile
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	imageJob, ok := workflow.Jobs["image"]
	if !ok {
		t.Fatal("release.yml has no image job")
	}
	var digestStep *workflowStep
	for i := range imageJob.Steps {
		if imageJob.Steps[i].Name == "Record the image digest" {
			digestStep = &imageJob.Steps[i]
			break
		}
	}
	if digestStep == nil {
		t.Fatal("release.yml image job has no 'Record the image digest' step")
	}
	if missing := missingDigestSummaryVars(imageJob.Env, digestStep.Env, digestStep.Run); len(missing) > 0 {
		t.Fatalf("Record the image digest references undeclared env vars: %s", strings.Join(missing, ", "))
	}

	// Negative mutant: dropping TAG_NAME from job env must be caught.
	mutatedEnv := make(map[string]string, len(imageJob.Env))
	for k, v := range imageJob.Env {
		if k != "TAG_NAME" {
			mutatedEnv[k] = v
		}
	}
	if missing := missingDigestSummaryVars(mutatedEnv, digestStep.Env, digestStep.Run); len(missing) == 0 {
		t.Fatal("expected dropping TAG_NAME from job env to fail digest summary check")
	}
}
