// SPDX-License-Identifier: GPL-3.0-or-later

package experiment

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestInitCanceledWriteLeavesNoFiles(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Write(ctx, io.Discard, filepath.Join(dir, "experiment.yaml"), []byte("version: 1\n"), false)
	entries, readErr := os.ReadDir(dir)
	if !errors.Is(err, context.Canceled) || readErr != nil || len(entries) != 0 {
		t.Fatalf("canceled write returned %v, directory entries %v (%v)", err, entries, readErr)
	}
}
