// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mssr87/gofant"
)

type execution struct {
	store               *managedStore
	plans               []inputPlan
	jobs                []job
	summary             *executionSummary
	report              Progress
	started             time.Time
	workers, concurrent int
	extras              map[fileIdentity]InputRecord
}

type compositionKey struct{ abundances, dissociation fileIdentity }

type loadedComposition struct {
	gofant.Composition
	files map[string]InputRecord
}

func (e *execution) runGroup(ctx context.Context, indices []int) (err error) {
	first := indices[0]
	p := e.plans[e.jobs[first].base]
	began := time.Now()
	files := make(map[string]InputRecord)
	source, err := p.openGrid(ctx, e.store, e.report, files)
	if err != nil {
		return jobError(ctx, e.summary, first, e.jobs[first].id, began, err)
	}
	defer func() {
		if source.close != nil {
			err = errors.Join(err, source.close())
		}
	}()
	if e.summary == nil && p.request.Native == nil {
		if err := e.jobs[first].resolveLegacySettings(ctx, e.store, p, e.report, make(map[fileIdentity]mainSettings)); err != nil {
			return err
		}
	}
	open, closeRoot, err := p.opener(ctx, e.store, e.report, files)
	if err != nil {
		return jobError(ctx, e.summary, first, e.jobs[first].id, began, err)
	}
	inputs, err := readPFANTCatalogs(source, open)
	if closeRoot != nil {
		err = errors.Join(err, closeRoot())
	}
	if err != nil {
		return jobError(ctx, e.summary, first, e.jobs[first].id, began, err)
	}
	if len(indices) > 1 && files["grid.moo"].Path == "" {
		const opacityCacheBytes = 32 << 20
		inputs.LoadOpacity = source.grid.CachedOpacityLoader(opacityCacheBytes)
	}

	// Supply at most one wave of target options to GoFANT at a time. This
	// also bounds the number of distinct parsed composition tables in memory.
	parallel := min(e.workers, e.concurrent)
	var previous loadedComposition
	var previousKey compositionKey
	for start := 0; start < len(indices); {
		end := start + min(parallel, len(indices)-start)
		wave := indices[start:end]
		began = time.Now()
		options := make([]gofant.RunOptions, 0, len(wave))
		records := make([]SourceRecord, 0, len(wave))
		compositions := make(map[compositionKey]loadedComposition)
		if previous.files != nil {
			compositions[previousKey] = previous
		}
		var prepareErr error
		for _, i := range wave {
			if prepareErr = ctx.Err(); prepareErr != nil {
				break
			}
			j := e.jobs[i]
			plan := e.plans[j.base]
			key := compositionKey{plan.file("abonds.dat"), plan.file("dissoc.dat")}
			composition, ok := compositions[key]
			if !ok {
				composition, prepareErr = e.loadComposition(ctx, plan)
				if prepareErr != nil {
					break
				}
				compositions[key] = composition
			}
			previousKey, previous = key, composition
			record := plan.record()
			if j.main != (InputRecord{}) {
				record.Files["main.dat"] = j.main
			}
			if prepareErr = mergeRecords(record.Files, files); prepareErr != nil {
				break
			}
			if prepareErr = mergeRecords(record.Files, composition.files); prepareErr != nil {
				break
			}
			if prepareErr = e.addDependencies(ctx, plan, record.Files); prepareErr != nil {
				break
			}
			record.setMode()
			o := j.options
			o.Composition.AbundancesPerHydrogen = composition.AbundancesPerHydrogen
			o.Composition.Dissociation = composition.Dissociation
			if e.summary == nil {
				o.Workers, o.Progress = e.workers, e.report.Intervals
			} else {
				o.Workers = 0 // Let the SDK assign a share of the global worker budget.
				record.JobID, record.Target = j.id, j.target
				if e.report.TargetIntervals != nil {
					o.Progress = e.report.TargetIntervals(j.id)
				}
			}
			options = append(options, o)
			records = append(records, record)
		}
		if len(options) > 0 {
			if err := e.runWave(ctx, inputs, source, wave[:len(options)], options, records, began); err != nil {
				return err
			}
		}
		if prepareErr != nil {
			i := wave[len(options)]
			return jobError(ctx, e.summary, i, e.jobs[i].id, began, prepareErr)
		}
		start = end
	}
	return nil
}

func (e *execution) loadComposition(ctx context.Context, p inputPlan) (loadedComposition, error) {
	files := make(map[string]InputRecord)
	open, closeRoot, err := p.opener(ctx, e.store, e.report, files)
	if err != nil {
		return loadedComposition{}, err
	}
	composition, err := readPFANTComposition(open)
	if closeRoot != nil {
		err = errors.Join(err, closeRoot())
	}
	return loadedComposition{Composition: composition, files: files}, err
}

func (e *execution) addDependencies(ctx context.Context, plan inputPlan, files map[string]InputRecord) error {
	if plan.managed == nil {
		return nil
	}
	if e.extras == nil {
		e.extras = make(map[fileIdentity]InputRecord)
	}
	for _, artifact := range plan.managed.inputs.Extra {
		key := pinnedIdentity(artifact, false)
		record, ok := e.extras[key]
		if !ok {
			body, loaded, err := e.store.openArtifact(ctx, plan.request, e.report, artifact)
			if err != nil {
				return err
			}
			if err := body.Close(); err != nil {
				return err
			}
			record, e.extras[key] = loaded, loaded
		}
		files["dataset:"+artifact.ID.String()] = record
	}
	return nil
}

func (e *execution) runWave(ctx context.Context, inputs gofant.Inputs, source gridSource, wave []int, options []gofant.RunOptions, records []SourceRecord, began time.Time) error {
	published := 0
	emit := func(slot int, result gofant.Result) error {
		i := wave[slot]
		j := e.jobs[i]
		if source.check != nil {
			if err := source.check(); err != nil {
				return err
			}
		}
		if p := e.plans[j.base].managed; p != nil {
			if err := e.store.save(ctx, *p); err != nil {
				return err
			}
		}
		warnings := runWarnings(result)
		for _, warning := range warnings {
			if e.report.Warning != nil {
				if e.summary != nil {
					warning = fmt.Sprintf("%s: %s", j.id, warning)
				}
				e.report.Warning(warning)
			}
		}
		if err := writeBundle(ctx, j.out, records[slot], options[slot], result, warnings); err != nil {
			return err
		}
		published++
		if e.summary != nil {
			e.summary.finish(i, "succeeded", began, nil)
			e.summary.completed++
			e.report.statusf("Completed %d/%d: %s", e.summary.completed, len(e.jobs), j.id)
		} else if e.report.Completed != nil {
			samples := len(result.Spectrum.WavelengthsAngstrom)
			if result.Broadened != nil {
				samples = len(result.Broadened.WavelengthsAngstrom)
			}
			e.report.Completed(j.out, samples, time.Since(e.started).Round(time.Millisecond))
		}
		return nil
	}
	if e.summary == nil {
		e.report.statusf("Synthesizing spectrum")
		e.report.detailf("GoFANT worker limit: %d", e.workers)
		result, err := inputs.Run(ctx, options[0])
		if err != nil {
			return err
		}
		return emit(0, result)
	}

	err := inputs.RunBatch(ctx, options, gofant.BatchOptions{Workers: e.workers, ConcurrentTargets: e.concurrent}, emit)
	if err == nil || published == len(wave) {
		return err
	}
	// GoFANT delivers results in input order and stops on the first error.
	i := wave[published]
	cancelled := fmt.Errorf("execution stopped after experiment %q failed", e.jobs[i].id)
	if ctx.Err() != nil {
		cancelled = ctx.Err()
		err = errors.Join(err, ctx.Err())
	}
	for _, unfinished := range wave[published+1:] {
		e.summary.finish(unfinished, "cancelled", began, cancelled)
	}
	return jobError(ctx, e.summary, i, e.jobs[i].id, began, err)
}
