package templates

import (
	"embed"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"text/template"
)

var (
	//go:embed all:templates/common/all/*
	allCommonFS embed.FS

	//go:embed all:templates/common/go/*
	goCommonFS embed.FS

	//go:embed all:templates/common/terraform/*
	terraformCommonFS embed.FS

	//go:embed all:templates/common/vorpal/*
	vorpalCommonFS embed.FS

	//go:embed all:templates/go-cobra-cli/*
	goCobraCliFS embed.FS

	//go:embed all:templates/go-lambda/*
	goLambdaFS embed.FS

	//go:embed all:templates/go-service/*
	goServiceFS embed.FS

	//go:embed all:templates/go-library/*
	goLibraryFS embed.FS

	//go:embed all:templates/manifest-ci/*
	manifestCIFS embed.FS

	//go:embed all:templates/terraform/*
	terraformFS embed.FS

	//go:embed all:templates/terraform-module/*
	terraformModuleFS embed.FS

	//go:embed all:templates/typescript-frontend/*
	typeScriptFrontendFS embed.FS

	//go:embed all:templates/typescript-service/*
	typeScriptServiceFS embed.FS

	//go:embed all:templates/rust-service/*
	rustServiceFS embed.FS

	//go:embed all:templates/python-service/*
	pythonServiceFS embed.FS

	//go:embed all:templates/common/image-publishing/*
	imagePublishingFS embed.FS

	AllCommonTemplates          *template.Template
	GoCommonTemplates           *template.Template
	TerraformCommonTemplates    *template.Template
	VorpalCommonTemplates       *template.Template
	GoCobraCliTemplates         *template.Template
	GoLambdaTemplates           *template.Template
	GoLibraryTemplates          *template.Template
	GoServiceTemplates          *template.Template
	ManifestCITemplates         *template.Template
	TerraformTemplates          *template.Template
	TerraformModuleTemplates    *template.Template
	TypeScriptFrontendTemplates *template.Template
	TypeScriptServiceTemplates  *template.Template
	RustServiceTemplates        *template.Template
	PythonServiceTemplates      *template.Template
	ImagePublisherTemplates     *template.Template
)

// RenderMap maps a template set to the filenames* that should be written.
// * - filenames are the end result filenames, not the template names with
// substitution placeholders.
type RenderMap = map[*template.Template][]string

func init() {
	AllCommonTemplates = template.Must(template.ParseFS(allCommonFS, "templates/common/all/*"))
	GoCommonTemplates = template.Must(template.ParseFS(goCommonFS, "templates/common/go/*"))
	TerraformCommonTemplates = template.Must(template.ParseFS(terraformCommonFS, "templates/common/terraform/*"))
	VorpalCommonTemplates = template.Must(template.ParseFS(vorpalCommonFS, "templates/common/vorpal/*"))
	GoCobraCliTemplates = template.Must(template.ParseFS(goCobraCliFS, "templates/go-cobra-cli/*"))
	GoLambdaTemplates = template.Must(template.ParseFS(goLambdaFS, "templates/go-lambda/*"))
	GoLibraryTemplates = template.Must(template.ParseFS(goLibraryFS, "templates/go-library/*"))
	GoServiceTemplates = template.Must(template.ParseFS(goServiceFS, "templates/go-service/*"))
	ManifestCITemplates = template.Must(template.ParseFS(manifestCIFS, "templates/manifest-ci/*"))
	TerraformTemplates = template.Must(template.ParseFS(terraformFS, "templates/terraform/*"))
	TerraformModuleTemplates = template.Must(template.ParseFS(terraformModuleFS, "templates/terraform-module/*"))
	TypeScriptFrontendTemplates = template.Must(template.ParseFS(typeScriptFrontendFS, "templates/typescript-frontend/*"))
	TypeScriptServiceTemplates = template.Must(template.ParseFS(typeScriptServiceFS, "templates/typescript-service/*"))
	ImagePublisherTemplates = template.Must(template.ParseFS(imagePublishingFS, "templates/common/image-publishing/*"))
	TypeScriptServiceTemplates = template.Must(TypeScriptServiceTemplates.ParseFS(imagePublishingFS, "templates/common/image-publishing/*.tmpl"))
	RustServiceTemplates = template.Must(template.ParseFS(rustServiceFS, "templates/rust-service/*"))
	RustServiceTemplates = template.Must(RustServiceTemplates.ParseFS(imagePublishingFS, "templates/common/image-publishing/*.tmpl"))
	PythonServiceTemplates = template.Must(template.ParseFS(pythonServiceFS, "templates/python-service/*"))
	PythonServiceTemplates = template.Must(PythonServiceTemplates.ParseFS(imagePublishingFS, "templates/common/image-publishing/*.tmpl"))
}

func RenderTemplates(in RenderMap, context any) (map[string]string, error) {
	files := map[string]string{}

	for tmpl, set := range in {
		for _, tmplPath := range set {
			templateContext := context
			if tmpl == VorpalCommonTemplates && tmplPath == ".envrc" {
				var err error
				templateContext, err = vorpalEnvrcContext(context)
				if err != nil {
					return files, err
				}
			}

			out, err := RenderTemplate(tmpl, tmplPath, templateContext)
			if err != nil {
				return files, err
			}

			files["./"+tmplPath] = out
		}
	}

	return files, nil
}

func RenderTemplate(t *template.Template, path string, context any) (string, error) {
	sb := strings.Builder{}
	if err := t.ExecuteTemplate(&sb, PathToTemplate(path), context); err != nil {
		return "", err
	}
	return sb.String(), nil
}

func WriteFiles(in map[string]string) error {
	for filename, contents := range in {
		if err := EnsureDirExists(filename); err != nil {
			return err
		}

		ignored, err := GetIgnoredFiles(".")
		if err != nil {
			return fmt.Errorf("failed to get ignored files: %v", err)
		}

		// Skip over files in the .bcignore file
		if slices.Contains(ignored, path.Clean(filename)) {
			continue
		}

		if err := os.WriteFile(filename, []byte(contents), 0o644); err != nil { //nolint:gosec // generated files must stay world-readable; tightening would change output
			return err
		}
	}

	return nil
}
