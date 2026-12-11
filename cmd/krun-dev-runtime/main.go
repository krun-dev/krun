// krun-dev-runtime renders development Kubernetes resources from LoadConfig.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/krun-dev/krun/internal/adapters/devruntime"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/configfile"
)

func main() {
	file := flag.String("config", ".data/dev.yaml", "Main application configuration")
	out := flag.String("out", "", "Private output directory")
	host := flag.String("control-host", "", "Cluster-reachable control-plane IPv4 address")
	check := flag.Bool("check-storage", false, "Check configured S3 bucket access before dev-up")
	kindOverrides := flag.Bool("kind-overrides", false, "Write local console identity settings as JSON")
	flag.Parse()
	if *kindOverrides {
		if err := writeKindOverrides(*file); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	c, err := config.LoadConfig(*file)
	if err == nil {
		if *check {
			err = devruntime.CheckStorage(c.Workers)
		} else {
			err = devruntime.Render(c, *host, *out)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeKindOverrides(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var input map[string]any
	if err := configfile.DecodeWithEnv(path, raw, &input); err != nil {
		return err
	}
	out := map[string]any{}
	for _, key := range []string{"providers", "smtp", "organization_self_service"} {
		if value, ok := input[key]; ok {
			out[key] = value
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}
