package gitrepository

import (
	"errors"
	"strings"
	"testing"
)

func TestSanitizeGitErrorRedactsAllSchemes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "https",
			err:  errors.New("fatal: unable to access https://user:secret@github.com/org/repo.git"),
			want: "fatal: unable to access repository",
		},
		{
			name: "http proxy",
			err:  errors.New("fatal: proxy failed http://proxy-user:proxy-pass@proxy.internal:8080"),
			want: "fatal: proxy failed repository",
		},
		{
			name: "krun-github",
			err:  errors.New("fatal: could not read krun-github://github.com/org/repo.git"),
			want: "fatal: could not read repository",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeGitError(tc.err)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if strings.Contains(got, "secret") || strings.Contains(got, "proxy-pass") {
				t.Fatalf("leaked credential in %q", got)
			}
		})
	}
}
