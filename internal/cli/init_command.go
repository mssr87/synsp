// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/spf13/cobra"
)

type initTerminal struct {
	interactive func(io.Reader, io.Writer) bool
	start       func(context.Context, configInitializer, initSelection, string, io.Reader, io.Writer) error
}

func initCommand(client *http.Client, cacheDir *string) *cobra.Command {
	return createInitCommand(client, cacheDir, initTerminal{isDatasetTerminal, runInitWizard})
}

func createInitCommand(client *http.Client, cacheDir *string, terminal initTerminal) *cobra.Command {
	var selection initSelection
	var out string
	var interactive, force bool
	cmd := &cobra.Command{
		Use: "init", Short: "Generate an editable YAML synthesis configuration", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, stdout := cmd.InOrStdin(), cmd.OutOrStdout()
			if selection.preset != "" && selection.inputDir != "" {
				return errors.New("choose either --preset or --input-dir")
			}
			if cmd.Flags().Changed("version") && (selection.preset == "" || selection.version == "" || selection.version == "latest") {
				return errors.New("--version requires a preset and an exact version")
			}
			if (cmd.Flags().Changed("preset") && selection.preset == "") || (cmd.Flags().Changed("input-dir") && selection.inputDir == "") {
				return errors.New("--preset and --input-dir require a value when provided")
			}
			service := configInitializer{datasetManager{client: client, dir: *cacheDir}}
			bare := true
			for _, name := range []string{"preset", "version", "input-dir", "out", "interactive", "force"} {
				bare = bare && !cmd.Flags().Changed(name)
			}
			if interactive || (bare && terminal.interactive(in, stdout)) {
				if !terminal.interactive(in, stdout) {
					return errors.New("--interactive requires a terminal")
				}
				if out == "-" || force {
					return errors.New("interactive output requires a file and prompts before overwriting")
				}
				return terminal.start(cmd.Context(), service, selection, out, in, stdout)
			}
			if out == "" {
				return errors.New("use --out FILE or --out - for non-interactive initialization")
			}
			if out != "-" {
				if err := initDestinationAvailable(out, force); err != nil {
					return err
				}
			}
			config, _, err := service.prepare(cmd.Context(), selection, datasetCatalog{})
			if err != nil {
				return err
			}
			data, err := renderInitializedConfig(config, out, selection.preset == "" && selection.inputDir == "")
			if err != nil {
				return err
			}
			if err := writeInitializedConfig(cmd.Context(), stdout, out, data, force); err != nil {
				return err
			}
			if out != "-" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s\n", out)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&selection.preset, "preset", "", "Use the settings and dataset pins from a published preset")
	flags.StringVar(&selection.version, "version", defaultPresetVersion, "Exact preset version")
	flags.StringVarP(&selection.inputDir, "input-dir", "i", "", "Import settings from a PFANT input directory")
	flags.StringVarP(&out, "out", "o", "", "Output YAML file, or - for stdout")
	flags.BoolVar(&interactive, "interactive", false, "Open the configuration wizard")
	flags.BoolVar(&force, "force", false, "Replace an existing regular file in non-interactive mode")
	return cmd
}
