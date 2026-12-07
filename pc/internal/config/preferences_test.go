package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Curtion/esp32-airdrop/pc/internal/config"
)

func TestReceivePreferences(t *testing.T) {
	for _, tc := range []struct {
		name, existing, mode string
		overlay, autoOpen    bool
	}{
		{"first use", "", "manual", true, false},
		{"legacy silent desktop", `{"receive_notifications":false}`, "manual", false, false},
		{"new overlay overrides legacy", `{"receive_notifications":false,"show_receive_overlay":true,"receive_mode":"auto","auto_open_folder":true}`, "auto", true, true},
		{"unknown mode requires a decision", `{"receive_mode":"unknown","show_receive_overlay":false}`, "manual", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			if tc.existing != "" {
				if err := os.WriteFile(path, []byte(tc.existing), 0600); err != nil {
					t.Fatal(err)
				}
			}
			p, err := config.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if p.ReceiveMode != tc.mode || p.ShowReceiveOverlay != tc.overlay || p.AutoOpenFolder != tc.autoOpen {
				t.Fatalf("loaded preferences %+v", p)
			}
			if err := p.Save(dir); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var saved map[string]any
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if _, legacy := saved["receive_notifications"]; legacy || saved["receive_mode"] != tc.mode ||
				saved["show_receive_overlay"] != tc.overlay || saved["auto_open_folder"] != tc.autoOpen {
				t.Fatalf("saved config %s", data)
			}
		})
	}
}
