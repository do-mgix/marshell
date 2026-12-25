package tui

import "github.com/charmbracelet/lipgloss"

type Styles struct {
	StatusBar      lipgloss.Style
	ModeNormal     lipgloss.Style
	ModeNormalCmd  lipgloss.Style
	ModeInsert     lipgloss.Style
	ModeInsertCmd  lipgloss.Style
	ModeCommand    lipgloss.Style
	ModeSearch     lipgloss.Style
	ModeConfirm    lipgloss.Style
	TabBadge       lipgloss.Style
	AgentResearch  lipgloss.Style
	AgentCode      lipgloss.Style
	DirBadge       lipgloss.Style
	SessionBadge   lipgloss.Style
	VistaBadge     lipgloss.Style
	PageBadge      lipgloss.Style
	StreamingBadge lipgloss.Style
	PromptBox      lipgloss.Style
	PromptBoxFocus lipgloss.Style
	PromptBoxCmd   lipgloss.Style
	CommandBar     lipgloss.Style
	StatusInfo     lipgloss.Style
	StatusError    lipgloss.Style
	ConfirmBar     lipgloss.Style
	OverlayHeader  lipgloss.Style
	OverlayBorder  lipgloss.Style
	PickerItem     lipgloss.Style
	PickerSelected lipgloss.Style
	PickerMeta     lipgloss.Style
	Dim            lipgloss.Style
}

func DefaultStyles() Styles {
	return Styles{
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color("235")).
			Foreground(lipgloss.Color("252")),
		ModeNormal: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("62")).
			Foreground(lipgloss.Color("230")).
			Padding(0, 1),
		ModeNormalCmd: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("31")).
			Foreground(lipgloss.Color("255")).
			Padding(0, 1),
		ModeInsert: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("35")).
			Foreground(lipgloss.Color("232")).
			Padding(0, 1),
		ModeInsertCmd: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("44")).
			Foreground(lipgloss.Color("232")).
			Padding(0, 1),
		ModeCommand: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("208")).
			Foreground(lipgloss.Color("232")).
			Padding(0, 1),
		ModeSearch: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("178")).
			Foreground(lipgloss.Color("232")).
			Padding(0, 1),
		ModeConfirm: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("196")).
			Foreground(lipgloss.Color("255")).
			Padding(0, 1),
		TabBadge: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("24")).
			Foreground(lipgloss.Color("230")).
			Padding(0, 1),
		AgentResearch: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("31")).
			Foreground(lipgloss.Color("255")).
			Padding(0, 1),
		AgentCode: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("97")).
			Foreground(lipgloss.Color("255")).
			Padding(0, 1),
		DirBadge: lipgloss.NewStyle().
			Background(lipgloss.Color("237")).
			Foreground(lipgloss.Color("250")).
			Padding(0, 1),
		SessionBadge: lipgloss.NewStyle().
			Background(lipgloss.Color("236")).
			Foreground(lipgloss.Color("180")).
			Padding(0, 1),
		VistaBadge: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("236")).
			Foreground(lipgloss.Color("111")).
			Padding(0, 1),
		PageBadge: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("238")).
			Foreground(lipgloss.Color("222")).
			Padding(0, 1),
		StreamingBadge: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("220")).
			Foreground(lipgloss.Color("232")).
			Padding(0, 1),
		PromptBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("240")).
			Padding(0, 1),
		PromptBoxFocus: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("35")).
			Padding(0, 1),
		PromptBoxCmd: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("44")).
			Padding(0, 1),
		CommandBar: lipgloss.NewStyle().
			Foreground(lipgloss.Color("255")).
			Background(lipgloss.Color("236")).
			Padding(0, 1),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color("114")),
		StatusError: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("203")),
		ConfirmBar: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("52")).
			Foreground(lipgloss.Color("229")).
			Padding(0, 1),
		OverlayHeader: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("238")).
			Foreground(lipgloss.Color("229")).
			Padding(0, 1),
		OverlayBorder: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("62")).
			Padding(0, 1),
		PickerItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color("252")),
		PickerSelected: lipgloss.NewStyle().
			Bold(true).
			Background(lipgloss.Color("62")).
			Foreground(lipgloss.Color("230")),
		PickerMeta: lipgloss.NewStyle().
			Foreground(lipgloss.Color("244")),
		Dim: lipgloss.NewStyle().
			Foreground(lipgloss.Color("243")),
	}
}
