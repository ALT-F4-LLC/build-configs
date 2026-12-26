package config

import (
	"slices"
	"testing"
)

func TestServiceImageCIGates(t *testing.T) {
	for _, template := range []string{PythonServiceName, TypeScriptServiceName, RustServiceName} {
		t.Run(template, func(t *testing.T) {
			for _, tc := range []struct {
				name      string
				platforms []any
				archs     []string
			}{
				{name: "without-image"},
				{name: "one-platform", platforms: []any{"aarch64-linux"}, archs: []string{"arm64"}},
				{name: "two-platforms", platforms: []any{"x86_64-linux", "aarch64-linux"}, archs: []string{"amd64", "arm64"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cfg := Config{Name: "demo", Template: template}
					if len(tc.platforms) > 0 {
						cfg.Parameters = map[string]any{"image": map[string]any{
							"repository": "demo/service",
							"roleArn":    "arn:aws:iam::000000000000:role/publish",
							"platforms":  tc.platforms,
						}}
					}
					wf := visibilityRender(t, cfg, ".github/workflows/ci.yaml")
					wantJobs := []string{"check"}
					requireIndependentServiceJob(t, wf, "check")
					if template == PythonServiceName {
						wantJobs = append(wantJobs, "vuln-scan")
						requireIndependentServiceJob(t, wf, "vuln-scan")
					}
					if len(tc.archs) == 0 {
						wantJobs = append(wantJobs, "build")
						requireIndependentServiceJob(t, wf, "build")
					}
					if len(tc.archs) > 1 {
						wantJobs = append(wantJobs, "merge")
					}
					for _, arch := range tc.archs {
						build, push := "build-"+arch, "push-"+arch
						wantJobs = append(wantJobs, build, push)
						requireIndependentServiceJob(t, wf, build)
						requireServiceImagePushGate(t, wf, template, push, build)
					}
					for job := range wf.Jobs {
						if !slices.Contains(wantJobs, job) {
							t.Errorf("unexpected job %s", job)
						}
					}
					for _, job := range wantJobs {
						if _, ok := wf.Jobs[job]; !ok {
							t.Errorf("missing job %s", job)
						}
					}
				})
			}
		})
	}
}

func requireIndependentServiceJob(t *testing.T, wf visibilityWorkflow, name string) {
	t.Helper()
	job := wf.Jobs[name]
	if job.Needs != nil {
		t.Errorf("%s needs %v, want no dependencies", name, job.Needs)
	}
}

func requireServiceImagePushGate(t *testing.T, wf visibilityWorkflow, template, name, build string) {
	t.Helper()
	job := wf.Jobs[name]
	needs, ok := job.Needs.([]any)
	if !ok || !slices.Equal(needs, []any{"check", build}) {
		t.Errorf("%s needs %v, want [check, %s]", name, job.Needs, build)
	}

	condition := typeScriptServicePublishCondition
	switch template {
	case PythonServiceName:
		condition = "!cancelled() && needs.check.result == 'success' && needs." + build + ".result == 'success' && " + condition
	case RustServiceName:
		condition = rustServicePublishCondition
	}
	want := GoLambdaConfig{}.ForkGuardedIf(condition)
	if job.If != want {
		t.Errorf("%s if = %q, want %q", name, job.If, want)
	}
}
