//go:build standalone

package main

// The one-file vex that install.sh downloads (release.nix builds it): it
// carries the modules, schemas and templates that the packaged vex reads
// from the Nix store.

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
)

//go:embed data.zip
var dataZip []byte

func init() { unpack = unpackData }

// unpackData writes the data to a temporary directory and points vex at
// it. The returned function removes it.
func unpackData() (func(), error) {
	z, err := zip.NewReader(bytes.NewReader(dataZip), int64(len(dataZip)))
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "vex-data-")
	if err != nil {
		return nil, err
	}
	remove := func() { os.RemoveAll(tmp) }
	if err := os.CopyFS(tmp, z); err != nil {
		remove()
		return nil, err
	}
	templatesDir = filepath.Join(tmp, "templates")
	modulesDir = filepath.Join(tmp, "modules")
	schemaDir = filepath.Join(tmp, "schema")
	return remove, nil
}
