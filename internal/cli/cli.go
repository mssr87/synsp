// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/mssr87/synsp/internal/inputio"
)

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, stdout, stderr, &http.Client{Timeout: 2 * time.Minute})
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, client *http.Client) int {
	cmd := command(client)
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(stderr, "synsp:", inputio.RedactDiagnostic(err.Error()))
		if errors.Is(err, context.Canceled) {
			return 130
		}
		return 1
	}
	return 0
}

func command(client *http.Client) *cobra.Command {
	root := &cobra.Command{
		Use:           "synsp",
		Short:         "Synthesize stellar spectra with GoFANT",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	var cacheDir string
	root.PersistentFlags().StringVar(&cacheDir, "cache-dir", "", "Dataset cache directory (defaults to the user cache directory)")
	root.AddCommand(synthCommand(client, &cacheDir), datasetsCommand(client, &cacheDir), initCommand(client, &cacheDir), versionCommand())
	return root
}
