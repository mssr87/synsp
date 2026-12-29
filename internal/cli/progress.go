// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"fmt"
	"io"
	"sync"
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

func (r runReport) synthesisProgress(id string) func(completed, total int) error {
	if r.quiet || !r.verbose {
		return nil
	}
	label := "Synthesis intervals"
	if id != "" {
		label += " (" + id + ")"
	}
	var lastUpdate time.Time
	return func(completed, total int) error {
		if completed == total || (total > 1 && (completed == 0 || time.Since(lastUpdate) >= time.Second)) {
			r.detailf("%s: %d/%d", label, completed, total)
			lastUpdate = time.Now()
		}
		return nil
	}
}

func (r runReport) synthesis() synthesis.Progress {
	r.stderr = &lockedWriter{out: r.stderr}
	return synthesis.Progress{
		Status: r.statusf, Detail: r.detailf, Intervals: r.synthesisProgress(""),
		TargetIntervals: r.synthesisProgress,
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

// Synthesis progress callbacks for separate targets can run concurrently.
type lockedWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *lockedWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(data)
}
