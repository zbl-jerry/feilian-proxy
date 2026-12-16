//go:build darwin

package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Semantic adaptive color tokens (Light / Dark).
var (
	colorCanvas        = s.LightDark(s.Hex("#F5F7FA"), s.Hex("#14171D"))
	colorSidebar       = s.LightDark(s.Hex("#ECEFF4"), s.Hex("#1A1E26"))
	colorCard          = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#1F242E"))
	colorSubCard       = s.LightDark(s.Hex("#F8FAFC"), s.Hex("#181C24"))
	colorCodeBg        = s.LightDark(s.Hex("#F1F5F9"), s.Hex("#12151B"))
	colorBorderSoft    = s.LightDark(s.RGBA(15, 23, 42, 0.08), s.RGBA(255, 255, 255, 0.08))
	colorBorderStrong  = s.LightDark(s.RGBA(15, 23, 42, 0.14), s.RGBA(255, 255, 255, 0.14))
	colorTextPrimary   = s.LightDark(s.Hex("#0F172A"), s.Hex("#F1F5F9"))
	colorTextSecondary = s.LightDark(s.Hex("#475569"), s.Hex("#94A3B8"))
	colorTextMuted     = s.LightDark(s.Hex("#64748B"), s.Hex("#64748B"))

	colorSuccess = s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))
	colorWarning = s.LightDark(s.Hex("#D97706"), s.Hex("#FBBF24"))
	colorDanger  = s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171"))
	colorNeutral = s.LightDark(s.Hex("#64748B"), s.Hex("#94A3B8"))
)

var (
	row       = s.Of(s.Gap(10), s.Align(s.Center))
	rowTight  = s.Of(s.Gap(6), s.Align(s.Center))
	grow      = s.Of(s.Grow(1), s.Width(0))
	cardShadow = s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(15, 23, 42, 0.05), s.RGBA(0, 0, 0, 0.25))})
	card      = s.Of(
		s.Padding(18, 20),
		s.Gap(12),
		s.Radius(14),
		s.Background(colorCard),
		s.BorderWidth(1),
		s.BorderColor(colorBorderSoft),
		cardShadow,
	)
	subCard = s.Of(
		s.Padding(12, 14),
		s.Gap(6),
		s.Radius(10),
		s.Background(colorSubCard),
		s.BorderWidth(1),
		s.BorderColor(colorBorderSoft),
	)
	codeBlock = s.Of(
		s.Padding(12, 14),
		s.Radius(10),
		s.Background(colorCodeBg),
		s.BorderWidth(1),
		s.BorderColor(colorBorderSoft),
		s.Font("SF Mono"),
		s.FontSize(12),
		s.TextColor(colorTextPrimary),
	)
	cardTitle   = s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(colorTextPrimary))
	sectionDesc = s.Of(s.FontSize(12), s.TextColor(colorTextSecondary))
	muted       = s.Of(s.FontSize(12), s.TextColor(colorTextMuted))
	mono        = s.Of(s.Font("SF Mono"), s.FontFeatures("tnum"))
	tabular     = s.Of(s.FontFeatures("tnum"))
)

func toneColor(t statusTone) s.Color {
	switch t {
	case toneSuccess:
		return colorSuccess
	case toneWarning:
		return colorWarning
	case toneDanger:
		return colorDanger
	case toneAccent:
		return s.Palette.Accent
	default:
		return colorNeutral
	}
}

func toneTint(t statusTone) s.Color {
	return toneColor(t).Alpha(0.11)
}

func toneBorder(t statusTone) s.Color {
	return toneColor(t).Alpha(0.26)
}

// statusPill renders a semantic pill with a crisp colored status dot and text.
func statusPill(tone func() statusTone, label func() string) {
	ui.Row().Style(
		s.Align(s.Center),
		s.Gap(6),
		s.Padding(5, 11),
		s.Radius(999),
		s.Background(func() s.Color { return toneTint(tone()) }),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color { return toneBorder(tone()) }),
	).Children(func() {
		ui.Box().Style(
			s.Width(7),
			s.Height(7),
			s.Radius(999),
			s.Background(func() s.Color { return toneColor(tone()) }),
		)
		ui.Text(label).Style(
			s.FontSize(12),
			s.FontWeight(s.Semibold),
			s.TextColor(func() s.Color { return toneColor(tone()) }),
		)
	})
}

// staticPill renders a non-reactive semantic badge pill.
func staticPill(t statusTone, label string) {
	statusPill(func() statusTone { return t }, func() string { return label })
}

// sectionHeader renders a card title with an optional subtitle.
func sectionHeader(heading, subtitle string) {
	ui.Column().Style(s.Gap(3)).Children(func() {
		ui.Text(heading).Style(cardTitle)
		if subtitle != "" {
			ui.Text(subtitle).Style(sectionDesc)
		}
	})
}

// metricTile renders one compact stat tile in a 3-column overview row.
func metricTile(label string, value, sub func() string, tone func() statusTone) {
	ui.Column().Style(
		grow,
		s.Padding(14, 16),
		s.Gap(5),
		s.Radius(12),
		s.Background(colorCard),
		s.BorderWidth(1),
		s.BorderColor(colorBorderSoft),
		cardShadow,
	).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colorTextMuted))
		ui.Text(value).Style(
			s.FontSize(14),
			s.FontWeight(s.Semibold),
			s.SingleLine(true),
			tabular,
			s.TextColor(func() s.Color {
				if tone == nil {
					return colorTextPrimary
				}
				return toneColor(tone())
			}),
		)
		ui.Text(sub).Style(s.FontSize(11), s.TextColor(colorTextSecondary), tabular)
	})
}
