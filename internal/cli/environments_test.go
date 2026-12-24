package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func TestInvalidHyperdriveBindingsFile(t *testing.T) {
	for _, input := range []string{"null", "[]", `{"DB":null}`, `{"DB":"orders"}`, `{"DB":{"id":"orders"}}`} {
		t.Run(input, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bindings.json")
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			f := pflag.NewFlagSet("update", pflag.ContinueOnError)
			bindings := workerBindingsFlags(f)
			if err := f.Parse([]string{"--hyperdrive-bindings-file", path}); err != nil {
				t.Fatal(err)
			}
			if _, err := bindings.input(f); err == nil || !strings.Contains(err.Error(), "--hyperdrive-bindings-file") {
				t.Fatalf("expected Hyperdrive file error, got %v", err)
			}
		})
	}
}
