// SPDX-License-Identifier: GPL-3.0-or-later

package configwizard

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/tui"
)

func (m *initWizard) enter(stage wizardStage) tea.Cmd {
	m.stage, m.form = stage, nil
	var groups []*huh.Group
	switch stage {
	case wizardStart:
		groups = []*huh.Group{huh.NewGroup(huh.NewSelect[string]().Title("Choose how to start").
			Options(huh.NewOption("Published example", "preset"), huh.NewOption("Custom experiment", "custom"),
				huh.NewOption("Import PFANT main.dat", "import")).Value(&m.kind))}
	case wizardSource:
		if m.kind == "import" {
			groups = []*huh.Group{huh.NewGroup(huh.NewInput().Title("PFANT input directory").
				Description("Required. SynSP reads the settings from main.dat.").Value(&m.input).Validate(wizardPath))}
		} else {
			options := make([]huh.Option[string], 0)
			for _, row := range m.catalog.Items {
				if strings.HasPrefix(row.Key, "examples/") && row.Problem == "" {
					options = append(options, huh.NewOption(wizardDatasetLabel(row), row.ID.String()))
				}
			}
			if len(options) == 0 {
				groups = []*huh.Group{huh.NewGroup(huh.NewInput().Title("Example ID and version").
					Description("For a saved setup, enter examples/NAME@VERSION. Ctrl+B chooses another starting point.").
					Value(&m.example).Validate(wizardPath))}
			} else {
				groups = []*huh.Group{huh.NewGroup(huh.NewSelect[string]().Title("Select an example and exact version").
					Description("Press / to filter.").Options(options...).Height(8).Value(&m.example))}
			}
		}
	case wizardDatasetChoice:
		switch {
		case m.config.InputDir != "":
			groups = []*huh.Group{huh.NewGroup(huh.NewNote().Title("Use the imported PFANT data directory").
				Description(tui.Text(m.config.InputDir)).Next(true))}
		case m.config.Preset != "":
			groups = []*huh.Group{huh.NewGroup(huh.NewConfirm().Title("Use the preset’s pinned datasets?").
				Description(m.requirements()).Affirmative("Keep pins").Negative("Customize").Value(&m.usePresetDatasets))}
		default:
			groups = []*huh.Group{huh.NewGroup(huh.NewNote().Title("Choose datasets for this experiment").
				Description("Select an exact published version, or use a local path or HTTP(S) URL for each input.").
				Next(true))}
		}
	case wizardDatasets:
		groups = m.datasetGroups()
	case wizardAtmosphere:
		groups = []*huh.Group{huh.NewGroup(m.numberField("temperature_k"), m.numberField("log_g"), m.numberField("atmosphere_metallicity_dex"))}
	case wizardComposition:
		groups = []*huh.Group{huh.NewGroup(m.numberField("abundance_offset_dex"),
			huh.NewInput().Title("Microturbulence (km/s)").Description("Required. Enter one uniform velocity, or comma-separated velocities.").
				Value(&m.velocities).Validate(validateWizardVelocities))}
	case wizardWavelength:
		groups = []*huh.Group{huh.NewGroup(m.numberField("wavelength_start_angstrom"), m.numberField("wavelength_end_angstrom"),
			m.numberField("wavelength_step_angstrom"), m.numberField("interval_width_angstrom"))}
	case wizardPost:
		groups = []*huh.Group{
			huh.NewGroup(m.numberField("gaussian_fwhm_angstrom"), m.numberField("output_step_angstrom"),
				huh.NewConfirm().Title("Edit advanced scientific controls?").Affirmative("Show").Negative("Keep current").Value(&m.advanced)),
			huh.NewGroup(m.numberField("hydrogen_metallicity_dex"), m.numberField("disk_position_mu"),
				huh.NewInput().Title("Microturbulence optical depths (log tau)").Description("Optional. Enter one comma-separated depth per velocity.").
					Value(&m.depths).Validate(func(text string) error { _, err := parseWizardList(text); return err }),
				huh.NewConfirm().Title("Allow endpoint selection outside the grid?").Value(&m.endpoint),
			).WithHideFunc(func() bool { return !m.advanced }),
		}
	case wizardReview, wizardPreview:
		m.refreshPreview()
		m.viewport.GotoTop()
		return nil
	case wizardFilename:
		groups = []*huh.Group{huh.NewGroup(huh.NewInput().Title("Experiment file path").Value(&m.filename).Validate(func(path string) error {
			if strings.TrimSpace(path) == "-" {
				return errors.New("enter an experiment file path")
			}
			return wizardPath(path)
		}))}
	case wizardConfirm:
		groups = []*huh.Group{huh.NewGroup(huh.NewConfirm().Title("Replace " + tui.Text(m.filename) + "?").
			Affirmative("Replace").Negative("Go back").Value(&m.force))}
	}
	m.form = huh.NewForm(groups...).WithWidth(m.formWidth()).WithHeight(max(4, m.height-6))
	return m.form.Init()
}

func (m *initWizard) datasetGroups() []*huh.Group {
	var groups []*huh.Group
	for _, role := range synthesis.DatasetRoles() {
		pin := m.pins[role.Filename]
		options := []huh.Option[string]{huh.NewOption("Enter a path or URL", "path")}
		switch {
		case pin.Key != "":
			options = append([]huh.Option[string]{huh.NewOption("Preset · "+m.pinLabel(pin.ID), "")}, options...)
		case role.Name == "dissociation":
			options = append([]huh.Option[string]{huh.NewOption("PFANT fallback with explicit abundances", "")}, options...)
		}
		for _, row := range m.catalog.Items {
			if synthesis.DatasetFitsRole(role.Name, row.Key) && row.Problem == "" {
				options = append(options, huh.NewOption(wizardDatasetLabel(row), row.ID.String()))
			}
		}
		choice, path := m.choices[role.Name], m.paths[role.Name]
		if *choice == "" && options[0].Value != "" {
			*choice = options[0].Value
		}
		groups = append(groups, huh.NewGroup(huh.NewSelect[string]().Title(role.Label).
			Description("Select a version or provide your own file. Press / to filter.").
			Options(options...).Height(7).Value(choice)),
			huh.NewGroup(huh.NewInput().Title(role.Label+" path or URL").Value(path).Validate(wizardPath)).
				WithHideFunc(func() bool { return *choice != "path" }))
	}
	return groups
}

func (m *initWizard) numberField(name string) *huh.Input {
	var settings synthesis.Settings
	for _, number := range settings.Numbers() {
		if number.Key != name {
			continue
		}
		label := "Optional."
		if number.Required {
			label = "Required."
		}
		return huh.NewInput().Title(number.Help).Description(label).Value(m.numbers[name]).Validate(func(text string) error {
			value, err := parseWizardNumber(text, number.Required)
			if err != nil {
				return err
			}
			*number.Value = value
			return settings.Validate(false)
		})
	}
	return huh.NewInput().Title(name).Value(m.numbers[name])
}

func wizardPath(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("enter a path")
	}
	return nil
}

func validateWizardVelocities(text string) error {
	values, err := parseWizardList(text)
	if err != nil {
		return err
	}
	if len(values) == 0 {
		return errors.New("enter at least one velocity")
	}
	return (synthesis.Settings{Microturbulence: values}).Validate(false)
}

func wizardDatasetLabel(row datasets.Info) string {
	status := string(row.Status)
	if row.Range && row.Remote && row.Status != datasets.Cached {
		status += ", range access"
	}
	return tui.Text(row.ID.String()) + " · " + status
}

func (m *initWizard) pinLabel(id datasets.ID) string {
	for _, row := range m.catalog.Items {
		if row.ID == id {
			return wizardDatasetLabel(row)
		}
	}
	return tui.Text(id.String()) + " · cache status unknown"
}

func (m *initWizard) requirements() string {
	if m.config.InputDir != "" {
		return "PFANT datasets in " + tui.Text(m.config.InputDir)
	}
	var lines []string
	for _, role := range synthesis.DatasetRoles() {
		if !m.usePresetDatasets {
			switch value := *m.choices[role.Name]; value {
			case "path":
				lines = append(lines, role.Label+" · "+tui.Text(*m.paths[role.Name]))
				continue
			case "":
			default:
				id, _ := datasets.ParseSelector(value, "")
				lines = append(lines, m.pinLabel(id))
				continue
			}
		}
		if pin := m.pins[role.Filename]; pin.Key != "" {
			lines = append(lines, m.pinLabel(pin.ID))
		}
	}
	return fmt.Sprintf("Dataset requirements\n%s", strings.Join(lines, "\n"))
}
