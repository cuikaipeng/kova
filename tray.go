package main

import (
	_ "embed"
	"log"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"kero/internal/settings"

	"kero/locales"
)

// Kova's icon in the menu bar on macOS, as Settings › General chooses
// (settings.AppIcons), and always in the notification area on Windows and
// Linux. While it shows, closing the window leaves Kova running there,
// until the user quits; the icon opens the window again.

// appIconLight and appIconDark are Kova's light (default bundled) and dark
// app icons, swapped dynamically as the effective appearance changes.
//
//go:embed resources/icon.png
var appIconLight []byte

//go:embed resources/icon-dark.png
var appIconDark []byte

// trayTemplate is the fox of the app's icon, black on transparent for
// macOS to tint: 14 points tall in the menu bar's 18, as other apps'
// icons are, at 2×.
//
//go:embed icons/tray-template.png
var trayTemplate []byte

// trayLight and trayDark are the light and dark app icons at 64×64 for the
// Windows and Linux notification area.
//
//go:embed icons/tray.png
var trayLight []byte

//go:embed icons/tray-dark.png
var trayDark []byte

func appIconPNG(dark bool) []byte {
	if dark {
		return appIconDark
	}
	return appIconLight
}

func trayIconFor(goos string, dark bool) ([]byte, bool) {
	if goos == "darwin" {
		return trayTemplate, true
	}
	if dark {
		return trayDark, false
	}
	return trayLight, false
}

// showsTray tells whether the app's icon shows in the menu bar or the
// notification area.
func showsTray(s settings.Settings) bool {
	return runtime.GOOS != "darwin" || s.AppIcon != "dock"
}

// activationPolicy is macOS's for a setting: no Dock icon for the menu bar
// alone.
func activationPolicy(s settings.Settings) mygo.ActivationPolicy {
	if s.AppIcon == "menubar" {
		return mygo.ActivationPolicyAccessory
	}
	return mygo.ActivationPolicyRegular
}

// changeAppIcon shows the app's icon where the settings now say, as the
// user chose another place for it.
func (a *App) changeAppIcon() {
	if runtime.GOOS == "darwin" {
		mygo.App.SetActivationPolicy(activationPolicy(a.set))
		// Without a Dock icon, macOS may leave the app inactive behind
		// another's windows: the Settings window the user chose in stays
		// in front.
		mygo.App.Focus()
	}
	a.applyTray()
}

// applyWindowIcon sets w's window/taskbar icon on Windows and Linux to match
// the current appearance. macOS uses the app's Dock icon instead.
func (a *App) applyWindowIcon(w *mygo.Window) {
	if w == nil || runtime.GOOS == "darwin" {
		return
	}
	if err := w.SetIcon(appIconPNG(mygo.Theme.IsDark())); err != nil {
		log.Println("kova: window icon:", err)
	}
}

// syncAppIcon switches the Dock, window/taskbar, and notification-area icons
// to match Kova's effective light or dark appearance.
func (a *App) syncAppIcon() {
	dark := mygo.Theme.IsDark()
	if !a.iconSet || a.iconDark != dark {
		a.iconSet, a.iconDark = true, dark
		if runtime.GOOS == "darwin" {
			if err := mygo.App.Dock.SetIcon(appIconPNG(dark)); err != nil {
				log.Println("kova: dock icon:", err)
			}
		} else {
			a.applyWindowIcon(a.win)
			a.applyWindowIcon(a.setWin)
			a.applyWindowIcon(a.quick.win)
		}
	}
	a.syncTrayIcon()
}

// syncTrayIcon updates the Windows/Linux tray icon for dark or light mode.
// macOS uses a template image that AppKit tints automatically.
func (a *App) syncTrayIcon() {
	if a.tray == nil || runtime.GOOS == "darwin" {
		return
	}
	dark := mygo.Theme.IsDark()
	if a.set.Appearance == "system" {
		dark = a.tray.Dark()
	}
	icon, template := trayIconFor(runtime.GOOS, dark)
	if err := a.tray.SetIcon(icon, template); err != nil {
		log.Println("kova: tray icon:", err)
	}
}

// applyTray adds or removes the icon in the menu bar or notification area,
// as the settings say, in the running app.
func (a *App) applyTray() {
	switch show := showsTray(a.set); {
	case show && a.tray == nil:
		icon, template := trayIconFor(runtime.GOOS, mygo.Theme.IsDark())
		t, err := mygo.NewTray(mygo.TrayOptions{ID: "kova", Icon: icon, IconIsTemplate: template, ToolTip: mygo.App.Name(), Menu: a.trayMenu()})
		if err != nil {
			log.Println("kova: tray:", err)
			return
		}
		// Windows' left click, where the right one opens the menu.
		t.OnClick(a.showWindow)
		if runtime.GOOS != "darwin" {
			t.OnAppearanceChange(a.syncTrayIcon)
		}
		a.tray = t
		a.syncTrayIcon()
	case !show && a.tray != nil:
		a.tray.Destroy()
		a.tray = nil
	}
}

// trayMenu is the icon's menu: the window, Keep computer awake, Settings,
// updates, and quitting.
func (a *App) trayMenu() *mygo.Menu {
	// The updater's window in front, as from the menu bar alone, where the
	// app may not be.
	check := updater.MenuItem()
	click := check.Click
	check.Click = func(it *mygo.MenuItem, w *mygo.Window) {
		mygo.App.Focus()
		click(it, w)
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: locales.TrayOpen(mygo.App.Name()), Click: func(*mygo.MenuItem, *mygo.Window) { a.showWindow() }},
		{Label: actionTitle(quickAction), Click: func(*mygo.MenuItem, *mygo.Window) { a.update(a.showQuick) }},
		mygo.Separator(),
		a.awakeTrayItem(),
		{Label: actionTitle("settings.open"), Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.App.Focus()
			a.update(func() { a.openSettings("") })
		}},
		check,
		mygo.Separator(),
		{Label: locales.MenuQuitApp(mygo.App.Name()), Click: func(*mygo.MenuItem, *mygo.Window) { a.quit() }},
	})
}

// showWindow brings the main window to the front, made anew if it was
// closed.
func (a *App) showWindow() {
	if a.win == nil {
		return
	}
	if !a.winOpen {
		a.openWindow()
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
	a.win.Focus()
	mygo.App.Focus()
}

// windowClosed lets go of what the main window showed: its panes'
// terminals and pages, which a window made anew attaches again.
func (a *App) windowClosed() {
	a.winOpen, a.focused = false, false
	for id := range a.terms {
		a.dropTerm(id)
	}
	for id := range a.webs {
		a.dropWeb(id)
	}
	a.reportView()
}

// lastWindowClosed quits, unless the app's icon shows in the menu bar or
// the notification area, which opens the window again. A Linux desktop
// without a tray has no icon.
func (a *App) lastWindowClosed() {
	if a.tray == nil {
		a.quit()
	}
}
