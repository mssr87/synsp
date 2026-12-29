// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

func experimentRequests(t *testing.T, ids ...string) ([]synthesis.Request, string) {
	t.Helper()
	dir, out := t.TempDir(), filepath.Join(t.TempDir(), "results")
	for name, data := range testfixture.PFANT(t, 0) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	requests := make([]synthesis.Request, 0, len(ids))
	for _, id := range ids {
		file := filepath.Join(dir, id+".yaml")
		if err := os.WriteFile(file, []byte("version: 1\ninput_dir: .\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := synthesis.Request{Out: out, Workers: 2}
		if err := r.LoadConfig(file, false); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, r)
	}
	return requests, out
}

func TestExperimentsRunConcurrentlyWithinLimit(t *testing.T) {
	requests, _ := experimentRequests(t, "first", "second", "third")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	started := make(chan string, 3)
	release := make(chan struct{})
	report := synthesis.Progress{
		TargetIntervals: func(id string) func(int, int) error {
			return func(completed, total int) error {
				if completed == 0 && total > 0 {
					started <- id
					select {
					case <-release:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			}
		},
	}
	finished := make(chan struct{})
	var runErr error
	go func() {
		defer close(finished)
		runErr = synthesis.Run(ctx, requests, "", 3, report, http.DefaultClient)
	}()
	defer func() {
		cancel()
		<-finished
	}()

	var running []string
	for range 2 {
		select {
		case id := <-started:
			running = append(running, id)
		case <-ctx.Done():
			t.Fatalf("only %v reached synthesis", running)
		}
	}
	slices.Sort(running)
	if !slices.Equal(running, []string{"first", "second"}) {
		t.Fatalf("worker budget admitted %v", running)
	}
	close(release)
	select {
	case <-finished:
		if runErr != nil {
			t.Fatal(runErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case id := <-started:
		if id != "third" {
			t.Fatalf("expected final experiment, got %s", id)
		}
	default:
		t.Fatal("final experiment did not start")
	}
}

func TestCancellationKeepsCompletedBundles(t *testing.T) {
	requests, out := experimentRequests(t, "first", "cancelled", "pending")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	report := synthesis.Progress{
		TargetIntervals: func(id string) func(int, int) error {
			if id != "cancelled" {
				return nil
			}
			return func(int, int) error {
				cancel()
				return ctx.Err()
			}
		},
	}
	if err := synthesis.Run(ctx, requests, "", 1, report, http.DefaultClient); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled run returned %v", err)
	}
	jsonData, err := os.ReadFile(filepath.Join(out, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		Experiments []struct {
			Status string
		}
	}
	if err := json.Unmarshal(jsonData, &summary); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, row := range summary.Experiments {
		statuses = append(statuses, row.Status)
	}
	if !slices.Equal(statuses, []string{"succeeded", "cancelled", "unexecuted"}) {
		t.Fatalf("unexpected statuses: %v", statuses)
	}
	for _, name := range []string{"run.json", "spectrum.csv"} {
		if _, err := os.Stat(filepath.Join(out, "first", name)); err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(out)
	if err != nil || len(files) != 2 {
		t.Fatalf("cancelled run left unfinished outputs: %v (%v)", files, err)
	}
}
