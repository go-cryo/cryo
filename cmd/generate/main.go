// Command generate writes the clients of the API registry: the TypeScript client below ui/src/api and
// the OpenAPI document. Run it from the module's directory after a change to the API (`just generate`)
// and commit what it writes; the tests fail while a committed file is not current.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/govengers/livewire/generate"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	registry, err := controller.Contract()
	if err != nil {
		return err
	}
	return generate.Write(registry, options("."))
}

// options are the generator's options with every path below root, the module's directory.
func options(root string) *generate.Options {
	return &generate.Options{
		TypeScriptDirectory: filepath.Join(root, "ui", "src", "api"),
		OpenAPIFile:         filepath.Join(root, "openapi.yaml"),
		OpenAPI: generate.OpenAPIOptions{
			Title:       "Cryo",
			Version:     "1.0.0",
			Description: "Kubernetes backup controller: repository hosts, restic repositories, backup jobs and their runs, live over a WebSocket.",
			SecuritySchemes: []generate.SecurityScheme{
				{Name: "session", Type: "apiKey", In: "cookie", ParameterName: "__Host-cryo_session", Description: "The session cookie of a password or OIDC login (cryo_session over plain http in development)."},
			},
		},
		Enums: []generate.Enum{
			generate.EnumOf(model.BackendTypeS3, model.BackendTypeLocal, model.BackendTypeSFTP, model.BackendTypeREST),
			generate.EnumOf(model.BackupJobTypePostgres, model.BackupJobTypeS3, model.BackupJobTypePVC),
			generate.EnumOf(model.StagingVolumePVC, model.StagingVolumeEmptyDir),
			generate.EnumOf(model.ConfigErrorUnparsable, model.ConfigErrorInvalid),
			generate.EnumOf(model.BackupRunStatusRunning, model.BackupRunStatusSucceeded, model.BackupRunStatusFailed),
			generate.EnumOf(model.InitializationPending, model.InitializationReady, model.InitializationFailed),
		},
	}
}
