// SPDX-License-Identifier: GPL-3.0-or-later

// Package tui contains the shared terminal presentation conventions.
package tui

import (
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mssr87/synsp/internal/inputio"
)

var Heading = lipgloss.NewStyle().Bold(true)
var Error = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)

func Text(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s))
}

func Notice(s string) string {
	return Text(inputio.RedactDiagnostic(s))
}
