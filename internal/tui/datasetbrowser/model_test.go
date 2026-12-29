// SPDX-License-Identifier: GPL-3.0-or-later

package datasetbrowser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mssr87/synsp/internal/datasets"
)

type datasetUIStub struct {
	catalog datasets.Catalog
	action  func(context.Context, datasets.ID, datasets.Action, func(datasets.Transfer)) (string, error)
}

func (s datasetUIStub) Browse(_ context.Context, _ datasets.Catalog, _ bool) (datasets.Catalog, error) {
	return s.catalog, nil
}

func (s datasetUIStub) Perform(ctx context.Context, id datasets.ID, action datasets.Action, update func(datasets.Transfer)) (datasets.OperationResult, error) {
	_, err := s.action(ctx, id, action, update)
	return datasets.OperationResult{ID: id, Removed: 1}, err
}

func browseTestCatalog() datasets.Catalog {
	return datasets.Catalog{Online: true, Items: []datasets.Info{
		{FileInfo: datasets.FileInfo{ID: datasets.ID{Key: "examples/arcturus", Version: "v1.0.0"}}, Category: "examples", Status: datasets.Cached, Tracked: true, Remote: true},
		{FileInfo: datasets.FileInfo{ID: datasets.ID{Key: "examples/arcturus", Version: "v2.0.0"}}, Category: "examples", Status: datasets.Partial, Tracked: true, Remote: true},
		{FileInfo: datasets.FileInfo{ID: datasets.ID{Key: "marcs/grid/barbuy-pfant", Version: "v1.0.0"}}, Category: "marcs", Status: datasets.Remote, Remote: true, Range: true},
	}}
}

func completeDatasetJob(t *testing.T, model *datasetTUI) {
	t.Helper()
	job := model.job
	if job == nil {
		t.Fatal("expected an asynchronous operation")
	}
	select {
	case <-job.done:
		model.Update(job.result)
	case <-time.After(3 * time.Second):
		t.Fatal("dataset operation did not finish")
	}
}

func datasetKeyPress(model *datasetTUI, r rune) {
	model.Update(tea.KeyPressMsg{Code: r})
}

func TestDatasetTUIFiltersVersionsAndConfirmsRemoval(t *testing.T) {
	actions := make(chan datasetTask, 1)
	model := newDatasetTUI(t.Context(), datasetUIStub{
		catalog: browseTestCatalog(),
		action: func(_ context.Context, id datasets.ID, action datasets.Action, _ func(datasets.Transfer)) (string, error) {
			actions <- datasetTask{id: id, action: action}
			return "Removed saved example", nil
		},
	})
	model.Init()
	completeDatasetJob(t, model)
	datasetKeyPress(model, 'c')
	for _, item := range model.list.VisibleItems() {
		if item.(datasetListItem).Category != "examples" {
			t.Fatal("category filter includes a different category")
		}
	}
	datasetKeyPress(model, ']')
	want := datasets.ID{Key: "examples/arcturus", Version: "v2.0.0"}
	if item, _ := model.selected(); item.ID != want {
		t.Fatalf("version selection = %s, want %s", item.ID, want)
	}
	datasetKeyPress(model, tea.KeyEnter)
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "Versions: v1.0.0, v2.0.0") || !strings.Contains(view, "Version v2.0.0") {
		t.Fatalf("details omit selected version:\n%s", view)
	}

	datasetKeyPress(model, 'x')
	if model.pendingRemove != want || model.job != nil {
		t.Fatal("remove did not stop for confirmation")
	}
	datasetKeyPress(model, tea.KeyEscape)
	if model.pendingRemove != (datasets.ID{}) || model.job != nil {
		t.Fatal("escape did not dismiss the confirmation")
	}
	datasetKeyPress(model, 'x')
	datasetKeyPress(model, 'y')
	completeDatasetJob(t, model)
	if got := <-actions; got.action != datasets.Remove || got.id != want {
		t.Fatalf("unexpected removal: %+v", got)
	}
	datasetKeyPress(model, 's')
	if got := model.list.VisibleItems(); len(got) != 1 || got[0].(datasetListItem).Status != datasets.Cached {
		t.Fatalf("cache filter returned %+v", got)
	}
}

func TestDatasetTUICancelsAndRetriesFailedOperations(t *testing.T) {
	for _, action := range []datasets.Action{datasets.Pull, datasets.Verify} {
		t.Run(string(action), func(t *testing.T) {
			started := make(chan datasetTask, 2)
			count := 0
			model := newDatasetTUI(t.Context(), datasetUIStub{
				catalog: browseTestCatalog(),
				action: func(ctx context.Context, id datasets.ID, action datasets.Action, report func(datasets.Transfer)) (string, error) {
					count++
					started <- datasetTask{id: id, action: action}
					report(datasets.Transfer{ID: id, Phase: "Downloading", Bytes: 1024, Total: 2048, Elapsed: time.Second, File: 1, Files: 1})
					if count == 1 {
						<-ctx.Done()
						return "", ctx.Err()
					}
					if count == 2 {
						return "", fmt.Errorf("fixture testfixture.Checksum mismatch")
					}
					return "Verified fixture", nil
				},
			})
			model.Init()
			completeDatasetJob(t, model)
			key := 'd'
			if action == datasets.Verify {
				key = 'v'
			}
			datasetKeyPress(model, key)
			first := <-started
			model.Update(datasetJobProgress{job: model.job, transfer: <-model.job.progress})
			if text := ansi.Strip(model.View().Content); !strings.Contains(text, "1.0 KiB / 2.0 KiB") || !strings.Contains(text, "1.0 KiB/s") {
				t.Fatalf("progress is missing: %s", text)
			}
			datasetKeyPress(model, tea.KeyEscape)
			completeDatasetJob(t, model)
			if !model.hasRetry || !strings.Contains(model.status, "Canceled") {
				t.Fatalf("cancel state: %q", model.status)
			}
			datasetKeyPress(model, 'R')
			if retry := <-started; retry != first || retry.action != action {
				t.Fatalf("retry used %+v, expected %+v", retry, first)
			}
			completeDatasetJob(t, model)
			if !model.hasRetry || !model.statusError || !strings.Contains(model.status, "testfixture.Checksum mismatch") {
				t.Fatalf("failure state: %q", model.status)
			}
			datasetKeyPress(model, 'R')
			if retry := <-started; retry != first {
				t.Fatalf("retry after error used %+v, expected %+v", retry, first)
			}
			completeDatasetJob(t, model)
			if model.hasRetry || !strings.Contains(model.status, first.id.String()) {
				t.Fatalf("successful retry state: %q", model.status)
			}
		})
	}
}
