package misc

import (
	"github.com/rivo/tview"
)

// SetupStyles configures global tview styles
func SetupStyles() {
	// Foreground / Background
	tview.Styles.PrimaryTextColor = STYLE_DEFAULT.Fg
	tview.Styles.PrimitiveBackgroundColor = STYLE_DEFAULT.Bg

	// Borders Colors
	tview.Styles.BorderColor = STYLE_BORDER.Fg

	// Border style
	tview.Borders.HorizontalFocus = tview.BoxDrawingsLightHorizontal
	tview.Borders.VerticalFocus = tview.BoxDrawingsLightVertical
	tview.Borders.TopLeftFocus = tview.BoxDrawingsLightDownAndRight
	tview.Borders.TopRightFocus = tview.BoxDrawingsLightDownAndLeft
	tview.Borders.BottomLeftFocus = tview.BoxDrawingsLightUpAndRight
	tview.Borders.BottomRightFocus = tview.BoxDrawingsLightUpAndLeft
}
