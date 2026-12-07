package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

type Preferences struct {
	Theme              string `json:"theme"`
	ReceiveMode        string `json:"receive_mode"`
	ShowReceiveOverlay bool   `json:"show_receive_overlay"`
	AutoOpenFolder     bool   `json:"auto_open_folder"`
	SaveDir            string `json:"save_dir,omitempty"`
	LastSerial         string `json:"last_bridge_serial,omitempty"`
}

func Load(dir string) (Preferences, error) {
	home, err := os.UserHomeDir()
	defaultDir := filepath.Join(home, "Downloads", "AirDrop")
	p := Preferences{SaveDir: defaultDir, Theme: "system", ReceiveMode: "manual", ShowReceiveOverlay: true}
	if err != nil {
		return p, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err == nil {
		// The explicit pointer distinguishes an absent overlay setting from false.
		settings := struct {
			*Preferences
			Overlay             *bool `json:"show_receive_overlay"`
			LegacyNotifications *bool `json:"receive_notifications"`
		}{Preferences: &p}
		err = json.Unmarshal(data, &settings)
		switch {
		case settings.Overlay != nil:
			p.ShowReceiveOverlay = *settings.Overlay
		case settings.LegacyNotifications != nil:
			p.ShowReceiveOverlay = *settings.LegacyNotifications
		}
		if p.ReceiveMode != "auto" {
			p.ReceiveMode = "manual"
		}
		if p.Theme != "light" && p.Theme != "dark" {
			p.Theme = "system"
		}
		if !filepath.IsAbs(p.SaveDir) {
			p.SaveDir = defaultDir
		}
	}
	return p, err
}

func (p Preferences) Save(dir string) error {
	return WriteJSON(dir, "config.json", p)
}

// WriteJSON replaces one configuration file only after its contents reach disk.
func WriteJSON(dir, name string, value any) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, name+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(value)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(dir, name))
}
