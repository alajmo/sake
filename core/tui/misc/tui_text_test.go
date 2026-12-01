package misc

import "testing"

// Text from the config is shown as is in the views' markup, with brackets
// and without ANSI escape sequences
func TestConfigTextShownAsIs(t *testing.T) {
	for _, text := range []string{"[WIP] deploy", `echo "${arr[i]}"`, "[red]not red", "[ok[]", "\x1b[31mred\x1b[0m"} {
		want := text
		if text == "\x1b[31mred\x1b[0m" {
			want = "red"
		}

		shown := map[string]string{
			"PadString":      ShownText(PadString(text)),
			"Colorize":       ShownText(Colorize(text, "#ff0000", "", "b")),
			"ColorizeTitle":  ShownText(ColorizeTitle(text, "#ff0000", "", "b")),
			"FormatKeyValue": ShownText(FormatKeyValue(false, "", text, ":", text, nil)),
			"FormatCmd":      ShownText(FormatCmd(text)),
		}
		expected := map[string]string{
			"PadString":      " " + want + " ",
			"Colorize":       " " + want + " ",
			"ColorizeTitle":  "  " + want + "  ",
			"FormatKeyValue": want + ": " + want + "\n",
			"FormatCmd":      "    " + want + "\n",
		}
		for name, got := range shown {
			if got != expected[name] {
				t.Errorf("%s(%q) is shown as %q, want %q", name, text, got, expected[name])
			}
		}
	}
}
