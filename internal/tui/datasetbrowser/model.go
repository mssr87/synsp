// SPDX-License-Identifier: GPL-3.0-or-later

package datasetbrowser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/mssr87/synsp/internal/datasets"
)

type Service interface {
	Browse(context.Context, datasets.Catalog, bool) (datasets.Catalog, error)
	Perform(context.Context, datasets.ID, datasets.Action, func(datasets.Transfer)) (datasets.OperationResult, error)
}

type datasetTask struct {
	action  datasets.Action
	id      datasets.ID
	refresh bool
}

type datasetJob struct {
	cancel   context.CancelFunc
	progress chan datasets.Transfer
	done     chan struct{}
	result   datasetJobResult
}

type datasetJobResult struct {
	job     *datasetJob
	catalog datasets.Catalog
	status  string
	err     error
}

type datasetJobProgress struct {
	job      *datasetJob
	transfer datasets.Transfer
}

func (j *datasetJob) listen() tea.Cmd {
	return func() tea.Msg {
		select {
		case <-j.done:
			return j.result
		case update := <-j.progress:
			return datasetJobProgress{j, update}
		}
	}
}

type datasetTUI struct {
	ctx           context.Context
	service       Service
	catalog       datasets.Catalog
	list          list.Model
	detail        viewport.Model
	spinner       spinner.Model
	progress      progress.Model
	width, height int
	detailFocused bool
	detailID      datasets.ID
	category      string
	availability  datasets.Availability
	job           *datasetJob
	task, retry   datasetTask
	hasRetry      bool
	quitting      bool
	canceling     bool
	pendingRemove datasets.ID
	transfer      datasets.Transfer
	status        string
	statusError   bool
}

func Run(ctx context.Context, manager Service, input io.Reader, output io.Writer) error {
	model := newDatasetTUI(ctx, manager)
	program := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output))
	_, err := program.Run()
	// On an external interrupt, finish cache cleanup before the CLI exits.
	if model.job != nil {
		model.job.cancel()
		<-model.job.done
	}
	return err
}

func newDatasetTUI(ctx context.Context, service Service) *datasetTUI {
	items := list.New(nil, datasetDelegate{}, 60, 12)
	items.DisableQuitKeybindings()
	items.SetShowTitle(false)
	items.SetShowHelp(false)
	items.SetStatusBarItemName("dataset version", "dataset versions")
	return &datasetTUI{
		ctx: ctx, service: service, list: items, detail: viewport.New(),
		spinner: spinner.New(spinner.WithSpinner(spinner.Dot)), progress: progress.New(),
		width: 80, height: 24,
	}
}

func (m *datasetTUI) Init() tea.Cmd {
	return m.start(datasetTask{refresh: true})
}

func (m *datasetTUI) start(task datasetTask) tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	job := &datasetJob{cancel: cancel, progress: make(chan datasets.Transfer, 1), done: make(chan struct{})}
	previous := m.catalog
	m.job, m.task, m.transfer = job, task, datasets.Transfer{}
	m.status, m.statusError, m.canceling = "", false, false
	go func() {
		defer close(job.done)
		defer cancel()
		result := datasetJobResult{job: job, catalog: previous}
		if task.refresh {
			result.catalog, result.err = m.service.Browse(ctx, previous, true)
		} else {
			operation, err := m.service.Perform(ctx, task.id, task.action, func(update datasets.Transfer) {
				// Keep the newest update without making HTTP reads wait for the screen.
				select {
				case <-job.progress:
				default:
				}
				job.progress <- update
			})
			result.err = err
			if err == nil {
				result.status = operationStatus(task.action, operation)
			}
			if m.ctx.Err() == nil {
				catalog, err := m.service.Browse(m.ctx, previous, false)
				result.catalog = catalog
				if err != nil {
					result.catalog.Notice = "Could not refresh cache status. Press r to retry. " + err.Error()
				}
			}
		}
		job.result = result
	}()
	return tea.Batch(job.listen(), m.spinner.Tick)
}

func (m *datasetTUI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
		return m, nil
	case datasetJobProgress:
		if msg.job == m.job {
			m.transfer = msg.transfer
			return m, msg.job.listen()
		}
		return m, nil
	case datasetJobResult:
		if msg.job == m.job {
			return m, m.finish(msg)
		}
		return m, nil
	case spinner.TickMsg:
		if m.job != nil {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		return m, nil
	case tea.KeyPressMsg:
		return m, m.key(msg)
	}
	return m, m.updateList(msg)
}

func (m *datasetTUI) finish(msg datasetJobResult) tea.Cmd {
	m.job, m.canceling = nil, false
	if m.quitting {
		return tea.Quit
	}
	m.catalog = msg.catalog
	m.retry = m.task
	m.hasRetry = msg.err != nil
	switch {
	case errors.Is(msg.err, context.Canceled):
		m.status = "Canceled. Press R to try again."
	case msg.err != nil:
		m.status, m.statusError = msg.err.Error()+" Press R to retry.", true
	case m.task.action == datasets.Pull:
		m.status = "Downloaded and verified " + m.task.id.String()
	case m.task.action == datasets.Verify:
		m.status = "Verified " + m.task.id.String()
	default:
		m.status = msg.status
	}
	return m.rebuildList()
}

func (m *datasetTUI) key(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if key == "ctrl+c" || (key == "q" && !m.list.SettingFilter() && m.pendingRemove == (datasets.ID{})) {
		if m.job != nil {
			m.quitting, m.canceling = true, true
			m.job.cancel()
			return nil
		}
		return tea.Quit
	}
	if m.pendingRemove != (datasets.ID{}) {
		id := m.pendingRemove
		switch key {
		case "y":
			m.pendingRemove = datasets.ID{}
			return m.start(datasetTask{action: datasets.Remove, id: id})
		case "n", "esc", "enter":
			m.pendingRemove = datasets.ID{}
		}
		return nil
	}
	if key == "esc" && m.job != nil {
		m.job.cancel()
		m.canceling = true
		return nil
	}
	if m.list.SettingFilter() {
		return m.updateList(msg)
	}
	switch key {
	case "tab", "enter":
		if _, ok := m.selected(); ok {
			m.detailFocused = !m.detailFocused
		}
		return nil
	case "esc":
		if m.detailFocused {
			m.detailFocused = false
			return nil
		}
	case "/":
		m.detailFocused = false
	case "c":
		categories := []string{""}
		for _, item := range m.catalog.Items {
			if !slices.Contains(categories, item.Category) {
				categories = append(categories, item.Category)
			}
		}
		slices.Sort(categories)
		m.category = categories[(slices.Index(categories, m.category)+1)%len(categories)]
		return m.rebuildList()
	case "s":
		statuses := []datasets.Availability{"", datasets.Cached, datasets.Partial, datasets.Remote, datasets.Unavailable}
		m.availability = statuses[(slices.Index(statuses, m.availability)+1)%len(statuses)]
		return m.rebuildList()
	case "[", "]":
		m.stepVersion(key == "]")
		return nil
	case "r", "R", "d", "v", "x":
		if m.job == nil {
			return m.action(key)
		}
		return nil
	}
	if m.detailFocused {
		var cmd tea.Cmd
		m.detail, cmd = m.detail.Update(msg)
		return cmd
	}
	return m.updateList(msg)
}

func (m *datasetTUI) action(key string) tea.Cmd {
	switch key {
	case "r":
		return m.start(datasetTask{refresh: true})
	case "R":
		if m.hasRetry {
			if m.retry.action == datasets.Remove {
				m.pendingRemove = m.retry.id
				return nil
			}
			return m.start(m.retry)
		}
		return nil
	}
	item, ok := m.selected()
	if !ok {
		return nil
	}
	switch key {
	case "d":
		if !item.Remote {
			m.status, m.statusError = "Download unavailable. Press r to refresh the manifest.", true
			return nil
		}
		return m.start(datasetTask{action: datasets.Pull, id: item.ID})
	case "v":
		return m.start(datasetTask{action: datasets.Verify, id: item.ID})
	case "x":
		if !item.Tracked {
			m.status, m.statusError = "This version has no saved resolution to remove. Shared dependencies are removed with their saved collections.", true
		} else {
			m.pendingRemove = item.ID
		}
	}
	return nil
}

func (m *datasetTUI) selected() (datasets.Info, bool) {
	item, ok := m.list.SelectedItem().(datasetListItem)
	return item.Info, ok
}

func (m *datasetTUI) rebuildList() tea.Cmd {
	previous, _ := m.selected()
	matches := make([]list.Item, 0, len(m.catalog.Items))
	for _, item := range m.catalog.Items {
		if (m.category == "" || item.Category == m.category) && (m.availability == "" || item.Status == m.availability) {
			matches = append(matches, datasetListItem{item})
		}
	}
	slices.SortFunc(matches, func(a, b list.Item) int {
		left, right := a.(datasetListItem), b.(datasetListItem)
		if c := cmp.Compare(left.Key, right.Key); c != 0 {
			return c
		}
		return cmp.Compare(left.Version, right.Version)
	})
	cmd := m.list.SetItems(matches)
	for i, item := range m.list.VisibleItems() {
		if item.(datasetListItem).ID == previous.ID {
			m.list.Select(i)
			break
		}
	}
	m.updateDetail(true)
	return cmd
}

func (m *datasetTUI) updateList(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	m.updateDetail(false)
	return cmd
}

func (m *datasetTUI) stepVersion(forward bool) {
	current, ok := m.selected()
	if !ok {
		return
	}
	visible := m.list.VisibleItems()
	var versions []int
	for i, item := range visible {
		if item.(datasetListItem).Key == current.Key {
			versions = append(versions, i)
		}
	}
	if i := slices.Index(versions, m.list.Index()); i >= 0 {
		step := len(versions) - 1
		if forward {
			step = 1
		}
		m.list.Select(versions[(i+step)%len(versions)])
		m.updateDetail(false)
	}
}

type datasetListItem struct{ datasets.Info }

func (i datasetListItem) FilterValue() string {
	return strings.Join([]string{i.Key, i.Version, i.Category}, " ")
}

func operationStatus(action datasets.Action, result datasets.OperationResult) string {
	if action == datasets.Remove {
		return fmt.Sprintf("Removed %s and %d unshared cached files", result.ID, result.Removed)
	}
	return fmt.Sprintf("Verified %s in %s", result.ID, result.CacheDir)
}
