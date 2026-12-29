// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/spf13/cobra"
)

func TestConfigPathCompletion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		candidates string
		directive  cobra.ShellCompDirective
	}{
		{"synthesis YAML path", []string{"synth", ""}, "yaml\nyml\n", cobra.ShellCompDirectiveFilterFileExt},
		{"additional synthesis YAML path", []string{"synth", "experiment.yaml", ""}, "yaml\nyml\n", cobra.ShellCompDirectiveFilterFileExt},
		{"target mode has a base", []string{"synth", "--targets", "targets.csv", "experiment.yaml", ""}, "", cobra.ShellCompDirectiveNoFileComp},
		{"target CSV flag", []string{"synth", "experiment.yaml", "--targets", ""}, "csv\n", cobra.ShellCompDirectiveFilterFileExt},
		{"synthesis preset selected", []string{"synth", "--preset", "arcturus", ""}, "", cobra.ShellCompDirectiveNoFileComp},
		{"synthesis PFANT directory selected", []string{"synth", "-i", "pfant", ""}, "", cobra.ShellCompDirectiveNoFileComp},
		{"init destination", []string{"init", ""}, "", cobra.ShellCompDirectiveDefault},
		{"init already has a destination", []string{"init", "experiment.yaml", ""}, "", cobra.ShellCompDirectiveNoFileComp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"__complete"}, tc.args...)
			got := runDatasetCommand(t, http.DefaultClient, args...)
			want := tc.candidates + ":" + strconv.Itoa(int(tc.directive)) + "\n"
			if got != want {
				t.Fatalf("completion = %q, want %q", got, want)
			}
		})
	}
}
