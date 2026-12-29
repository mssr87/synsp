// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type wizardStage int

const (
	wizardStart wizardStage = iota
	wizardSource
	wizardDatasetChoice
	wizardDatasets
	wizardAtmosphere
	wizardComposition
	wizardWavelength
	wizardPost
	wizardReview
	wizardFilename
	wizardPreview
	wizardConfirm
)

var wizardTitles = [...]string{
	"Starting point", "Starting point", "Datasets", "Datasets", "Atmosphere", "Composition",
	"Wavelength sampling", "Post-processing", "Review", "Save", "Preview", "Replace configuration",
}

type wizardCatalogResult struct {
	catalog datasetCatalog
	err     error
}

type wizardSourceResult struct {
	config     synthConfig
	resolution datasetResolution
	selection  initSelection
	err        error
}

type initWizard struct {
	ctx                  context.Context
	service              configInitializer
	stage                wizardStage
	form                 *huh.Form
	viewport             viewport.Model
	spinner              spinner.Model
	width, height        int
	catalog              datasetCatalog
	catalogReady         bool
	requested, loaded    initSelection
	loading              bool
	waiting              bool
	kind, example, input string
	usePresetDatasets    bool
	advanced, endpoint   bool
	config               synthConfig
	pins                 map[string]resolvedArtifact
	choices, paths       map[string]*string
	numbers              map[string]*string
	velocities, depths   string
	filename             string
	problem              string
	preview              []byte
	force, save          bool
}

func runInitWizard(ctx context.Context, service configInitializer, selection initSelection, out string, in io.Reader, stdout io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	model := newInitWizard(ctx, service, selection, out)
	program := tea.NewProgram(model, tea.WithInput(in), tea.WithOutput(stdout), tea.WithContext(ctx))
	if _, err := program.Run(); err != nil {
		return err
	}
	if !model.save {
		return nil
	}
	if err := writeInitializedConfig(ctx, stdout, model.filename, model.preview, model.force); err != nil {
		return err
	}
	_, err := fmt.Fprintf(stdout, "Wrote %s\n", model.filename)
	return err
}

func newInitWizard(ctx context.Context, service configInitializer, selection initSelection, out string) *initWizard {
	if out == "" {
		out = "experiment.yaml"
	}
	return &initWizard{
		ctx: ctx, service: service, requested: selection, filename: out, width: 80, height: 24,
		kind: "preset", usePresetDatasets: true, spinner: spinner.New(spinner.WithSpinner(spinner.Dot)), viewport: viewport.New(),
	}
}

func (m *initWizard) Init() tea.Cmd {
	service, ctx := m.service, m.ctx
	catalog := func() tea.Msg {
		data, err := service.catalog(ctx)
		return wizardCatalogResult{data, err}
	}
	if m.requested.preset != "" {
		m.waiting = true
		return tea.Batch(catalog, m.spinner.Tick)
	}
	if m.requested.inputDir != "" {
		m.kind, m.input = "import", m.requested.inputDir
		return tea.Batch(catalog, m.loadSource(m.requested))
	}
	return tea.Batch(catalog, m.enter(wizardStart))
}

func (m *initWizard) loadSource(selection initSelection) tea.Cmd {
	if m.numbers != nil && m.loaded == selection {
		return m.enter(wizardDatasetChoice)
	}
	m.loading, m.form = true, nil
	ctx, service, catalog := m.ctx, m.service, m.catalog
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		config, resolution, err := service.prepare(ctx, selection, catalog)
		return wizardSourceResult{config, resolution, selection, err}
	})
}

func (m *initWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case wizardCatalogResult:
		m.catalog, m.catalogReady = msg.catalog, true
		if msg.err != nil {
			m.catalog.Notice = msg.err.Error()
		}
		if m.waiting {
			m.waiting = false
			if m.stage == wizardDatasets {
				return m, m.enter(wizardDatasets)
			}
			if m.requested.preset != "" {
				m.example = "examples/" + strings.TrimPrefix(m.requested.preset, "examples/") + "@" + m.requested.version
				return m, m.loadSource(m.requested)
			}
			return m, m.enter(wizardSource)
		}
		return m, nil
	case wizardSourceResult:
		m.loading = false
		if msg.err != nil {
			m.problem = msg.err.Error()
			return m, m.enter(wizardSource)
		}
		m.acceptSource(msg)
		return m, m.enter(wizardDatasetChoice)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.form != nil {
			m.form.WithWidth(m.formWidth()).WithHeight(max(4, m.height-6))
		}
		if m.stage == wizardReview || m.stage == wizardPreview {
			m.refreshPreview()
		}
		return m, nil
	case spinner.TickMsg:
		if m.loading || m.waiting {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc", "ctrl+c":
			return m, tea.Quit
		case "ctrl+b":
			if !m.loading && !m.waiting {
				return m, m.back()
			}
			return m, nil
		case "enter":
			if m.stage == wizardReview || m.stage == wizardPreview {
				return m, m.advance()
			}
		}
	}
	if m.form != nil {
		_, cmd := m.form.Update(msg)
		if m.form.State == huh.StateCompleted {
			return m, m.advance()
		}
		return m, cmd
	}
	if m.stage == wizardReview || m.stage == wizardPreview {
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *initWizard) acceptSource(result wizardSourceResult) {
	m.config, m.loaded = result.config, result.selection
	m.usePresetDatasets = m.config.Preset != "" || m.config.InputDir != ""
	m.pins = make(map[string]resolvedArtifact)
	if m.config.Preset != "" {
		preset, err := result.resolution.preset()
		if err == nil {
			m.pins = preset.Files
		}
	}
	m.numbers = make(map[string]*string)
	for _, number := range result.config.Settings.numbers() {
		text := ""
		if *number.value != nil {
			text = formatWizardNumber(**number.value)
		}
		m.numbers[number.key] = &text
	}
	m.velocities, m.depths = formatWizardList(result.config.Settings.Microturbulence), formatWizardList(result.config.Settings.LogTau)
	m.choices, m.paths = make(map[string]*string), make(map[string]*string)
	for _, role := range configDatasetRoles {
		pin := ""
		m.choices[role.name], m.paths[role.name] = &pin, new(string)
	}
	m.advanced, m.endpoint, m.problem = false, false, ""
}

func (m *initWizard) advance() tea.Cmd {
	m.problem = ""
	switch m.stage {
	case wizardStart:
		if m.kind == "custom" {
			return m.loadSource(initSelection{})
		}
		if m.kind == "preset" && !m.catalogReady {
			m.waiting, m.form = true, nil
			return m.spinner.Tick
		}
		return m.enter(wizardSource)
	case wizardSource:
		if m.kind == "import" {
			return m.loadSource(initSelection{inputDir: strings.TrimSpace(m.input)})
		}
		id, err := parseDatasetSelector(m.example, "")
		if err != nil || id.Version == "" {
			m.problem = "Select a published example and version, or go back to choose a custom or PFANT setup."
			return m.enter(wizardSource)
		}
		return m.loadSource(initSelection{preset: strings.TrimPrefix(id.Key, "examples/"), version: id.Version})
	case wizardDatasetChoice:
		if m.usePresetDatasets {
			return m.enter(wizardAtmosphere)
		}
		if !m.catalogReady {
			m.waiting, m.form, m.stage = true, nil, wizardDatasets
			return m.spinner.Tick
		}
		return m.enter(wizardDatasets)
	case wizardDatasets:
		if _, err := m.datasetSelection(); err != nil {
			m.problem = err.Error()
			return m.enter(wizardDatasets)
		}
		return m.enter(wizardAtmosphere)
	case wizardWavelength:
		var span scientificSettings
		for _, number := range span.numbers() {
			switch number.key {
			case "wavelength_start_angstrom", "wavelength_end_angstrom", "wavelength_step_angstrom", "interval_width_angstrom":
				*number.value, _ = parseWizardNumber(*m.numbers[number.key], true)
			}
		}
		if err := span.validate(false); err != nil {
			m.problem = err.Error()
			return m.enter(wizardWavelength)
		}
		return m.enter(wizardPost)
	case wizardPost:
		config, err := m.buildConfig()
		if err == nil {
			_, err = renderInitializedConfig(config, m.filename, false)
		}
		if err != nil {
			m.problem = err.Error()
			return m.enter(wizardPost)
		}
		return m.enter(wizardReview)
	case wizardReview:
		return m.enter(wizardFilename)
	case wizardFilename:
		path, err := filepath.Abs(strings.TrimSpace(m.filename))
		if err == nil {
			canonical, err := m.buildConfig()
			if err == nil {
				m.preview, err = renderInitializedConfig(canonical, path, false)
			}
			if err == nil {
				m.filename = path
				return m.enter(wizardPreview)
			}
			m.problem = err.Error()
		} else {
			m.problem = err.Error()
		}
		return m.enter(wizardFilename)
	case wizardPreview:
		err := initDestinationAvailable(m.filename, false)
		if errors.Is(err, fs.ErrExist) {
			m.force = false
			return m.enter(wizardConfirm)
		}
		if err != nil {
			m.problem = err.Error()
			return m.enter(wizardFilename)
		}
		m.force, m.save = false, true
		return tea.Quit
	case wizardConfirm:
		if !m.force {
			return m.enter(wizardFilename)
		}
		m.save = true
		return tea.Quit
	default:
		return m.enter(m.stage + 1)
	}
}

func (m *initWizard) back() tea.Cmd {
	m.problem = ""
	switch m.stage {
	case wizardStart:
		return nil
	case wizardDatasetChoice:
		if m.kind == "custom" {
			return m.enter(wizardStart)
		}
	case wizardAtmosphere:
		if m.usePresetDatasets {
			return m.enter(wizardDatasetChoice)
		}
	case wizardConfirm:
		return m.enter(wizardFilename)
	}
	return m.enter(m.stage - 1)
}

func (m *initWizard) datasetSelection() (synthConfig, error) {
	config := m.config
	config.Inputs, config.Datasets = make(map[string]string), make(map[string]string)
	if !m.usePresetDatasets {
		// Explicit files are normalized for either a filename or stdout.
		for _, role := range configDatasetRoles {
			switch value := *m.choices[role.name]; value {
			case "":
			case "path":
				path := strings.TrimSpace(*m.paths[role.name])
				if path == "" {
					return config, fmt.Errorf("%s requires a path or URL", role.label)
				}
				if !isHTTP(path) {
					var err error
					path, err = filepath.Abs(path)
					if err != nil {
						return config, err
					}
				}
				config.Inputs[role.name] = path
			default:
				config.Datasets[role.name] = value
			}
		}
	}
	req := request{workers: 1, out: "results", overrides: make(map[string]string), version: defaultPresetVersion}
	if err := req.applyConfig(config, ".", synthFileOptions, false); err != nil {
		return config, err
	}
	return config, req.validate(synthFileOptions)
}

func (m *initWizard) buildConfig() (synthConfig, error) {
	config, err := m.datasetSelection()
	if err != nil {
		return config, err
	}
	settings := scientificSettings{}
	for _, number := range settings.numbers() {
		value, err := parseWizardNumber(*m.numbers[number.key], number.required)
		if err != nil {
			return config, fmt.Errorf("%s: %w", number.key, err)
		}
		*number.value = value
	}
	settings.Microturbulence, err = parseWizardList(m.velocities)
	if err != nil {
		return config, fmt.Errorf("microturbulence: %w", err)
	}
	settings.LogTau, err = parseWizardList(m.depths)
	if err != nil {
		return config, fmt.Errorf("microturbulence optical depths: %w", err)
	}
	if m.endpoint {
		settings.AllowEndpoint = &m.endpoint
	}
	config.Settings = &settings
	return config, validateInitializedConfig(config)
}

func (m *initWizard) formWidth() int { return max(10, min(92, m.width-2)) }

func (m *initWizard) refreshPreview() {
	var data []byte
	if m.stage == wizardPreview {
		data = m.preview
	} else if config, err := m.buildConfig(); err == nil {
		data, _ = renderInitializedConfig(config, m.filename, false)
	}
	m.viewport.SetWidth(m.formWidth())
	m.viewport.SetHeight(max(3, m.height-6))
	label := "Settings and input selections passed validation."
	if m.catalog.Notice != "" {
		label += "\n" + datasetNotice(m.catalog.Notice)
	}
	if m.stage == wizardReview {
		label += "\n" + m.requirements()
	}
	m.viewport.SetContent(ansi.Wrap(label+"\n\n"+string(data), m.formWidth(), "/"))
}

func (m *initWizard) View() tea.View {
	title := datasetHeading.Render("SynSP init  ·  " + wizardTitles[m.stage])
	var body string
	help := "Ctrl+B previous stage   Esc cancel"
	switch {
	case m.loading || m.waiting:
		body = m.spinner.View() + " Reading configuration sources"
	case m.form != nil:
		body = m.form.View()
	case m.stage == wizardReview || m.stage == wizardPreview:
		body = m.viewport.View()
		if m.stage == wizardReview {
			help = "↑↓ scroll   Enter choose filename   " + help
		} else {
			help = "↑↓ scroll   Enter save   " + help
		}
	}
	problem := ""
	if m.problem != "" {
		problem = "\n" + datasetError.Render(ansi.Truncate(datasetNotice(m.problem), max(1, m.width-2), "…"))
	}
	view := tea.NewView(lipgloss.NewStyle().Padding(0, 1).Render(title + "\n\n" + body + problem + "\n" + ansi.Truncate(help, max(1, m.width-2), "…")))
	view.AltScreen = true
	return view
}

func formatWizardNumber(n float64) string { return strconv.FormatFloat(n, 'g', -1, 64) }

func formatWizardList(numbers []float64) string {
	parts := make([]string, len(numbers))
	for j, number := range numbers {
		parts[j] = formatWizardNumber(number)
	}
	return strings.Join(parts, ", ")
}

func parseWizardNumber(text string, required bool) (*float64, error) {
	if strings.TrimSpace(text) == "" {
		if required {
			return nil, errors.New("enter a value")
		}
		return nil, nil
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || !finite(value) {
		return nil, errors.New("enter a finite number")
	}
	return &value, nil
}

func parseWizardList(text string) ([]float64, error) {
	var values []float64
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		n, err := parseWizardNumber(part, true)
		if err != nil {
			return nil, err
		}
		values = append(values, *n)
	}
	return values, nil
}
