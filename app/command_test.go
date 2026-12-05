package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hoshimoe/hoshiki/app"
)

func TestCommandConfigurationChecksAssemblyWithoutOpeningProvider(t *testing.T) {
	rejected := errors.New("assembly configuration rejected")
	validated := false
	options := app.CommandOptions{
		Validate: func(cfg app.Config) error {
			validated = true
			if cfg.Listen == "" {
				t.Fatal("validation did not receive loaded defaults")
			}
			return rejected
		},
		Factory: func(context.Context, app.Config) (app.Components, error) {
			t.Fatal("check-config opened a provider")
			return app.Components{}, nil
		},
	}
	for _, command := range []string{"check-config", "serve"} {
		validated = false
		if err := app.RunWithOptions([]string{command}, "test", options); !errors.Is(err, rejected) || !validated {
			t.Fatalf("%s bypassed assembly validation: %v", command, err)
		}
	}
	options.Validate = func(app.Config) error { return nil }
	if err := app.RunWithOptions([]string{"check-config"}, "test", options); err != nil {
		t.Fatal(err)
	}
}

func TestCommandLoadsAssemblyFromTheSelectedConfigPair(t *testing.T) {
	for _, command := range []string{"check-config", "serve"} {
		t.Run(command, func(t *testing.T) {
			loaded, validated := 0, false
			stop := errors.New("validated without opening a provider")
			err := app.RunWithOptions([]string{command, "--config", "candidate.yaml", "--secrets", "secrets.yaml"}, "test", app.CommandOptions{
				LoadConfig: func(configPath, secretsPath string) (app.Config, error) {
					loaded++
					if configPath != "candidate.yaml" || secretsPath != "secrets.yaml" {
						t.Fatalf("wrong selected files: %q %q", configPath, secretsPath)
					}
					cfg := app.Defaults()
					cfg.Title = "Assembly configuration"
					return cfg, nil
				},
				Validate: func(cfg app.Config) error {
					validated = true
					if cfg.Title != "Assembly configuration" {
						t.Fatal("assembly configuration was replaced")
					}
					return stop
				},
				Factory: func(context.Context, app.Config) (app.Components, error) {
					t.Fatal("provider opened before validation")
					return app.Components{}, nil
				},
			})
			if !errors.Is(err, stop) || loaded != 1 || !validated {
				t.Fatalf("load/validation sequence: %d %v %v", loaded, validated, err)
			}
		})
	}
}

func TestAssemblyLoaderCannotBypassCoreValidation(t *testing.T) {
	for _, failedRead := range []bool{false, true} {
		t.Run(map[bool]string{false: "invalid-config", true: "read-error"}[failedRead], func(t *testing.T) {
			readError := errors.New("configuration unavailable")
			err := app.RunWithOptions([]string{"check-config"}, "test", app.CommandOptions{
				LoadConfig: func(string, string) (app.Config, error) {
					cfg := app.Defaults()
					cfg.PublicURL = "not-an-origin"
					if failedRead {
						return cfg, readError
					}
					return cfg, nil
				},
				Validate: func(app.Config) error { t.Fatal("invalid core configuration reached assembly validation"); return nil },
				Factory: func(context.Context, app.Config) (app.Components, error) {
					t.Fatal("invalid configuration opened a provider")
					return app.Components{}, nil
				},
			})
			if err == nil || failedRead && !errors.Is(err, readError) {
				t.Fatalf("configuration failure lost: %v", err)
			}
		})
	}
}
