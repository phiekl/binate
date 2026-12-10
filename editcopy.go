// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"pxy.se/go/binate/internal/supervise"
)

// editCopyMode is the mode of the staging file, which marks it
// read-only for the editor. The child writes it through a descriptor
// opened before, which the mode doesn't affect.
const editCopyMode = 0o400

// newEditCopy opens a file the child can write through its descriptor.
// The file's mode tells editors opening it by name that it is read-only.
func newEditCopy() (*os.File, error) {
	dir, err := os.MkdirTemp("", "binate-edit-*")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "data"), os.O_CREATE|os.O_EXCL|os.O_RDWR, editCopyMode)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	return f, nil
}

// editStagedCopy gives the editor a disposable name for the staged file.
// An editor that replaces or removes that name leaves the staging file
// in place for the next request.
func (p *parent) editStagedCopy(f *os.File, name string) error {
	if err := f.Chmod(editCopyMode); err != nil {
		return fmt.Errorf("setting the editor copy read-only (%w)", err)
	}
	dir, err := os.MkdirTemp(filepath.Dir(f.Name()), "view-*")
	if err != nil {
		return fmt.Errorf("creating a directory for the editor copy (%w)", err)
	}
	defer os.RemoveAll(dir)
	// Start the name with a fixed prefix so the copy can't be
	// mistaken for an editor startup file in the working directory.
	base := "copy-" + encodeName(filepath.Base(name), 200)
	if err := os.Link(f.Name(), filepath.Join(dir, base)); err != nil {
		return fmt.Errorf("naming the editor copy (%w)", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("opening the directory for the editor copy (%w)", err)
	}
	defer d.Close()
	return p.edit(supervise.EditFile{Dir: d, Name: "./" + base})
}
