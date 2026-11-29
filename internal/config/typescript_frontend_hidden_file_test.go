package config

import "testing"

func TestTypeScriptFrontendSiteArtifactIncludesHiddenWellKnownFiles(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendDeploymentTestConfig())
	wf := typeScriptFrontendReadWorkflow(t)
	for _, step := range wf.Jobs["build"].Steps {
		if step.Uses != "actions/upload-artifact@v7" {
			continue
		}
		if step.With["path"] != "dist/" || step.With["include-hidden-files"] != true {
			t.Fatalf("site artifact upload = %+v; want dist/ with .well-known files included", step.With)
		}
		return
	}
	t.Fatal("configured site artifact upload was not rendered")
}
