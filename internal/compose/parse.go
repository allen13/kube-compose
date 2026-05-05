package compose

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ParseOptions tunes parser behavior.
type ParseOptions struct {
	// Strict makes the YAML decoder reject unknown fields. Useful for
	// catching typos like `enviroment:` that would otherwise be silently
	// dropped.
	Strict bool
	// BaseDir is the directory used to resolve `file:` references in
	// top-level secrets and configs. Defaults to the directory of the
	// compose file when ParseFile is used; required when calling Parse on a
	// raw reader if any secret/config has a file: field.
	BaseDir string
}

// Parse reads a compose document from r. If opts is nil, lenient parsing is
// used (the historical default).
func Parse(r io.Reader, opts *ParseOptions) (*File, error) {
	if opts == nil {
		opts = &ParseOptions{}
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read compose: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if opts.Strict {
		dec.KnownFields(true)
	}
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("parse compose: %w", err)
	}
	if f.Services == nil {
		return nil, fmt.Errorf("compose file has no services")
	}
	f.baseDir = opts.BaseDir
	return &f, nil
}

// ParseFile is a convenience wrapper that opens a path and uses its
// directory as BaseDir.
func ParseFile(path string, opts *ParseOptions) (*File, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	if opts == nil {
		opts = &ParseOptions{}
	}
	if opts.BaseDir == "" {
		opts.BaseDir = filepath.Dir(path)
	}
	return Parse(fh, opts)
}

// BaseDir returns the directory used to resolve relative `file:` references.
func (f *File) BaseDir() string { return f.baseDir }
