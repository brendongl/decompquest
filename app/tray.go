//go:build windows || linux

package main

import (
	_ "embed"
	"os"
	"runtime"

	"io/fs"

	"fyne.io/systray"

	"github.com/sparecycles/sparecycles/webui"
)

//go:embed winres/icon.ico
var trayICO []byte

var trayPNG = mustRead("icon-192.png")

// runTray shows the icon "in the corner" with Open / Pause / Quit. It blocks, so it runs on the main thread.
func runTray(url string) {
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		select {}
	}
	systray.Run(func() {
		if runtime.GOOS == "windows" {
			systray.SetIcon(trayICO)
		} else {
			systray.SetIcon(trayPNG)
		}
		systray.SetTitle("")
		systray.SetTooltip("DecompQuest")
		open := systray.AddMenuItem("Open dashboard", "")
		toggle := systray.AddMenuItem("Pause shift", "")
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit DecompQuest", "")
		go func() {
			for {
				if getConfig().ShiftActive {
					toggle.SetTitle("Pause shift")
				} else {
					toggle.SetTitle("Start shift")
				}
				select {
				case <-open.ClickedCh:
					openAppWindow(url)
				case <-toggle.ClickedCh:
					if getConfig().ShiftActive {
						stopShift("Paused by you")
					} else if getConfig().ConsentAt == "" {
						openAppWindow(url) // the notice has to be read and ticked there first
					} else {
						startShift(getConfig().ShiftHours)
					}
				case <-quit.ClickedCh:
					stopShift("App closed")
					closeAppWindow()
					systray.Quit()
					os.Exit(0)
				case <-trayTick():
				}
			}
		}()
	}, func() {})
}

func mustRead(n string) []byte { b, _ := fs.ReadFile(webui.FS, n); return b }
