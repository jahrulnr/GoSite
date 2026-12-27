package main

import (
	"fmt"
	"os"

	"github.com/jahrulnr/gosite/internal/app"
	"github.com/jahrulnr/gosite/internal/bootstrap"
	"github.com/jahrulnr/gosite/internal/cli"
	"github.com/jahrulnr/gosite/internal/config"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
)

func main() {
	if len(os.Args) < 2 || cli.Handles(os.Args[1]) {
		os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}

	switch os.Args[1] {
	case "serve":
		cfg := config.Load()
		if err := app.RunServe(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "gosite serve: %v\n", err)
			os.Exit(1)
		}
	case "init":
		if err := runInit(); err != nil {
			fmt.Fprintf(os.Stderr, "gosite init: %v\n", err)
			os.Exit(1)
		}
	case "migrate":
		if err := runMigrate(); err != nil {
			fmt.Fprintf(os.Stderr, "gosite migrate: %v\n", err)
			os.Exit(1)
		}
	case "plugin":
		if err := cli.RunPlugin(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "gosite plugin: %v\n", err)
			os.Exit(1)
		}
	case "nginx-repair":
		cfg := config.Load()
		if err := app.RunNginxRepair(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "gosite nginx-repair: %v\n", err)
			os.Exit(1)
		}
	default:
		os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
}

func runInit() error {
	cfg := config.Load()
	if err := bootstrap.Init(cfg); err != nil {
		return err
	}
	fmt.Println("gosite init: storage ready")
	return nil
}

func runMigrate() error {
	cfg := config.Load()
	db, err := sqlite.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer db.Close()

	if err := sqlite.Migrate(db, cfg.MigrationsDir); err != nil {
		return err
	}
	fmt.Println("gosite migrate: migrations applied")
	return nil
}
