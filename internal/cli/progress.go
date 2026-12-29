// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/synthesis"
)

type runReport struct {
	stderr  io.Writer
	quiet   bool
	verbose bool
}

func (r runReport) statusf(format string, args ...any) {
	if !r.quiet {
		fmt.Fprintf(r.stderr, format+"\n", args...)
	}
}

func (r runReport) detailf(format string, args ...any) {
	if r.verbose {
		r.statusf(format, args...)
	}
}

func (r runReport) synthesisProgress() func(completed, total int) error {
	if r.quiet || !r.verbose {
		return nil
	}
	var lastUpdate time.Time
	return func(completed, total int) error {
		if completed == total || (total > 1 && (completed == 0 || time.Since(lastUpdate) >= time.Second)) {
			r.detailf("Synthesis intervals: %d/%d", completed, total)
			lastUpdate = time.Now()
		}
		return nil
	}
}

func (r runReport) synthesis() synthesis.Progress {
	return synthesis.Progress{
		Status: r.statusf, Detail: r.detailf, Intervals: r.synthesisProgress(),
		Warning: func(message string) {
			fmt.Fprintf(r.stderr, "synsp: warning: %s\n", message)
		},
		Completed: func(out string, samples int, elapsed time.Duration) {
			r.statusf("Wrote %d samples to %s (%s)", samples, out, elapsed)
		},
	}
}

func (r runReport) datasetProgress(update datasets.Transfer) {
	if update.Started {
		r.statusf("Downloading %s", update.ID)
	}
}
