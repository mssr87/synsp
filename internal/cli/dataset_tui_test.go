// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestDatasetCommandRouting(t *testing.T) {
	f := newDatasetFixture(t)
	client := &http.Client{Transport: testTransport(f.serve)}
	cache := filepath.Join(t.TempDir(), "cache")
	for _, tc := range []struct {
		name        string
		args        []string
		interactive bool
		launch      bool
		json        bool
	}{
		{name: "terminal chooses TUI", interactive: true, launch: true},
		{name: "pipe chooses list"},
		{name: "explicit list bypasses terminal", args: []string{"list"}, interactive: true},
		{name: "JSON bypasses terminal", args: []string{"list", "--json"}, interactive: true, json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, output := strings.NewReader(""), &bytes.Buffer{}
			if isDatasetTerminal(input, output) {
				t.Fatal("an in-memory stream was identified as a terminal")
			}
			var launched bool
			command := datasetCommands(client, &cache, datasetTerminal{
				interactive: func(io.Reader, io.Writer) bool { return tc.interactive },
				start: func(_ context.Context, _ datasetManager, stdin io.Reader, stdout io.Writer) error {
					launched = true
					if stdin != input || stdout != output {
						t.Error("interactive program did not receive Cobra's streams")
					}
					return nil
				},
			})
			command.SetArgs(append([]string{}, tc.args...))
			command.SetIn(input)
			command.SetOut(output)
			before := f.fullRequests["manifest"]
			if err := command.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}
			if launched != tc.launch {
				t.Fatalf("interactive launch = %v, want %v", launched, tc.launch)
			}
			if tc.launch {
				if output.Len() != 0 || f.fullRequests["manifest"] != before {
					t.Fatal("interactive routing also executed the list command")
				}
			} else if tc.json {
				var rows []struct {
					Key     string              `json:"key"`
					Version string              `json:"version"`
					Status  datasetAvailability `json:"status"`
					Bytes   int64               `json:"bytes"`
				}
				if err := json.Unmarshal(output.Bytes(), &rows); err != nil || len(rows) == 0 ||
					rows[0].Key != "atomic/line-catalog/pfant" || rows[0].Version != "v1.0.0" ||
					rows[0].Status != datasetRemote || rows[0].Bytes != int64(len(f.files["atoms.dat"])) {
					t.Fatalf("unexpected JSON (%v): %s", err, output)
				}
			} else if !strings.HasPrefix(output.String(), "ID ") || !strings.Contains(output.String(), "examples/arcturus") {
				t.Fatalf("unexpected list: %s", output)
			}
		})
	}
	if _, err := os.Stat(cache); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("listing touched the cache: %v", err)
	}
}

type datasetUIStub struct {
	catalog datasetCatalog
	action  func(context.Context, datasetID, datasetAction, func(datasetTransfer)) (string, error)
}

func (s datasetUIStub) browse(_ context.Context, _ datasetCatalog, _ bool) (datasetCatalog, error) {
	return s.catalog, nil
}

func (s datasetUIStub) perform(ctx context.Context, id datasetID, action datasetAction, _ runReport, update func(datasetTransfer)) (string, error) {
	return s.action(ctx, id, action, update)
}

func browseTestCatalog() datasetCatalog {
	return datasetCatalog{Online: true, Items: []datasetInfo{
		{datasetFileInfo: datasetFileInfo{datasetID: datasetID{"examples/arcturus", "v1.0.0"}}, Category: "examples", Status: datasetCached, Tracked: true, Remote: true},
		{datasetFileInfo: datasetFileInfo{datasetID: datasetID{"examples/arcturus", "v2.0.0"}}, Category: "examples", Status: datasetPartial, Tracked: true, Remote: true},
		{datasetFileInfo: datasetFileInfo{datasetID: datasetID{"marcs/grid/barbuy-pfant", "v1.0.0"}}, Category: "marcs", Status: datasetRemote, Remote: true, Range: true},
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
		action: func(_ context.Context, id datasetID, action datasetAction, _ func(datasetTransfer)) (string, error) {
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
	want := datasetID{"examples/arcturus", "v2.0.0"}
	if item, _ := model.selected(); item.datasetID != want {
		t.Fatalf("version selection = %s, want %s", item.datasetID, want)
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
	if model.pendingRemove != (datasetID{}) || model.job != nil {
		t.Fatal("escape did not dismiss the confirmation")
	}
	datasetKeyPress(model, 'x')
	datasetKeyPress(model, 'y')
	completeDatasetJob(t, model)
	if got := <-actions; got.action != datasetRemove || got.id != want {
		t.Fatalf("unexpected removal: %+v", got)
	}
	datasetKeyPress(model, 's')
	if got := model.list.VisibleItems(); len(got) != 1 || got[0].(datasetListItem).Status != datasetCached {
		t.Fatalf("cache filter returned %+v", got)
	}
}

func TestDatasetTUICancelsAndRetriesFailedOperations(t *testing.T) {
	for _, action := range []datasetAction{datasetPull, datasetVerify} {
		t.Run(string(action), func(t *testing.T) {
			started := make(chan datasetTask, 2)
			count := 0
			model := newDatasetTUI(t.Context(), datasetUIStub{
				catalog: browseTestCatalog(),
				action: func(ctx context.Context, id datasetID, action datasetAction, report func(datasetTransfer)) (string, error) {
					count++
					started <- datasetTask{id: id, action: action}
					report(datasetTransfer{ID: id, Phase: "Downloading", Bytes: 1024, Total: 2048, Elapsed: time.Second, File: 1, Files: 1})
					if count == 1 {
						<-ctx.Done()
						return "", ctx.Err()
					}
					if count == 2 {
						return "", fmt.Errorf("fixture checksum mismatch")
					}
					return "Verified fixture", nil
				},
			})
			model.Init()
			completeDatasetJob(t, model)
			key := 'd'
			if action == datasetVerify {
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
			if !model.hasRetry || !model.statusError || !strings.Contains(model.status, "checksum mismatch") {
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

type datasetTestRoundTripper func(*http.Request) (*http.Response, error)

func (transport datasetTestRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestDatasetManagerCancelsStreamingPull(t *testing.T) {
	f := newDatasetFixture(t)
	client := &http.Client{Transport: datasetTestRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == manifestURL {
			return testTransport(f.serve).RoundTrip(request)
		}
		reader, writer := io.Pipe()
		go func() {
			if _, err := writer.Write(f.files["atoms.dat"][:1]); err != nil {
				writer.CloseWithError(err)
				return
			}
			<-request.Context().Done()
			writer.CloseWithError(request.Context().Err())
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: reader, Request: request}, nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	manager := datasetManager{client: client, dir: dir}
	selector := datasetID{"atomic/line-catalog/pfant", "v1.0.0"}
	var transferred bool
	_, err := manager.perform(ctx, selector, datasetPull, runReport{quiet: true}, func(update datasetTransfer) {
		if update.Phase == "Downloading" && update.Bytes > 0 {
			transferred = true
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || !transferred {
		t.Fatalf("expected cancellation after transfer progress, got %v (progress: %v)", err, transferred)
	}
	files, err := os.ReadDir(filepath.Join(dir, "blobs", "sha256"))
	if err != nil || len(files) != 0 {
		t.Fatalf("canceled transfer left files: %v (%v)", files, err)
	}
	if _, err := os.Stat(filepath.Join(dir, resolutionPath(selector))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canceled transfer published a resolution: %v", err)
	}
}

func TestDatasetCatalogFallsBackOffline(t *testing.T) {
	f := newDatasetFixture(t)
	dir := t.TempDir()
	manager := datasetManager{client: &http.Client{Transport: testTransport(f.serve)}, dir: dir}
	const key = "atomic/line-catalog/pfant"
	online, err := manager.browse(t.Context(), datasetCatalog{}, true)
	if err != nil || !online.Online || len(online.Items) == 0 {
		t.Fatalf("online catalog: %v (%v)", online.Online, err)
	}
	if _, err := manager.perform(t.Context(), datasetID{key, "v1.0.0"}, datasetPull, runReport{quiet: true}, nil); err != nil {
		t.Fatal(err)
	}
	manager.client = &http.Client{Transport: testTransport(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "fixture offline", http.StatusServiceUnavailable)
	})}
	offline, err := manager.browse(t.Context(), datasetCatalog{}, true)
	if err != nil || offline.Online || offline.Notice == "" || offline.CacheBytes < int64(len(f.files["atoms.dat"])) {
		t.Fatalf("offline catalog: %+v (%v)", offline, err)
	}
	got := make(map[string]datasetAvailability)
	for _, row := range offline.Items {
		got[row.Key] = row.Status
	}
	if got[key] != datasetCached || got["examples/arcturus"] != datasetPartial || got["marcs/grid/barbuy-pfant"] != datasetUnavailable {
		t.Fatalf("offline availability: %v", got)
	}
	// A legacy cache with only saved resolutions is also browsable.
	if err := os.Remove(filepath.Join(dir, savedManifestPath)); err != nil {
		t.Fatal(err)
	}
	offline, err = manager.browse(t.Context(), datasetCatalog{}, true)
	if err != nil || len(offline.Items) != 1 || offline.Items[0].Key != key || !offline.Items[0].Tracked {
		t.Fatalf("resolution-only catalog: %+v (%v)", offline, err)
	}
}
