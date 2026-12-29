// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

func (m *initWizard) enter(stage wizardStage) tea.Cmd {
	m.stage, m.form = stage, nil
	var groups []*huh.Group
	switch stage {
	case wizardStart:
		groups = []*huh.Group{huh.NewGroup(huh.NewSelect[string]().Title("Choose how to start").
			Options(huh.NewOption("Published example", "preset"), huh.NewOption("Custom configuration", "custom"),
				huh.NewOption("Import PFANT main.dat", "import")).Value(&m.kind))}
	case wizardSource:
		if m.kind == "import" {
			groups = []*huh.Group{huh.NewGroup(huh.NewInput().Title("PFANT input directory").
				Description("Required. SynSP reads the settings from main.dat.").Value(&m.input).Validate(wizardPath))}
		} else {
			options := make([]huh.Option[string], 0)
			for _, row := range m.catalog.Items {
				if strings.HasPrefix(row.Key, "examples/") && row.Problem == "" {
					options = append(options, huh.NewOption(wizardDatasetLabel(row), row.datasetID.String()))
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
				Description(terminalText(m.config.InputDir)).Next(true))}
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
		groups = []*huh.Group{huh.NewGroup(huh.NewInput().Title("YAML output filename").Value(&m.filename).Validate(func(path string) error {
			if strings.TrimSpace(path) == "-" {
				return errors.New("enter a filename")
			}
			return wizardPath(path)
		}))}
	case wizardConfirm:
		groups = []*huh.Group{huh.NewGroup(huh.NewConfirm().Title("Replace " + terminalText(m.filename) + "?").
			Affirmative("Replace").Negative("Go back").Value(&m.force))}
	}
	m.form = huh.NewForm(groups...).WithWidth(m.formWidth()).WithHeight(max(4, m.height-6))
	return m.form.Init()
}

func (m *initWizard) datasetGroups() []*huh.Group {
	var groups []*huh.Group
	for _, role := range configDatasetRoles {
		pin := m.pins[role.filename]
		options := []huh.Option[string]{huh.NewOption("Enter a path or URL", "path")}
		switch {
		case pin.Key != "":
			options = append([]huh.Option[string]{huh.NewOption("Preset · "+m.pinLabel(pin.datasetID), "")}, options...)
		case role.name == "dissociation":
			options = append([]huh.Option[string]{huh.NewOption("PFANT fallback with explicit abundances", "")}, options...)
		}
		for _, row := range m.catalog.Items {
			if datasetFitsRole(role.name, row.Key) && row.Problem == "" {
				options = append(options, huh.NewOption(wizardDatasetLabel(row), row.datasetID.String()))
			}
		}
		choice, path := m.choices[role.name], m.paths[role.name]
		if *choice == "" && options[0].Value != "" {
			*choice = options[0].Value
		}
		groups = append(groups, huh.NewGroup(huh.NewSelect[string]().Title(role.label).
			Description("Select a version or provide your own file. Press / to filter.").
			Options(options...).Height(7).Value(choice)),
			huh.NewGroup(huh.NewInput().Title(role.label+" path or URL").Value(path).Validate(wizardPath)).
				WithHideFunc(func() bool { return *choice != "path" }))
	}
	return groups
}

func (m *initWizard) numberField(name string) *huh.Input {
	var settings scientificSettings
	for _, number := range settings.numbers() {
		if number.key != name {
			continue
		}
		label := "Optional."
		if number.required {
			label = "Required."
		}
		return huh.NewInput().Title(number.help).Description(label).Value(m.numbers[name]).Validate(func(text string) error {
			value, err := parseWizardNumber(text, number.required)
			if err != nil {
				return err
			}
			*number.value = value
			return settings.validate(false)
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
	return (scientificSettings{Microturbulence: values}).validate(false)
}

func wizardDatasetLabel(row datasetInfo) string {
	status := string(row.Status)
	if row.Range && row.Remote && row.Status != datasetCached {
		status += ", range access"
	}
	return terminalText(row.datasetID.String()) + " · " + status
}

func (m *initWizard) pinLabel(id datasetID) string {
	for _, row := range m.catalog.Items {
		if row.datasetID == id {
			return wizardDatasetLabel(row)
		}
	}
	return terminalText(id.String()) + " · cache status unknown"
}

func (m *initWizard) requirements() string {
	if m.config.InputDir != "" {
		return "PFANT datasets in " + terminalText(m.config.InputDir)
	}
	var lines []string
	for _, role := range configDatasetRoles {
		if !m.usePresetDatasets {
			switch value := *m.choices[role.name]; value {
			case "path":
				lines = append(lines, role.label+" · "+terminalText(*m.paths[role.name]))
				continue
			case "":
			default:
				id, _ := parseDatasetSelector(value, "")
				lines = append(lines, m.pinLabel(id))
				continue
			}
		}
		if pin := m.pins[role.filename]; pin.Key != "" {
			lines = append(lines, m.pinLabel(pin.datasetID))
		}
	}
	return fmt.Sprintf("Dataset requirements\n%s", strings.Join(lines, "\n"))
}
