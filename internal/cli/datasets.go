// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/tui/datasetbrowser"
)

type datasetTerminal struct {
	interactive func(io.Reader, io.Writer) bool
	start       func(context.Context, datasetbrowser.Service, io.Reader, io.Writer) error
}

func datasetsCommand(client *http.Client, cacheDir *string) *cobra.Command {
	return datasetCommands(client, cacheDir, datasetTerminal{isInteractiveTerminal, datasetbrowser.Run})
}

func isInteractiveTerminal(in io.Reader, out io.Writer) bool {
	reader, inOK := in.(*os.File)
	writer, outOK := out.(*os.File)
	return inOK && outOK && os.Getenv("TERM") != "dumb" && term.IsTerminal(reader.Fd()) && term.IsTerminal(writer.Fd())
}

func datasetCommands(client *http.Client, cacheDir *string, terminal datasetTerminal) *cobra.Command {
	manager := func() datasets.Manager { return datasets.Manager{Client: client, CacheDir: *cacheDir} }
	group := &cobra.Command{
		Use: "datasets", Short: "Manage published datasets and example setups", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, out := cmd.InOrStdin(), cmd.OutOrStdout()
			if terminal.interactive(in, out) {
				return terminal.start(cmd.Context(), manager(), in, out)
			}
			return listDatasets(cmd.Context(), manager(), out, false)
		},
	}
	var asJSON bool
	list := &cobra.Command{
		Use: "list", Short: "List published dataset versions, sizes, and cache status", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return listDatasets(cmd.Context(), manager(), cmd.OutOrStdout(), asJSON)
		},
	}
	list.Flags().BoolVar(&asJSON, "json", false, "Print dataset versions and cache status as JSON")
	group.AddCommand(list)
	for _, action := range []struct {
		name, description string
	}{
		{"info", "Show published versions, size, dependencies, and cache status"},
		{"pull", "Cache complete artifacts and dependencies for offline use"},
		{"verify", "Verify cached artifacts and dependencies offline"},
		{"remove", "Remove a saved dataset and its unshared cached artifacts"},
	} {
		var version string
		cmd := &cobra.Command{
			Use: action.name + " ID[@VERSION]", Short: action.description, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if cmd.Flags().Changed("version") && version == "" {
					return fmt.Errorf("--version requires an exact version")
				}
				selector, err := datasets.ParseSelector(args[0], version)
				if err != nil {
					return err
				}
				if action.name == "info" {
					return showDatasetInfo(cmd.Context(), manager(), cmd.OutOrStdout(), selector)
				}
				report := runReport{stderr: cmd.ErrOrStderr()}
				result, err := manager().Perform(cmd.Context(), selector, datasets.Action(action.name), report.datasetProgress)
				if err == nil {
					if action.name == string(datasets.Remove) {
						report.statusf("Removed %s and %d unshared cached files", result.ID, result.Removed)
					} else {
						report.statusf("Verified %s in %s", result.ID, result.CacheDir)
					}
				}
				return err
			},
		}
		cmd.Flags().StringVar(&version, "version", "", "Exact dataset version (alternative to ID@VERSION)")
		group.AddCommand(cmd)
	}
	return group
}

func listDatasets(ctx context.Context, manager datasets.Manager, out io.Writer, asJSON bool) error {
	items, err := manager.List(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(items)
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "ID\tVERSION\tBYTES\tCACHE"); err != nil {
		return err
	}
	for _, item := range items {
		if item.Problem != "" {
			return fmt.Errorf("%s", item.Problem)
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", item.Key, item.Version, item.Bytes, item.Cache); err != nil {
			return err
		}
	}
	return w.Flush()
}

func showDatasetInfo(ctx context.Context, manager datasets.Manager, w io.Writer, selector datasets.ID) error {
	versions, items, err := manager.Info(ctx, selector)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s\nVersions: %s\n", items[0].Key, strings.Join(versions, ", ")); err != nil {
		return err
	}
	for _, item := range items {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		if err := writeDatasetFile(w, "Dataset", item.FileInfo); err != nil {
			return err
		}
		for _, dep := range item.Dependencies {
			if err := writeDatasetFile(w, "Dependency", dep); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeDatasetFile(w io.Writer, label string, file datasets.FileInfo) error {
	if _, err := fmt.Fprintf(w, "%s: %s (%d bytes, %s)\n  SHA-256: %s\n", label, file.ID, file.Bytes, file.Cache, file.SHA256); err != nil {
		return err
	}
	if index := file.HeaderIndex; index != nil {
		_, err := fmt.Fprintf(w, "  Header index: %d bytes, %s, SHA-256 %s\n", index.Bytes, index.Cache, index.SHA256)
		return err
	}
	return nil
}
