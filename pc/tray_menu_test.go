package main

import (
	"image/color"
	"testing"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestBuildTrayMenuUsesSingleIconColumnWithoutCheckColumn(t *testing.T) {
	icons := loadTrayIcons()
	cases := []struct {
		name      string
		state     desktop.TrayState
		wantConn  *mygo.MenuIcon
		wantLogin *mygo.MenuIcon
	}{
		{
			name:      "disconnected and login off",
			state:     desktop.TrayState{Connection: "连接会话", Connected: false, Login: false},
			wantConn:  icons.connect,
			wantLogin: icons.checkOff,
		},
		{
			name:      "connected and login on",
			state:     desktop.TrayState{Connection: "断开会话", Connected: true, Login: true},
			wantConn:  icons.disconnect,
			wantLogin: icons.checkOn,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var called []string
			menu := buildTrayMenu(tc.state, trayMenuActions{
				show:             func() { called = append(called, "show") },
				toggleConnection: func() { called = append(called, "conn") },
				toggleLogin:      func() { called = append(called, "login") },
				openSaveDir:      func() { called = append(called, "dir") },
				quit:             func() { called = append(called, "quit") },
			})
			items := menu.Items()
			if len(items) != 6 {
				t.Fatalf("got %d menu items, want 6", len(items))
			}

			wantLabels := []string{"打开窗口", tc.state.Connection, "开机自启", "打开目录", "", "退出"}
			wantIcons := []*mygo.MenuIcon{icons.window, tc.wantConn, tc.wantLogin, icons.folder, nil, icons.quit}
			for i, it := range items {
				if it.Type == mygo.MenuItemCheckbox || it.Type == mygo.MenuItemRadio || it.Checked {
					t.Fatalf("item %d (%q) must not trigger check column: type=%q checked=%v", i, it.Label, it.Type, it.Checked)
				}
				if i == 4 {
					if it.Type != mygo.MenuItemSeparator {
						t.Fatalf("item 4 type = %q, want separator", it.Type)
					}
					continue
				}
				if it.Type != mygo.MenuItemNormal {
					t.Fatalf("item %d (%q) type = %q, want normal", i, it.Label, it.Type)
				}
				if it.Label != wantLabels[i] {
					t.Fatalf("item %d label = %q, want %q", i, it.Label, wantLabels[i])
				}
				if it.Icon != wantIcons[i] {
					t.Fatalf("item %d (%q) icon mismatch", i, it.Label)
				}
				it.Click(it, nil)
			}

			wantCalls := []string{"show", "conn", "login", "dir", "quit"}
			if len(called) != len(wantCalls) {
				t.Fatalf("called %v, want %v", called, wantCalls)
			}
			for i, w := range wantCalls {
				if called[i] != w {
					t.Fatalf("called[%d] = %q, want %q", i, called[i], w)
				}
			}
		})
	}
}

func TestTrayIconSVGsRenderCleanly(t *testing.T) {
	svgs := map[string]string{
		"window":     traySVGWindow,
		"connect":    traySVGConnect,
		"disconnect": traySVGDisconnect,
		"checkOff":   traySVGCheckOff,
		"checkOn":    traySVGCheckOn,
		"folder":     traySVGFolder,
		"quit":       traySVGQuit,
	}
	for name, src := range svgs {
		doc, err := ui.ParseSVG([]byte(src))
		if err != nil {
			t.Fatalf("%s: ParseSVG failed: %v", name, err)
		}
		img := doc.Image(64, 64, color.White)
		opaque := 0
		for y := range 64 {
			for x := range 64 {
				if img.RGBAAt(x, y).A > 0 {
					opaque++
				}
			}
		}
		if opaque < 100 {
			t.Fatalf("%s: rendered too few visible pixels (%d)", name, opaque)
		}
	}
}
