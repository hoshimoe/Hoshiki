package main

import (
	"github.com/hoshimoe/hoshiki/app"
	"log/slog"
	"os"
)

var version = "development"

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("command failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error { return app.Run(args, version, nil) }
