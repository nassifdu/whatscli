package config

import (
	"fmt"
	"os"
	"os/user"

	"github.com/adrg/xdg"
	"gopkg.in/ini.v1"
)

var configFilePath string
var cfg *ini.File

type IniFile struct {
	*General
	*Keymap
	*Ui
	*Colors
}

type General struct {
	DownloadPath        string
	PreviewPath         string
	CmdPrefix           string
	ShowCommand         string
	EnableNotifications bool
	UseTerminalBell     bool
	NotificationTimeout int64
	BacklogMsgQuantity  int
	HistorySyncDays     int
	MaxDisplayMessages  int
}

type Keymap struct {
	SwitchPanels    string
	NextChat        string
	PrevChat        string
	FocusMessages   string
	FocusInput      string
	FocusChats      string
	Copyuser        string
	Pasteuser       string
	CommandBacklog  string
	CommandRead     string
	CommandConnect  string
	CommandQuit     string
	CommandHelp     string
	MessageDownload string
	MessageOpen     string
	MessageShow     string
	MessageUrl      string
	MessageInfo     string
	MessageRevoke   string
}

type Ui struct {
	ChatSidebarWidth int
	Mouse            bool
}

type Colors struct {
	Background      string
	Text            string
	ForwardedText   string
	ListHeader      string
	ListContact     string
	ListGroup       string
	ChatContact     string
	ChatMe          string
	Borders         string
	InputBackground string
	InputText       string
	UnreadCount     string
	Positive        string
	Negative        string
}

var Config = IniFile{
	&General{
		DownloadPath:        GetHomeDir() + "Downloads",
		PreviewPath:         GetHomeDir() + "Downloads",
		CmdPrefix:           "/",
		ShowCommand:         "jp2a --color",
		EnableNotifications: false,
		UseTerminalBell:     false,
		NotificationTimeout: 60,
		BacklogMsgQuantity:  50,
		HistorySyncDays:     365,
		MaxDisplayMessages:  500,
	},
	&Keymap{
		SwitchPanels:    "",
		NextChat:        "Tab",
		PrevChat:        "Shift+Tab",
		FocusMessages:   "Ctrl+w",
		FocusInput:      "Ctrl+Space",
		FocusChats:      "Ctrl+e",
		CommandBacklog:  "Ctrl+b",
		CommandRead:     "Ctrl+n",
		Copyuser:        "Ctrl+c",
		Pasteuser:       "Ctrl+v",
		CommandConnect:  "Ctrl+r",
		CommandQuit:     "Ctrl+q",
		CommandHelp:     "Ctrl+?",
		MessageDownload: "d",
		MessageInfo:     "i",
		MessageOpen:     "o",
		MessageUrl:      "u",
		MessageRevoke:   "r",
		MessageShow:     "s",
	},
	&Ui{
		ChatSidebarWidth: 30,
		Mouse:            false,
	},
	&Colors{
		// Miasma (xero/miasma.nvim)
		Background:      "#222222",
		Text:            "#c2c2b0",
		ForwardedText:   "#bb7744",
		ListHeader:      "#d7c483",
		ListContact:     "#5f875f",
		ListGroup:       "#c9a554",
		ChatContact:     "#78824b",
		ChatMe:          "#c9a554",
		Borders:         "#685742",
		InputBackground: "#333333",
		InputText:       "#c2c2b0",
		UnreadCount:     "#bb7744",
		Positive:        "#5f875f",
		Negative:        "#b36d43",
	},
}

func InitConfig() {
	var err error
	if configFilePath, err = xdg.ConfigFile("whatscli/whatscli.config"); err == nil {
		// add any new values
		var cfg *ini.File
		if cfg, err = ini.Load(configFilePath); err == nil {
			cfg.NameMapper = ini.TitleUnderscore
			cfg.ValueMapper = os.ExpandEnv
			if section, err := cfg.GetSection("general"); err == nil {
				section.MapTo(&Config.General)
			}
			if section, err := cfg.GetSection("keymap"); err == nil {
				section.MapTo(&Config.Keymap)
			}
			if section, err := cfg.GetSection("ui"); err == nil {
				section.MapTo(&Config.Ui)
			}
			if section, err := cfg.GetSection("colors"); err == nil {
				section.MapTo(&Config.Colors)
			}
			//TODO: only save if changes
			//newCfg := ini.Empty()
			//if err = ini.ReflectFromWithMapper(newCfg, &Config, ini.TitleUnderscore); err == nil {
			//err = newCfg.SaveTo(configFilePath)
			//}
		} else {
			cfg = ini.Empty()
			cfg.NameMapper = ini.TitleUnderscore
			cfg.ValueMapper = os.ExpandEnv
			if err = ini.ReflectFromWithMapper(cfg, &Config, ini.TitleUnderscore); err == nil {
				err = cfg.SaveTo(configFilePath)
			}
		}
	}
	if err != nil {
		fmt.Print(err.Error())
	}
}

func GetConfigFilePath() string {
	return configFilePath
}

// path of the crash log (panics are appended here)
func GetCrashLogPath() string {
	if p, err := xdg.ConfigFile("whatscli/crash.log"); err == nil {
		return p
	}
	return GetHomeDir() + ".whatscli.crash.log"
}

// path of the local message history
func GetMessagesFilePath() string {
	if p, err := xdg.ConfigFile("whatscli/messages.db"); err == nil {
		return p
	}
	return GetHomeDir() + ".whatscli.messages.db"
}

func GetSessionFilePath() string {
	if sessionFilePath, err := xdg.ConfigFile("whatscli/session"); err == nil {
		return sessionFilePath
	}
	return GetHomeDir() + ".whatscli.session"
}

// gets the OS home dir with a path separator at the end
func GetHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home + string(os.PathSeparator)
	}
	if usr, err := user.Current(); err == nil {
		return usr.HomeDir + string(os.PathSeparator)
	}
	return string(os.PathSeparator)
}
