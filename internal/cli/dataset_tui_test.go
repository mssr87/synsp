// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/testfixture"
	"github.com/mssr87/synsp/internal/tui/datasetbrowser"
)

func TestDatasetCommandRouting(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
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
			if isInteractiveTerminal(input, output) {
				t.Fatal("an in-memory stream was identified as a terminal")
			}
			var launched bool
			command := datasetCommands(client, &cache, datasetTerminal{
				interactive: func(io.Reader, io.Writer) bool { return tc.interactive },
				start: func(_ context.Context, _ datasetbrowser.Service, stdin io.Reader, stdout io.Writer) error {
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
			before := f.FullRequests["manifest"]
			if err := command.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}
			if launched != tc.launch {
				t.Fatalf("interactive launch = %v, want %v", launched, tc.launch)
			}
			if tc.launch {
				if output.Len() != 0 || f.FullRequests["manifest"] != before {
					t.Fatal("interactive routing also executed the list command")
				}
			} else if tc.json {
				var rows []struct {
					Key     string                `json:"key"`
					Version string                `json:"version"`
					Status  datasets.Availability `json:"status"`
					Bytes   int64                 `json:"bytes"`
				}
				if err := json.Unmarshal(output.Bytes(), &rows); err != nil || len(rows) == 0 ||
					rows[0].Key != "atomic/line-catalog/pfant" || rows[0].Version != "v1.0.0" ||
					rows[0].Status != datasets.Remote || rows[0].Bytes != int64(len(f.Files["atoms.dat"])) {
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
