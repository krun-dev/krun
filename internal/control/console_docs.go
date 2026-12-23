package control

import (
	"bytes"
	"io"
	"io/fs"
	"path"
	"strings"
)

// Each console handler has its own configured origin, even when the public and
// internal consoles share a static directory. Never interpolate request headers.
type consoleFS struct {
	fs.FS
	origin string
}

func (c consoleFS) Open(name string) (fs.File, error) {
	file, err := c.FS.Open(name)
	if err != nil || !strings.HasPrefix(name, "docs/") || c.origin == "" {
		return file, err
	}
	switch path.Ext(name) {
	case "", ".html", ".md": // Deployments may also serve HTML without an extension.
	case ".txt":
		if !strings.HasSuffix(name, ".md.txt") && !strings.HasPrefix(name, "docs/llms") {
			return file, nil
		}
	default:
		return file, nil
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return file, nil
	}
	defer file.Close()
	body, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	token := []byte("{{KRUN_ORIGIN}}")
	if bytes.Contains(body, token) {
		body = bytes.ReplaceAll(body, token, []byte(c.origin))
	}
	return &consoleDoc{Reader: bytes.NewReader(body), FileInfo: info}, nil
}

// FileServer uses Stat for Content-Length and Seek for range requests.
type consoleDoc struct {
	*bytes.Reader
	fs.FileInfo
}

func (d *consoleDoc) Size() int64                { return d.Reader.Size() }
func (d *consoleDoc) Stat() (fs.FileInfo, error) { return d, nil }
func (d *consoleDoc) Close() error               { return nil }
