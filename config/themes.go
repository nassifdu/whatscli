package config

import (
	"sort"
	"strings"

	"gopkg.in/ini.v1"
)

// Theme describes the UI by role rather than by widget, the way agent CLIs
// do: one accent, a muted tone for secondary text, a subtle tone for rules
// and borders, and a palette for telling senders apart.
//
// A colour is a name ("yellow"), a hex value ("#c9a554") or "" / "default"
// for the terminal's own colour.
type Theme struct {
	Name    string
	Bg      string   // app background; ignored when ui.transparent is on
	Surface string   // input box background
	Panel   string   // tint behind your own messages and the input
	Fg      string   // main text
	Muted   string   // timestamps, hints, previews, system lines
	Subtle  string   // rules and unfocused borders
	Accent  string   // prompt, selection, keys, app name
	Accent2 string   // secondary accent (groups, media)
	Me      string   // your own name in chats
	Unread  string   // unread badges
	Ok      string   // online, success
	Err     string   // offline, errors
	Brand   string   // wordmark block (the theme's Ok green unless set)
	BrandFg string   // text on the wordmark block
	Senders []string // colours for other people's names
}

var Themes = map[string]Theme{
	// xero/miasma.nvim
	"miasma": {
		Panel: "#2c2c29", Bg: "#222222", Surface: "", Fg: "#c2c2b0", Muted: "#7c7c6e", Subtle: "#4a4a42",
		Accent: "#c9a554", Accent2: "#78824b", Me: "#d7c483", Unread: "#bb7744",
		Ok: "#5f875f", Err: "#b36d43",
		Senders: []string{"#5f875f", "#bb7744", "#78824b", "#c9a554", "#b36d43", "#a39a6a"},
	},
	"gruvbox": {
		Panel: "#32302f", Bg: "#282828", Surface: "", Fg: "#ebdbb2", Muted: "#928374", Subtle: "#504945",
		Accent: "#fabd2f", Accent2: "#83a598", Me: "#b8bb26", Unread: "#fe8019",
		Ok: "#b8bb26", Err: "#fb4934",
		Senders: []string{"#83a598", "#d3869b", "#8ec07c", "#fabd2f", "#fe8019", "#b8bb26"},
	},
	"catppuccin": {
		Panel: "#313244", Bg: "#1e1e2e", Surface: "", Fg: "#cdd6f4", Muted: "#7f849c", Subtle: "#45475a",
		Accent: "#cba6f7", Accent2: "#89b4fa", Me: "#b4befe", Unread: "#fab387",
		Ok: "#a6e3a1", Err: "#f38ba8",
		Senders: []string{"#89b4fa", "#f5c2e7", "#94e2d5", "#f9e2af", "#fab387", "#a6e3a1", "#74c7ec"},
	},
	"nord": {
		Panel: "#3b4252", Bg: "#2e3440", Surface: "", Fg: "#d8dee9", Muted: "#616e88", Subtle: "#434c5e",
		Accent: "#88c0d0", Accent2: "#81a1c1", Me: "#8fbcbb", Unread: "#ebcb8b",
		Ok: "#a3be8c", Err: "#bf616a",
		Senders: []string{"#88c0d0", "#b48ead", "#a3be8c", "#ebcb8b", "#d08770", "#81a1c1"},
	},
	"tokyo-night": {
		Panel: "#24283b", Bg: "#1a1b26", Surface: "", Fg: "#c0caf5", Muted: "#565f89", Subtle: "#3b4261",
		Accent: "#7aa2f7", Accent2: "#bb9af7", Me: "#7dcfff", Unread: "#ff9e64",
		Ok: "#9ece6a", Err: "#f7768e",
		Senders: []string{"#7aa2f7", "#bb9af7", "#9ece6a", "#e0af68", "#7dcfff", "#ff9e64"},
	},
	"rose-pine": {
		Panel: "#26233a", Bg: "#191724", Surface: "", Fg: "#e0def4", Muted: "#6e6a86", Subtle: "#403d52",
		Accent: "#ebbcba", Accent2: "#c4a7e7", Me: "#9ccfd8", Unread: "#f6c177",
		Ok: "#9ccfd8", Err: "#eb6f92",
		Senders: []string{"#ebbcba", "#c4a7e7", "#9ccfd8", "#f6c177", "#31748f", "#eb6f92"},
	},
	"everforest": {
		Panel: "#343f44", Bg: "#2d353b", Surface: "", Fg: "#d3c6aa", Muted: "#859289", Subtle: "#475258",
		Accent: "#a7c080", Accent2: "#7fbbb3", Me: "#83c092", Unread: "#e69875",
		Ok: "#a7c080", Err: "#e67e80",
		Senders: []string{"#7fbbb3", "#d699b6", "#a7c080", "#dbbc7f", "#e69875", "#83c092"},
	},
	// uses the terminal's 16 ANSI colours, so it follows whatever theme the
	// terminal itself has
	"terminal": {
		Panel: "", Bg: "", Surface: "", Fg: "", Muted: "gray", Subtle: "gray",
		Accent: "yellow", Accent2: "teal", Me: "olive", Unread: "maroon",
		Ok: "green", Err: "red", Brand: "green", BrandFg: "black",
		Senders: []string{"aqua", "fuchsia", "lime", "yellow", "blue", "red"},
	},
}

// T is the active theme, with ui.transparent and [colors] overrides applied.
var T Theme

// user overrides from [colors], kept so theme switches can re-apply them
var colorOverrides Colors

// ThemeNames lists the built-in themes alphabetically.
func ThemeNames() []string {
	names := make([]string, 0, len(Themes))
	for n := range Themes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ApplyTheme activates a theme by name; unknown names fall back to miasma.
// It also fills Config.Colors so older code that reads it keeps working.
func ApplyTheme(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	t, ok := Themes[name]
	if !ok {
		name, t = "miasma", Themes["miasma"]
	}
	t.Name = name
	if Config.Ui.Transparent {
		t.Bg = ""
	}
	o := colorOverrides
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&t.Bg, o.Background)
	set(&t.Fg, o.Text)
	set(&t.Muted, o.ForwardedText)
	set(&t.Accent, o.ListHeader)
	set(&t.Accent2, o.ListGroup)
	senders0 := ""
	set(&senders0, o.ChatContact)
	set(&t.Me, o.ChatMe)
	set(&t.Subtle, o.Borders)
	set(&t.Surface, o.InputBackground)
	set(&t.Unread, o.UnreadCount)
	set(&t.Ok, o.Positive)
	set(&t.Err, o.Negative)
	// the wordmark is the theme's own green, with the theme's background as
	// its text (kept even when ui.transparent clears Bg)
	if t.Brand == "" {
		t.Brand = t.Ok
	}
	if t.BrandFg == "" {
		t.BrandFg = Themes[name].Bg
	}
	set(&t.Brand, o.Brand)
	if senders0 != "" {
		t.Senders = []string{senders0}
	}
	T = t

	c := Config.Colors
	c.Background, c.Text, c.ForwardedText = Tag(t.Bg), Tag(t.Fg), Tag(t.Muted)
	c.ListHeader, c.ListContact, c.ListGroup = Tag(t.Accent), Tag(t.Fg), Tag(t.Accent2)
	c.ChatContact, c.ChatMe, c.Borders = Tag(t.Accent2), Tag(t.Me), Tag(t.Subtle)
	c.InputBackground, c.InputText, c.UnreadCount = Tag(t.Surface), Tag(t.Fg), Tag(t.Unread)
	c.Positive, c.Negative = Tag(t.Ok), Tag(t.Err)
	return ok
}

// Tag turns a theme colour into something usable inside a tview style tag
// ("-" means the terminal default).
func Tag(c string) string {
	if c == "" || c == "default" {
		return "-"
	}
	return c
}

// SaveTheme writes ui.theme to the config file.
func SaveTheme(name string) error {
	return SaveUi("theme", name)
}

// SaveUi writes one [ui] key to the config file.
func SaveUi(key, value string) error {
	cfg, err := ini.Load(configFilePath)
	if err != nil {
		return err
	}
	cfg.Section("ui").Key(key).SetValue(value)
	return cfg.SaveTo(configFilePath)
}

// ReceiptStyles are one-column marks for sent, delivered and read; read is
// drawn in the accent colour, the others muted (pending is always ◌).
var ReceiptStyles = map[string][3]string{
	"circles": {"○", "◐", "●"},
	"checks":  {"✓", "✓", "✓"},
	"dots":    {"·", "•", "•"},
	"arrows":  {"›", "»", "»"},
	"ticks":   {"╵", "╎", "┃"},
}

// ReceiptStyleNames lists "off" followed by the receipt styles alphabetically.
func ReceiptStyleNames() []string {
	names := make([]string, 0, len(ReceiptStyles)+1)
	for n := range ReceiptStyles {
		names = append(names, n)
	}
	sort.Strings(names)
	return append([]string{"off"}, names...)
}
