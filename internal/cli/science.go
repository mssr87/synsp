// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"errors"
	"fmt"
	"math"

	"github.com/mssr87/gofant"
	"github.com/spf13/pflag"
)

type scientificSettings struct {
	Temperature     *float64  `yaml:"temperature_k"`
	LogGravity      *float64  `yaml:"log_g"`
	Metallicity     *float64  `yaml:"atmosphere_metallicity_dex"`
	Abundance       *float64  `yaml:"abundance_offset_dex"`
	Hydrogen        *float64  `yaml:"hydrogen_metallicity_dex"`
	Start           *float64  `yaml:"wavelength_start_angstrom"`
	End             *float64  `yaml:"wavelength_end_angstrom"`
	Step            *float64  `yaml:"wavelength_step_angstrom"`
	Interval        *float64  `yaml:"interval_width_angstrom"`
	Microturbulence []float64 `yaml:"microturbulence_km_s"`
	LogTau          []float64 `yaml:"microturbulence_log_tau"`
	FWHM            *float64  `yaml:"gaussian_fwhm_angstrom"`
	OutputStep      *float64  `yaml:"output_step_angstrom,omitempty"`
	Mu              *float64  `yaml:"disk_position_mu"`
	AllowEndpoint   *bool     `yaml:"allow_grid_endpoint"`
}

type scientificNumber struct {
	flag, key, help string
	value           **float64
	required        bool
}

func (s *scientificSettings) numbers() []scientificNumber {
	return []scientificNumber{
		{"temperature", "temperature_k", "Effective temperature in kelvin", &s.Temperature, true},
		{"log-g", "log_g", "Log10 surface gravity in cgs", &s.LogGravity, true},
		{"metallicity", "atmosphere_metallicity_dex", "Atmosphere grid metallicity [Fe/H] in dex", &s.Metallicity, true},
		{"abundance-offset", "abundance_offset_dex", "Composition abundance offset in dex", &s.Abundance, true},
		{"hydrogen-metallicity", "hydrogen_metallicity_dex", "Hydrogen profile metallicity in dex", &s.Hydrogen, false},
		{"wavelength-start", "wavelength_start_angstrom", "Start wavelength in angstroms", &s.Start, true},
		{"wavelength-end", "wavelength_end_angstrom", "End wavelength in angstroms", &s.End, true},
		{"wavelength-step", "wavelength_step_angstrom", "Wavelength step in angstroms", &s.Step, true},
		{"interval-width", "interval_width_angstrom", "Synthesis interval width in angstroms", &s.Interval, true},
		{"gaussian-fwhm", "gaussian_fwhm_angstrom", "Gaussian FWHM in angstroms (zero disables broadening)", &s.FWHM, false},
		{"output-step", "output_step_angstrom", "Resampled spacing in angstroms (zero keeps the input step)", &s.OutputStep, false},
		{"disk-position-mu", "disk_position_mu", "Disk position direction cosine for specific intensity", &s.Mu, false},
	}
}

func registerScienceFlags(flags *pflag.FlagSet, settings *scientificSettings) func() bool {
	numbers := settings.numbers()
	values := make([]*float64, len(numbers))
	for i, number := range numbers {
		values[i] = flags.Float64(number.flag, 0, number.help)
	}
	micro := flags.Float64("microturbulence", 0, "Uniform microturbulence in km/s")
	endpoint := flags.Bool("allow-grid-endpoint", false, "Allow endpoint selection outside the atmosphere grid")
	return func() bool {
		changed := false
		for i, number := range numbers {
			if flags.Changed(number.flag) {
				*number.value, changed = values[i], true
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

func (s scientificSettings) validate(complete bool) error {
	for _, number := range s.numbers() {
		if *number.value == nil {
			if complete && number.required {
				return fmt.Errorf("settings.%s is required with native settings", number.key)
			}
			continue
		}
		value := **number.value
		if !finite(value) {
			return fmt.Errorf("settings.%s (--%s) must be finite", number.key, number.flag)
		}
		switch number.flag {
		case "temperature", "wavelength-start", "wavelength-end", "wavelength-step", "interval-width":
			if value <= 0 {
				return fmt.Errorf("settings.%s (--%s) must be positive", number.key, number.flag)
			}
		case "gaussian-fwhm", "output-step":
			if value < 0 {
				return fmt.Errorf("settings.%s (--%s) must be nonnegative", number.key, number.flag)
			}
		case "disk-position-mu":
			if value < 0 || value > 1 {
				return errors.New("settings.disk_position_mu (--disk-position-mu) must be in [0, 1]")
			}
		}
	}
	if (complete || s.Microturbulence != nil) && len(s.Microturbulence) == 0 {
		return errors.New("settings.microturbulence_km_s must supply at least one velocity")
	}
	for _, velocity := range s.Microturbulence {
		if !finite(velocity) || velocity < 0 {
			return errors.New("microturbulence velocities must be finite and nonnegative (km/s)")
		}
	}
	if len(s.LogTau) > 0 && len(s.LogTau) != len(s.Microturbulence) {
		return errors.New("settings.microturbulence_log_tau requires one optical depth per velocity")
	}
	for _, depth := range s.LogTau {
		if !finite(depth) {
			return errors.New("settings.microturbulence_log_tau values must be finite")
		}
	}
	if s.Start != nil && s.End != nil && *s.End < *s.Start {
		return errors.New("wavelength end must be at or above wavelength start")
	}
	if s.Step != nil && s.Interval != nil {
		if err := validateIntervalWidth(*s.Step, *s.Interval); err != nil {
			return err
		}
	}
	if s.Start != nil && s.End != nil && s.Step != nil {
		return validateSampleCount(*s.Start, *s.End, *s.Step)
	}
	return nil
}

func (s scientificSettings) apply(o *gofant.RunOptions) {
	set := func(dst, src *float64) {
		if src != nil {
			*dst = *src
		}
	}
	set(&o.Target.TemperatureK, s.Temperature)
	set(&o.Target.LogGravityCGS, s.LogGravity)
	set(&o.Target.FeH, s.Metallicity)
	set(&o.Composition.AbundanceOffsetDex, s.Abundance)
	if s.Hydrogen != nil {
		o.HydrogenMetallicityDex = s.Hydrogen
	}
	set(&o.Span.StartAngstrom, s.Start)
	set(&o.Span.EndAngstrom, s.End)
	set(&o.Span.StepAngstrom, s.Step)
	set(&o.IntervalWidthAngstrom, s.Interval)
	if s.Microturbulence != nil {
		o.MicroturbulenceKMS, o.MicroturbulenceLogTau = s.Microturbulence, s.LogTau
	}
	if s.FWHM != nil || s.OutputStep != nil {
		var broadening gofant.Broadening
		if o.Broadening != nil {
			broadening = *o.Broadening
		}
		set(&broadening.FWHMAngstrom, s.FWHM)
		set(&broadening.StepAngstrom, s.OutputStep)
		if broadening == (gofant.Broadening{}) {
			o.Broadening = nil
		} else {
			o.Broadening = &broadening
		}
	}
	if s.Mu != nil {
		o.Flux.UseDiskPosition, o.Flux.Mu = true, *s.Mu
	}
	if s.AllowEndpoint != nil {
		o.Atmosphere.AllowOutside = *s.AllowEndpoint
	}
}

func validateNativeRange(o gofant.RunOptions) error {
	span := o.Span
	if err := validateSampleCount(span.StartAngstrom, span.EndAngstrom, span.StepAngstrom); err != nil {
		return err
	}
	if o.Broadening != nil && o.Broadening.StepAngstrom != 0 {
		if err := validateSampleCount(span.StartAngstrom, span.EndAngstrom, o.Broadening.StepAngstrom); err != nil {
			return fmt.Errorf("resampled output: %w", err)
		}
	}
	if err := validateIntervalWidth(span.StepAngstrom, o.IntervalWidthAngstrom); err != nil {
		return err
	}
	// Match the interval-count limit enforced by GoFANT's PFANT scheduler.
	firstEnd := span.StartAngstrom + o.IntervalWidthAngstrom
	if (span.EndAngstrom-span.StartAngstrom)/o.IntervalWidthAngstrom > 25000 ||
		firstEnd <= span.StartAngstrom || !finite(firstEnd) {
		return errors.New("synthesis span exceeds the 25000 interval limit or interval width is too small to advance")
	}
	return nil
}

func validateSampleCount(start, end, step float64) error {
	if !finite(start) || !finite(end) || !finite(step) || start <= 0 || end < start || step <= 0 || end+step <= end || !finite(end+step) {
		return errors.New("wavelength range requires a positive start and step, with end at or above start")
	}
	const maxSamples = 1_000_000
	if (end-start)/step+2 > maxSamples { // Include GoFANT's final guard sample.
		return fmt.Errorf("wavelength range exceeds the %d sample limit (including the final guard sample)", maxSamples)
	}
	return nil
}

func validateIntervalWidth(step, width float64) error {
	samples := width / step
	// Match the public synthesis runner's PFANT interval geometry check.
	if !finite(samples) || samples < 1 || math.Abs(samples-math.Round(samples)) > float64(float32(1e-10)) {
		return errors.New("interval width must be a positive multiple of the wavelength step")
	}
	return nil
}

func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
