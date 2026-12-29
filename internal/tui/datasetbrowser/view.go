// SPDX-License-Identifier: GPL-3.0-or-later

package datasetbrowser

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/tui"
)

var datasetSelected = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)

type datasetDelegate struct{}

func (datasetDelegate) Height() int                         { return 1 }
func (datasetDelegate) Spacing() int                        { return 0 }
func (datasetDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }
func (datasetDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	row := item.(datasetListItem)
	marker := "  "
	selected := index == m.Index()
	if selected {
		marker = "› "
	}
	suffix := "  " + tui.Text(row.Version) + "  " + string(row.Status)
	name := ansi.Truncate(tui.Text(row.Key), max(1, m.Width()-ansi.StringWidth(marker+suffix)), "…")
	line := ansi.Truncate(marker+name+suffix, m.Width(), "…")
	if selected {
		line = datasetSelected.Render(line)
	}
	fmt.Fprint(w, line)
}

func (m *datasetTUI) View() tea.View {
	m.resize()
	var body string
	switch {
	case m.width < 28 || m.height < 10:
		body = "Resize the terminal. q quits."
	case m.width >= 100:
		left, right := m.list.View(), m.detail.View()
		body = lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(m.list.Width()).Render(left), "  ", right)
	case m.detailFocused:
		body = m.detail.View()
	default:
		body = m.list.View()
	}
	if m.width >= 28 && m.height >= 10 {
		header := m.header()
		footer := m.footer()
		height := m.bodyHeight()
		body = lipgloss.NewStyle().Height(height).MaxHeight(height).Render(body)
		body = strings.Join([]string{header, body, footer}, "\n")
	}
	view := tea.NewView(body)
	view.AltScreen = true
	return view
}

func (m *datasetTUI) resize() {
	width := max(1, m.width)
	height := m.bodyHeight()
	browse, detail := width, width
	if m.width >= 100 {
		browse = width / 2
		detail = width - browse - 2
	}
	if m.list.Width() != browse || m.list.Height() != height {
		m.list.SetSize(browse, height)
	}
	if m.detail.Width() != detail || m.detail.Height() != height {
		m.detail.SetWidth(detail)
		m.detail.SetHeight(height)
		m.updateDetail(true)
	}
	m.progress.SetWidth(min(28, max(8, width/3)))
}

func (m *datasetTUI) bodyHeight() int {
	return max(1, m.height-2-lipgloss.Height(m.footer()))
}

func (m *datasetTUI) header() string {
	connection := "Offline"
	if m.catalog.Online {
		connection = "Online"
	} else if m.job != nil && m.task.refresh && !m.catalog.HasManifest() {
		connection = "Connecting"
	}
	label := "Cache " + humanDatasetBytes(m.catalog.CacheBytes)
	if m.catalog.CacheBytes < 0 {
		label = "Cache size unknown"
	}
	top := tui.Heading.Render("SynSP datasets") + "  " + connection + "  ·  " + label
	category, status := m.category, string(m.availability)
	if category == "" {
		category = "All categories"
	}
	if status == "" {
		status = "All statuses"
	}
	return ansi.Truncate(top, m.width, "…") + "\n" + ansi.Truncate(category+"  /  "+status, m.width, "…")
}

func (m *datasetTUI) footer() string {
	if m.pendingRemove != (datasets.ID{}) {
		return m.fitFooter("Remove "+tui.Text(m.pendingRemove.String())+"?", "y confirm · Esc cancel. Shared files are kept.")
	}
	var lines []string
	if m.job != nil {
		label := "Refreshing manifest"
		if !m.task.refresh {
			label = string(m.task.action) + " " + tui.Text(m.task.id.String())
		}
		if m.canceling {
			label = "Canceling " + strings.ToLower(label[:1]) + label[1:]
		}
		lines = append(lines, m.spinner.View()+" "+label+" · Esc cancels")
		if t := m.transfer; t.Phase != "" {
			lines = append(lines, "  "+tui.Text(t.ID.String()))
			text := fmt.Sprintf("%s %d/%d  %s / %s", t.Phase, t.File, t.Files, humanDatasetBytes(t.Bytes), humanDatasetBytes(t.Total))
			if t.Elapsed > 0 && t.Phase == "Downloading" {
				text += "  " + humanDatasetBytes(int64(float64(t.Bytes)/t.Elapsed.Seconds())) + "/s"
			}
			if t.Total > 0 && m.width >= 68 {
				text = m.progress.ViewAs(float64(t.Bytes)/float64(t.Total)) + "  " + text
			}
			lines = append(lines, text)
		}
	} else {
		if m.status != "" {
			status := tui.Notice(m.status)
			if m.statusError {
				status = tui.Error.Render(status)
			}
			// Keep error and retry guidance in view at common terminal widths.
			wrapped := strings.Split(ansi.Wrap(status, max(1, m.width), ""), "\n")
			lines = append(lines, wrapped[:min(len(wrapped), 3)]...)
		}
		if m.catalog.Notice != "" {
			lines = append(lines, tui.Notice(m.catalog.Notice))
		}
		switch {
		case m.list.SettingFilter():
			lines = append(lines, "Enter apply search   Esc clear search")
		case m.detailFocused:
			lines = append(lines, "↑↓ scroll   [ ] version   d pull   v verify   x remove", "Esc browse   r refresh   R retry   q quit")
		default:
			lines = append(lines, "/ search   c category   s status   Enter details   [ ] version", "d pull   v verify   x remove   r refresh   R retry   q quit")
		}
	}
	return m.fitFooter(lines...)
}

func (m *datasetTUI) fitFooter(lines ...string) string {
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], max(1, m.width), "…")
	}
	return strings.Join(lines, "\n")
}

func (m *datasetTUI) updateDetail(force bool) {
	selected, ok := m.selected()
	if !ok {
		m.detailID, m.detailFocused = datasets.ID{}, false
		m.detail.SetContent("No matching dataset versions.")
		return
	}
	if !force && selected.ID == m.detailID {
		return
	}
	if selected.ID != m.detailID {
		m.detail.GotoTop()
	}
	m.detailID = selected.ID
	var versions []string
	for _, item := range m.catalog.Items {
		if item.Key == selected.Key && !slices.Contains(versions, item.Version) {
			versions = append(versions, item.Version)
		}
	}
	slices.Sort(versions)
	status := string(selected.Status)
	if selected.Tracked {
		status += " · saved resolution"
	}
	lines := []string{
		tui.Heading.Render(tui.Text(selected.Key)),
		"Version " + tui.Text(selected.Version) + "  ·  " + humanDatasetBytes(selected.Bytes),
		"Versions: " + tui.Text(strings.Join(versions, ", ")),
		"Availability: " + status,
		"Local file: " + selected.Cache,
	}
	if selected.Range && selected.Remote {
		lines = append(lines, "Grid access: indexed HTTP ranges")
	}
	if selected.Problem != "" {
		lines = append(lines, "", tui.Notice(selected.Problem))
	}
	if selected.URL != "" {
		lines = append(lines, "", "Source: "+tui.Text(selected.URL))
	}
	if selected.SHA256 != "" {
		lines = append(lines, "SHA-256: "+tui.Text(selected.SHA256))
	}
	if index := selected.HeaderIndex; index != nil {
		lines = append(lines, "", "Header index: "+humanDatasetBytes(index.Bytes)+" · "+index.Cache, "SHA-256: "+tui.Text(index.SHA256))
	}
	if len(selected.Dependencies) > 0 {
		lines = append(lines, "", tui.Heading.Render("Pinned dependencies"))
		for _, dependency := range selected.Dependencies {
			lines = append(lines, tui.Text(dependency.ID.String())+"  ·  "+humanDatasetBytes(dependency.Bytes)+"  ·  "+dependency.Cache)
		}
	}
	m.detail.SetContent(ansi.Wrap(strings.Join(lines, "\n"), max(1, m.detail.Width()), "/"))
}

func humanDatasetBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB"} {
		value /= 1024
		if value < 1024 || unit == "PiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return ""
}
