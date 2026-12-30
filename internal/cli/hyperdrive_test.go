package cli

import "testing"

func TestHyperdriveConnectionDefaults(t *testing.T) {
	for dsn, want := range map[string]int{"mysql://db.example/app": 3306, "postgres://db.example/app": 5432, "mysql://db.example:3400/app": 3400} {
		origin, err := buildHyperdriveOrigin(dsn, "", "", 0, "", "", "", false)
		if err != nil || origin["port"] != want {
			t.Errorf("%s: %v %v", dsn, origin, err)
		}
	}
}
