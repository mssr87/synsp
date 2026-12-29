// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mssr87/synsp/internal/inputio"
)

type executionSummary struct {
	SchemaVersion     int         `json:"schema_version"`
	Workers           int         `json:"workers"`
	ConcurrentTargets int         `json:"concurrent_targets"`
	DurationMS        int64       `json:"duration_ms"`
	Error             string      `json:"error,omitempty"`
	Experiments       []jobStatus `json:"experiments"`
	completed         int
}

type jobStatus struct {
	ID         string        `json:"id"`
	Output     string        `json:"output"`
	Status     string        `json:"status"`
	DurationMS int64         `json:"duration_ms"`
	Config     *InputRecord  `json:"config,omitempty"`
	Target     *TargetRecord `json:"target,omitempty"`
	Error      string        `json:"error,omitempty"`
}

func newExecutionSummary(jobs []job, requests []Request, concurrent int) *executionSummary {
	summary := &executionSummary{SchemaVersion: 1, Workers: requests[0].Workers, ConcurrentTargets: concurrent}
	for _, j := range jobs {
		summary.Experiments = append(summary.Experiments, jobStatus{
			ID: j.id, Output: j.id, Status: "unexecuted", Config: requests[j.base].Config, Target: j.target,
		})
	}
	return summary
}

func (s *executionSummary) finish(index int, status string, began time.Time, err error) {
	row := &s.Experiments[index]
	row.Status, row.DurationMS = status, time.Since(began).Milliseconds()
	if err != nil {
		row.Error = inputio.RedactDiagnostic(err.Error())
	}
}

func jobError(ctx context.Context, summary *executionSummary, index int, id string, began time.Time, err error) error {
	if summary == nil {
		return err
	}
	status := "failed"
	if ctx.Err() != nil {
		status = "cancelled"
		if !errors.Is(err, ctx.Err()) {
			err = errors.Join(err, ctx.Err())
		}
	}
	summary.finish(index, status, began, err)
	return fmt.Errorf("experiment %q: %w", id, err)
}

func writeSummary(dir string, summary *executionSummary) error {
	file, err := os.CreateTemp(dir, ".synsp-summary-*")
	if err != nil {
		return fmt.Errorf("stage summary.json: %w", err)
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(summary), file.Close()); err != nil {
		return fmt.Errorf("write summary.json: %w", err)
	}
	if err := os.Link(file.Name(), filepath.Join(dir, "summary.json")); err != nil {
		return fmt.Errorf("publish summary.json: %w", err)
	}
	return nil
}
