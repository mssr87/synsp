// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"github.com/spf13/pflag"

	"github.com/mssr87/synsp/internal/synthesis"
)

func registerScienceFlags(flags *pflag.FlagSet, settings *synthesis.Settings) func() bool {
	numbers := settings.Numbers()
	values := make([]*float64, len(numbers))
	for i, number := range numbers {
		values[i] = flags.Float64(number.Flag, 0, number.Help)
	}
	micro := flags.Float64("microturbulence", 0, "Uniform microturbulence in km/s")
	endpoint := flags.Bool("allow-grid-endpoint", false, "Allow endpoint selection outside the atmosphere grid")
	return func() bool {
		changed := false
		for i, number := range numbers {
			if flags.Changed(number.Flag) {
				*number.Value, changed = values[i], true
			}
		}
		if flags.Changed("microturbulence") {
			settings.Microturbulence, changed = []float64{*micro}, true
		}
		if flags.Changed("allow-grid-endpoint") {
			settings.AllowEndpoint, changed = endpoint, true
		}
		return changed
	}
}
