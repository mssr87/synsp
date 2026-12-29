// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/inputio"
)

// A pinned identity includes the version and integrity metadata, including
// the grid's index. An explicit file or URL is opened as one snapshot per group.
type fileIdentity struct {
	location string
	dataset  datasets.ID
	digest   string
	size     int64
	override bool
}

func pinnedIdentity(file datasets.ResolvedArtifact, override bool) fileIdentity {
	return fileIdentity{location: file.URL, dataset: file.ID, digest: file.SHA256, size: *file.Size, override: override}
}

type inputGroupKey struct {
	grid, index                              fileIdentity
	ionization, hydrogen, atomic, partitions fileIdentity
	molecules, moleculeList                  fileIdentity
	listBase                                 string
}

type inputPlan struct {
	request Request
	managed *managedPlan
	group   inputGroupKey
}

func planInputs(ctx context.Context, store *managedStore, req Request, report Progress) (inputPlan, error) {
	var err error
	if req.InputDir != "" {
		req.InputDir, err = filepath.Abs(req.InputDir)
		if err != nil {
			return inputPlan{}, err
		}
	}
	plan := inputPlan{request: req}
	if req.Preset != "" || len(req.Datasets) != 0 {
		managed, err := store.plan(ctx, req, report)
		if err != nil {
			return inputPlan{}, err
		}
		plan.managed = &managed
	}
	plan.group = inputGroupKey{
		grid:       plan.file("grid.moo"),
		ionization: plan.file("absoru2.dat"),
		hydrogen:   plan.file("hmap.dat"),
		atomic:     plan.file("atoms.dat"),
		partitions: plan.file("partit.dat"),
		molecules:  plan.file("molecules.dat"),
	}
	if req.Overrides["molecules.dat"] == "" {
		plan.group.moleculeList = plan.file("mollist.dat")
		plan.group.listBase = req.InputDir
	}
	switch {
	case req.GridIndex != "":
		plan.group.index = fileIdentity{location: absoluteInput(req.GridIndex), override: true}
	case plan.managed != nil && req.Overrides["grid.moo"] == "":
		if index, ok := plan.managed.inputs.Files["grid.moo"].Index(); ok {
			plan.group.index = pinnedIdentity(index, plan.group.grid.override)
		}
	}
	return plan, nil
}

func (p inputPlan) file(name string) fileIdentity {
	if address := p.request.Overrides[name]; address != "" {
		return fileIdentity{location: absoluteInput(address), override: true}
	}
	if p.managed != nil {
		if file, ok := p.managed.inputs.Files[name]; ok {
			_, override := p.request.Datasets[name]
			return pinnedIdentity(file, override)
		}
	}
	if p.request.InputDir != "" {
		return fileIdentity{location: filepath.Join(p.request.InputDir, name)}
	}
	return fileIdentity{}
}

func absoluteInput(address string) string {
	if !inputio.IsHTTP(address) {
		if absolute, err := filepath.Abs(address); err == nil {
			return absolute
		}
	}
	return address
}

func (p inputPlan) record() SourceRecord {
	record := SourceRecord{InputDir: p.request.InputDir}
	if p.managed != nil {
		record = p.managed.record
	}
	record.Config = p.request.Config
	record.Files = make(map[string]InputRecord)
	return record
}

func (p inputPlan) opener(ctx context.Context, store *managedStore, report Progress, files map[string]InputRecord) (func(string) (io.ReadCloser, error), func() error, error) {
	if p.managed != nil {
		return store.opener(ctx, p.request, report, *p.managed, files), nil, nil
	}
	var root *os.Root
	var closeRoot func() error
	if p.request.InputDir != "" {
		var err error
		root, err = os.OpenRoot(p.request.InputDir)
		if err != nil {
			return nil, nil, fmt.Errorf("open PFANT input directory: %w", err)
		}
		closeRoot = root.Close
	}
	return pfantOpener(ctx, store.client, root, p.request, report, files, nil), closeRoot, nil
}

func (p inputPlan) openGrid(ctx context.Context, store *managedStore, report Progress, files map[string]InputRecord) (gridSource, error) {
	if p.managed != nil {
		return store.openGrid(ctx, p.request, report, *p.managed, files)
	}
	var root *os.Root
	if p.request.InputDir != "" && p.request.Overrides["grid.moo"] == "" {
		var err error
		root, err = os.OpenRoot(p.request.InputDir)
		if err != nil {
			return gridSource{}, fmt.Errorf("open PFANT input directory: %w", err)
		}
		defer root.Close()
	}
	return openSelectedGrid(ctx, store.client, root, p.request, report, files)
}
