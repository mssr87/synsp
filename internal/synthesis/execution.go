// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mssr87/gofant"
	"github.com/mssr87/synsp/internal/inputio"
)

type TargetRecord struct {
	CSV  InputRecord `json:"csv"`
	Line int         `json:"line"`
}

type job struct {
	id, out string
	base    int
	target  *TargetRecord
	science Settings
	options gofant.RunOptions
	main    InputRecord
}

func Run(ctx context.Context, requests []Request, targetsPath string, concurrent int, report Progress, client *http.Client) (err error) {
	if concurrent < 1 {
		return errors.New("--concurrent-targets must be at least 1")
	}
	if len(requests) == 0 {
		return errors.New("synthesis requires at least one experiment")
	}
	base := requests[0]
	for _, req := range requests {
		if req.Out != base.Out || req.Workers != base.Workers || req.CacheDir != base.CacheDir ||
			req.Offline != base.Offline || req.RemoteOnly != base.RemoteOnly {
			return errors.New("experiments in one invocation must share output and execution settings")
		}
		if err := req.Validate(); err != nil {
			return configError(req, err)
		}
		if err := req.Science.Validate(false); err != nil {
			return configError(req, err)
		}
		if req.Native != nil {
			if err := req.Native.Validate(true); err != nil {
				return configError(req, err)
			}
		}
	}
	jobs, multi, err := expandJobs(ctx, requests, targetsPath)
	if err != nil {
		return err
	}
	for i := range jobs {
		j := &jobs[i]
		req := requests[j.base]
		if req.Native == nil {
			continue
		}
		req.Native.Apply(&j.options)
		if err := j.applySettings(req); err != nil {
			if multi {
				err = fmt.Errorf("experiment %q: %w", j.id, err)
			}
			return configError(req, err)
		}
	}
	if err := outputAvailable(base.Out); err != nil {
		return err
	}

	started := time.Now()
	var summary *executionSummary
	if multi {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Mkdir(base.Out, 0o700); err != nil {
			return fmt.Errorf("create output directory %q: %w", base.Out, err)
		}
		summary = newExecutionSummary(jobs, requests, concurrent)
		defer func() {
			summary.DurationMS = time.Since(started).Milliseconds()
			if err != nil {
				summary.Error = inputio.RedactDiagnostic(err.Error())
			}
			err = errors.Join(err, writeSummary(base.Out, summary))
		}()
	}

	report.statusf("Loading PFANT inputs")
	store := managedStore{client: client}
	defer func() {
		if store.close != nil {
			err = errors.Join(err, store.close())
		}
	}()
	plans := make([]inputPlan, len(requests))
	resolved := make([]bool, len(requests))
	mainFiles := make(map[fileIdentity]mainSettings)
	groupIndex := make(map[inputGroupKey]int)
	var groups [][]int
	for i := range jobs {
		j := &jobs[i]
		req := requests[j.base]
		began := time.Now()
		if !resolved[j.base] {
			plans[j.base], err = planInputs(ctx, &store, req, report)
			if err != nil {
				return jobError(ctx, summary, i, j.id, began, err)
			}
			resolved[j.base] = true
		}
		p := plans[j.base]
		if multi && req.Native == nil {
			if err := j.resolveLegacySettings(ctx, &store, p, report, mainFiles); err != nil {
				return jobError(ctx, summary, i, j.id, began, err)
			}
		}
		idx, ok := groupIndex[p.group]
		if !ok {
			idx = len(groups)
			groupIndex[p.group] = idx
			groups = append(groups, nil)
		}
		groups[idx] = append(groups[idx], i)
	}

	if multi {
		report.statusf("Synthesizing %d experiments in %d input groups", len(jobs), len(groups))
		report.detailf("GoFANT worker budget: %d, concurrent target limit: %d", base.Workers, concurrent)
	}
	execution := execution{store: &store, plans: plans, jobs: jobs, summary: summary, report: report,
		started: started, workers: base.Workers, concurrent: concurrent}
	for group, indices := range groups {
		if multi {
			report.detailf("Preparing input group %d/%d (%d experiments)", group+1, len(groups), len(indices))
		}
		if err := execution.runGroup(ctx, indices); err != nil {
			return err
		}
	}
	return nil
}

func configError(req Request, err error) error {
	if req.Config != nil {
		return fmt.Errorf("experiment file %q: %w", req.Config.Path, err)
	}
	return err
}

func expandJobs(ctx context.Context, requests []Request, targetsPath string) ([]job, bool, error) {
	out := requests[0].Out
	if targetsPath != "" {
		if len(requests) != 1 || requests[0].Config == nil {
			return nil, false, errors.New("--targets requires exactly one experiment file")
		}
		targets, source, err := readTargets(ctx, targetsPath)
		if err != nil {
			return nil, false, fmt.Errorf("read targets %q: %w", targetsPath, err)
		}
		jobs := make([]job, 0, len(targets))
		for _, t := range targets {
			jobs = append(jobs, job{id: t.id, out: filepath.Join(out, t.id), science: t.settings,
				target: &TargetRecord{CSV: source, Line: t.line}})
		}
		return jobs, true, validateIDs(jobs)
	}
	if len(requests) == 1 {
		return []job{{id: "experiment", out: out}}, false, nil
	}
	jobs := make([]job, len(requests))
	for i, req := range requests {
		if req.Config == nil {
			return nil, false, errors.New("multiple experiments require experiment file paths")
		}
		name := filepath.Base(req.Config.Path)
		id := strings.TrimSuffix(name, filepath.Ext(name))
		jobs[i] = job{id: id, out: filepath.Join(out, id), base: i}
	}
	return jobs, true, validateIDs(jobs)
}

func validateIDs(jobs []job) error {
	seen := make(map[string]string, len(jobs))
	for _, j := range jobs {
		if !safeTargetID(j.id) {
			return fmt.Errorf("unsafe experiment ID %q", j.id)
		}
		key := strings.ToLower(j.id)
		if prior, ok := seen[key]; ok {
			return fmt.Errorf("experiment ID %q collides with %q", j.id, prior)
		}
		seen[key] = j.id
	}
	return nil
}

type mainSettings struct {
	options gofant.RunOptions
	record  InputRecord
}

func (j *job) resolveLegacySettings(ctx context.Context, store *managedStore, p inputPlan, report Progress, memo map[fileIdentity]mainSettings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := p.file("main.dat")
	main, exists := memo[key]
	if !exists {
		files := make(map[string]InputRecord)
		open, closeRoot, err := p.opener(ctx, store, report, files)
		if err != nil {
			return err
		}
		main.options, err = decodePFANTFile(open, "main.dat", gofant.ReadPFANTRunOptions)
		if closeRoot != nil {
			err = errors.Join(err, closeRoot())
		}
		if err != nil {
			return err
		}
		main.record = files["main.dat"]
		memo[key] = main
	}
	j.options, j.main = main.options, main.record
	return j.applySettings(p.request)
}

func (j *job) applySettings(req Request) error {
	req.Science.Apply(&j.options)
	j.science.Apply(&j.options)
	if req.Native != nil || req.ScienceChanged || j.target != nil {
		return ValidateRange(j.options)
	}
	return nil
}

func mergeRecords(records, files map[string]InputRecord) error {
	for name, file := range files {
		if prior, ok := records[name]; ok && prior != file {
			return fmt.Errorf("conflicting PFANT input records for %q", name)
		}
	}
	maps.Copy(records, files)
	return nil
}

func (record *SourceRecord) setMode() {
	var local, remote bool
	for _, file := range record.Files {
		local = local || file.Path != ""
		remote = remote || (file.URL != "" && file.Path == "")
	}
	switch {
	case local && remote:
		record.Mode = "hybrid"
	case remote:
		record.Mode = "remote"
	default:
		record.Mode = "local"
	}
}
