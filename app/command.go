// Package app assembles the standalone application or an application with injected providers.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata"

	"github.com/gofrs/flock"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/migration"
	"github.com/hoshimoe/hoshiki/internal/render"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/transfer"
	"github.com/hoshimoe/hoshiki/internal/web"
)

// CommandOptions configures provider construction and local configuration
// validation. Validate must not connect to remote services or mutate state.
type CommandOptions struct {
	Factory  Factory
	Validate func(Config) error
	// LoadConfig lets a trusted assembly read its complete configuration from
	// the same managed config/secrets pair as the application. It must perform
	// local file validation only. Returned settings still pass Config.Validate.
	// Nil retains the standalone loader, including defaults and secret checks.
	LoadConfig func(configPath, secretsPath string) (Config, error)
	// Stdin defaults to os.Stdin for entry --input -.
	Stdin io.Reader
}

func Run(args []string, version string, factory Factory) error {
	return RunWithOptions(args, version, CommandOptions{Factory: factory})
}

func RunWithOptions(args []string, version string, options CommandOptions) error {
	if len(args) == 0 {
		return errors.New("command required: serve, init, check-config, migrate-typecho, migrate-typecho-emotes, export, backup, restore, theme, entry, version")
	}
	command := args[0]
	switch command {
	case "serve", "init", "check-config", "migrate-typecho", "migrate-typecho-emotes", "export", "backup", "restore", "theme", "entry", "version":
	default:
		return errors.New("unknown command")
	}
	if command == "version" {
		fmt.Println(version)
		return nil
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	configPath := flags.String("config", "", "site configuration path")
	secretsPath := flags.String("secrets", "", "separate secrets path")
	source := flags.String("source", "", "source snapshot or backup directory")
	destination := flags.String("output", "", "new destination directory")
	scope := flags.String("scope", "public", "export scope: public or private")
	defaultMode := "inspect"
	if command == "theme" || command == "entry" {
		defaultMode = "list"
	}
	mode := flags.String("mode", defaultMode, "Typecho: inspect, plan, apply or verify; stickers: inspect or apply; theme: list or set; entry: list, get, upsert, publish, withdraw, trash or restore")
	themeID := flags.String("theme", "", "installed theme id")
	var entry entryFlags
	parseArgs := args[1:]
	if command == "entry" {
		if len(parseArgs) > 0 && isEntrySubcommand(parseArgs[0]) {
			*mode = parseArgs[0]
			parseArgs = parseArgs[1:]
		}
		entry.register(flags)
	}
	if err := flags.Parse(parseArgs); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if command == "theme" && (*mode != "list" && *mode != "set" || *mode == "set" && *themeID == "") {
		return errors.New("theme requires --mode list or --mode set --theme ID")
	}
	load := options.LoadConfig
	if load == nil {
		load = config.Load
	}
	cfg, err := load(*configPath, *secretsPath)
	if err != nil {
		return err
	}
	if err = cfg.Validate(); err != nil {
		return err
	}
	if options.Validate != nil {
		if err := options.Validate(cfg); err != nil {
			return err
		}
	}
	if command == "check-config" {
		if _, err = render.LoadPlugins(cfg.PluginsDir); err != nil {
			return err
		}
		fmt.Println("configuration valid")
		return nil
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if command == "entry" {
		if err := entry.prepare(flags, *mode, options.Stdin); err != nil {
			return err
		}
		// Zero-downtime live delegation: when the site's SQLite lock is held by
		// a running local hoshiki server, send the sealed operation over loopback
		// instead of asking the operator to stop the site.
		if !entry.offlineOnly && options.Factory == nil && (cfg.DatabaseDriver == "" || cfg.DatabaseDriver == "sqlite") && cfg.DatabasePath != "" && cfg.DatabasePath != ":memory:" {
			lock := flock.New(cfg.DatabasePath + ".lock")
			locked, lockErr := lock.TryLock()
			if lockErr == nil {
				_ = lock.Close()
				if !locked {
					raw, callErr := web.CallLiveEntry(ctx, cfg, entry.EntryOperation)
					if callErr != nil {
						return callErr
					}
					_, err = os.Stdout.Write(append(raw, '\n'))
					return err
				}
			} else {
				_ = lock.Close()
			}
		}
	}
	if command == "migrate-typecho" && (*mode == "inspect" || *mode == "plan") {
		report, err := migration.Inspect(*source)
		if err != nil {
			return err
		}
		return printJSON(report)
	}
	if command == "restore" {
		if *source == "" || *destination == "" {
			return errors.New("restore requires --source and --output")
		}
		report, err := transfer.Restore(ctx, *source, *destination)
		if err != nil {
			return err
		}
		return printJSON(report)
	}
	factory := options.Factory
	if factory == nil {
		factory = OpenDefault
	}
	components, err := factory(ctx, cfg)
	if err != nil {
		return err
	}
	if components.Close != nil {
		defer components.Close()
	}
	if command == "serve" && components.Handler != nil {
		return Serve(ctx, cfg, components, version)
	}
	db := components.Store
	if db == nil {
		return errors.New("storage provider is required")
	}
	if command == "init" {
		if err = Initialize(ctx, components); err != nil {
			return err
		}
		if err = os.MkdirAll(cfg.MediaDir, 0700); err != nil {
			return err
		}
		fmt.Println("site initialized")
		return nil
	}
	if err = db.Ready(ctx); err != nil {
		return fmt.Errorf("site schema unavailable; run init explicitly: %w", err)
	}
	switch command {
	case "serve":
		return Serve(ctx, cfg, components, version)
	case "migrate-typecho":
		var report migration.Report
		switch *mode {
		case "apply":
			report, err = migration.Apply(ctx, db, *source, cfg.MediaDir)
		case "verify":
			report, err = migration.Verify(ctx, db, *source, cfg.MediaDir)
		default:
			return errors.New("invalid migration mode")
		}
		if err != nil {
			return err
		}
		return printJSON(report)
	case "migrate-typecho-emotes":
		if *mode != "inspect" && *mode != "apply" {
			return errors.New("sticker migration requires inspect or apply")
		}
		report, err := migration.MigrateTypechoEmotes(ctx, db, *source, cfg.MediaDir, *mode == "apply")
		if err != nil {
			return err
		}
		return printJSON(report)
	case "entry":
		result, err := web.RunEntry(ctx, cfg, db, components.Media, entry.EntryOperation)
		if err != nil {
			return err
		}
		return printJSON(result)
	case "theme":
		if *mode == "set" {
			if err = web.SetTheme(ctx, cfg, db, *themeID, "operator", store.ID()); err != nil {
				return err
			}
		}
		registry, err := web.ThemeRegistry(cfg)
		if err != nil {
			return err
		}
		selected, err := db.Theme(ctx)
		if err != nil {
			return err
		}
		if selected == "" {
			selected = cfg.Theme
		}
		return printJSON(map[string]any{"items": registry.List(), "selected": selected})
	case "export", "backup":
		if *destination == "" {
			return errors.New("--output is required")
		}
		if command == "backup" {
			*scope = "private"
		}
		report, err := transfer.Create(ctx, db, cfg, *destination, command, *scope)
		if err != nil {
			return err
		}
		return printJSON(report)
	default:
		return errors.New("unknown command")
	}
}

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
