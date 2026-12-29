// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mssr87/synsp/internal/buildinfo"
)

func versionCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Show the SynSP and GoFANT build versions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := buildinfo.Read()
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(info)
			}
			if _, err := fmt.Fprintf(out, "SynSP %s\nGoFANT %s\n", info.SynSPVersion, info.GoFANTVersion); err != nil {
				return err
			}
			if info.SynSPRevision != "" {
				revision := info.SynSPRevision
				if info.SynSPModified {
					revision += " (modified)"
				}
				_, err := fmt.Fprintf(out, "Revision %s\n", revision)
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print build versions as JSON")
	return cmd
}
