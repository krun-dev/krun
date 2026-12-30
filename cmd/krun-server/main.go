package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/krun-dev/krun/internal/adapters/runtimebundle"
	"github.com/krun-dev/krun/internal/control"
	"github.com/krun-dev/krun/internal/localize"
	"github.com/krun-dev/krun/internal/storage"
)

func run() (result error) {
	lang, args, err := localize.Options(os.Args[1:])
	defer func() {
		if errors.Is(result, flag.ErrHelp) {
			result = nil
		}
		result = localize.Error(lang, result)
	}()
	if err != nil {
		return err
	}
	command := "serve"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		command = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(localize.Writer(lang, os.Stderr))
	config := flags.String("config", ".data/dev.yaml", localize.Text(lang, "Server configuration"))
	user := flags.String("user", "", localize.Text(lang, "Existing local user_id"))
	source := flags.String("source", "", localize.Text(lang, "Identity source"))
	subject := flags.String("subject", "", localize.Text(lang, "Stable external subject"))
	var poolID string
	var configOnly bool
	var roleFlag string
	var onlineOnly, writersDrained bool
	if command == "migrate" {
		flags.BoolVar(&writersDrained, "writers-drained", false, "Upgrade 0009 to 0010 with only Runtime and Access listeners running")
		flags.BoolVar(&onlineOnly, "online-only", false, localize.Text(lang, "Apply only migrations compatible with the serving schema"))
	}
	if command == "render-runtime-pool" {
		flags.StringVar(&poolID, "pool", "", localize.Text(lang, "Runtime pool ID"))
		flags.BoolVar(&configOnly, "config-only", false, localize.Text(lang, "Output only runtime.capnp instead of Kubernetes manifests"))
	}
	if command == "serve" {
		flags.StringVar(&roleFlag, "role", string(control.RoleAll), localize.Text(lang, "Server role: all, api, access or runtime"))
	}
	if e := flags.Parse(args); e != nil {
		return e
	}
	if (command == "migrate" || command == "rotate-runtime-config-epoch") && flags.NArg() != 0 {
		return fmt.Errorf("%s accepts no positional arguments", command)
	}
	if command == "render-runtime-pool" && (poolID == "" || flags.NArg() != 0) {
		return errors.New("render-runtime-pool requires --pool and accepts no positional arguments")
	}
	c, e := control.LoadConfig(*config)
	if e != nil {
		return e
	}
	if command == "render-runtime-pool" {
		if configOnly {
			text, err := runtimebundle.RenderPoolConfig(c, poolID)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(os.Stdout, text)
			return err
		}
		manifests, err := runtimebundle.RenderPoolManifests(c, poolID)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(os.Stdout, manifests.YAML())
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx = localize.WithLanguage(ctx, lang)
	if command == "serve" {
		role, err := control.ParseServerRole(roleFlag)
		if err != nil {
			return err
		}
		return control.ServeWithRole(ctx, c, role)
	}
	if command == "migrate" {
		if onlineOnly && writersDrained {
			return errors.New("--writers-drained and --online-only are mutually exclusive")
		}
		migrate := storage.MigrateSchema
		if writersDrained {
			migrate = storage.MigrateWithTraffic
		}
		if onlineOnly {
			migrate = storage.MigrateSchemaOnline
		}
		applied, err := migrate(ctx, c.DB)
		if err != nil {
			return err
		}
		message := "Database schema is already current"
		if onlineOnly {
			message = "Database schema is ready for startup"
		}
		if applied {
			message = "Database schema upgraded"
		}
		fmt.Fprintln(os.Stdout, localize.Text(lang, message))
		return nil
	}
	if command == "rotate-runtime-config-epoch" {
		epoch, err := storage.RotateConfigEpoch(ctx, c.DB)
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, epoch)
		return nil
	}
	s, e := control.OpenStore(ctx, c)
	if e != nil {
		return e
	}
	defer s.Close()
	switch command {
	case "bootstrap":
		return control.Bootstrap(ctx, s, *user)
	case "invite":
		return control.Invite(ctx, s, *source, *subject)
	default:
		return fmt.Errorf("unknown command %q; use serve, bootstrap, invite, migrate, rotate-runtime-config-epoch or render-runtime-pool", command)
	}
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
