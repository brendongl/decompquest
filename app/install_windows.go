package main

// First run on Windows: the one downloaded file copies itself into the user's own profile, adds a
// Start-menu shortcut and an entry in "Installed apps", then carries on from there. Everything is
// per-user (HKCU and %LOCALAPPDATA%), so Windows never asks for an administrator.
// The self-updater (update*.go) later replaces the installed copy in place.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/sparecycles/sparecycles/internal/releasemeta"
)

const (
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\DecompQuest`
	runKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runName      = "SpareCycles" // same name setAutoStart uses
	defaultURL   = "http://127.0.0.1:6420/"
)

func installDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	return filepath.Join(base, "Programs", "DecompQuest")
}

func installedExe() string { return filepath.Join(installDir(), "DecompQuest.exe") }

func shortcutPath() string {
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "DecompQuest.lnk")
}

// desktopInstall returns true when this process has nothing left to do: the installed copy took over.
func desktopInstall() bool {
	self, err := os.Executable()
	if err != nil || installDir() == "" {
		return false
	}
	target := installedExe()
	if sameFilePath(self, target) {
		refreshUninstallEntry() // the self-updater may have changed the version
		return false
	}
	if updateHelperRunning(installDir()) {
		messageBox("DecompQuest is installing an update. Wait a minute, then open it from the Start menu. Nothing was changed.", 0x40)
		return true
	}
	if !sameFile(self, target) && !installedIsNewer(self, target) {
		if fileExists(target) || appRunning() {
			if err := quitRunningApp(false); err != nil {
				messageBox(err.Error(), 0x40)
				return true
			}
		}
		if err := installFrom(self, target); err != nil {
			logf("install: %v", err)
			return false // still usable: run from where the user started it
		}
	}
	c := exec.Command(target)
	c.Dir = filepath.Dir(target)
	if err := c.Start(); err != nil {
		logf("install: could not start the installed copy: %v", err)
		return false
	}
	_ = c.Process.Release()
	return true
}

func installFrom(self, target string) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// A manual reinstall is the documented way out of an interrupted update: keep its files, out of the way.
	for _, leftover := range []string{target + ".previous", updateJournalPath(target)} {
		if fileExists(leftover) {
			keep, err := os.MkdirTemp(dir, "decompquest-recovery-")
			if err == nil {
				err = renameRetry(leftover, filepath.Join(keep, filepath.Base(leftover)))
			}
			if err != nil {
				return err
			}
		}
	}
	// Plain byte copy: the "downloaded from the internet" mark stays on the download, which the user
	// already approved, so the installed copy opens without asking again.
	if err := copyFile(self, target); err != nil {
		return err
	}
	if err := createShortcut(shortcutPath(), target); err != nil {
		logf("install: Start-menu shortcut: %v", err)
	}
	refreshUninstallEntry()
	// An older copy may be set to start with Windows from the Downloads folder.
	if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		if _, _, err := k.GetStringValue(runName); err == nil {
			_ = k.SetStringValue(runName, `"`+target+`" --background`)
		}
		k.Close()
	}
	return nil
}

func refreshUninstallEntry() {
	target := installedExe()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		logf("install: uninstall entry: %v", err)
		return
	}
	defer k.Close()
	for name, value := range map[string]string{
		"DisplayName": "DecompQuest", "DisplayVersion": version, "Publisher": "DecompQuest contributors",
		"DisplayIcon": target, "InstallLocation": filepath.Dir(target), "URLInfoAbout": projectHome,
		"UninstallString": `"` + target + `" --uninstall`, "QuietUninstallString": `"` + target + `" --uninstall --quiet`,
	} {
		_ = k.SetStringValue(name, value)
	}
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	if info, err := os.Stat(target); err == nil {
		_ = k.SetDWordValue("EstimatedSize", uint32(info.Size()>>10))
	}
}

// desktopUninstall removes the app and the tools it downloaded. Settings and the work folder stay.
func desktopUninstall(quiet bool) {
	work := getConfig().WorkDir
	if !quiet && messageBox("Remove DecompQuest from this computer?\n\nYour settings and finished work are kept. The work folder is:\n"+work+"\n\nDelete that folder yourself if you no longer want it.", 0x24) != 6 {
		return
	}
	if err := quitRunningApp(true); err != nil && !quiet {
		messageBox(err.Error(), 0x40)
		return
	}
	_ = os.Remove(shortcutPath())
	if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
		_ = k.DeleteValue(runName)
		k.Close()
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstallKey)
	_ = os.RemoveAll(toolsDir())
	_ = os.RemoveAll(filepath.Join(dataDir, "window"))
	dir := installDir()
	if self, err := os.Executable(); dir == "" || err != nil || !sameFilePath(self, installedExe()) {
		return
	}
	// A running program cannot delete itself, so a hidden command removes the folder once we are gone.
	c := exec.Command("cmd.exe")
	c.Dir = os.Getenv("SystemRoot")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow,
		CmdLine: `cmd.exe /d /c "for /l %i in (1,1,30) do (rmdir /s /q "` + dir + `" 2>nul & if not exist "` + dir + `" exit & ping -n 2 127.0.0.1 >nul)"`}
	_ = c.Start()
}

// ---------- talking to a copy that is already running ----------

func appRunning() bool {
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(defaultURL + "api/ping")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var ping struct {
		App string `json:"app"`
	}
	return json.NewDecoder(resp.Body).Decode(&ping) == nil && ping.App == "sparecycles"
}

func quitRunningApp(evenIfWorking bool) error {
	if !appRunning() {
		return nil
	}
	client := &http.Client{Timeout: 10 * time.Second}
	if !evenIfWorking {
		var state struct {
			Shift struct {
				Active bool `json:"active"`
			} `json:"shift"`
		}
		resp, err := client.Get(defaultURL + "api/state")
		if err == nil {
			_ = json.NewDecoder(resp.Body).Decode(&state)
			resp.Body.Close()
		}
		if state.Shift.Active {
			return errors.New("DecompQuest is in the middle of a shift, so the new version was not installed. Press Pause in DecompQuest, then open this file again. Your work is safe.")
		}
	}
	req, _ := http.NewRequest(http.MethodPost, defaultURL+"api/quit", bytes.NewReader([]byte("{}")))
	req.Header.Set("X-SC", "1")
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
	for i := 0; i < 40; i++ {
		if !appRunning() {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("DecompQuest is still open and did not close. Choose Quit from its icon near the clock, then open this file again. Nothing was changed.")
}

// ---------- small helpers ----------

func sameFilePath(a, b string) bool {
	if real, err := filepath.EvalSymlinks(a); err == nil {
		a = real
	}
	if real, err := filepath.EvalSymlinks(b); err == nil {
		b = real
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// installedIsNewer stops an old download from undoing an automatic update.
func installedIsNewer(self, target string) bool {
	have, err := releasemeta.Read(target)
	if err != nil {
		return false
	}
	mine, err := releasemeta.Read(self)
	return err == nil && have.Sequence > mine.Sequence
}

// updateHelperRunning: a running program file cannot be opened for writing.
func updateHelperRunning(dir string) bool {
	helpers, _ := filepath.Glob(filepath.Join(dir, "decompquest-updater-*", "updater.exe"))
	for _, helper := range helpers {
		f, err := os.OpenFile(helper, os.O_WRONLY, 0)
		if err != nil {
			return true
		}
		f.Close()
	}
	return false
}

// fileBusy: another program (often the virus scanner checking a new file) has it open for a moment.
func fileBusy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_USER_MAPPED_FILE)
}

func messageBox(text string, kind uintptr) uintptr {
	t, _ := syscall.UTF16PtrFromString("DecompQuest")
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := u32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), kind|0x10000)
	return r
}

// A second double-click should ask the server to focus or launch its own browser.
// The event is local to this Windows session and dashboard port.
func windowEventName(port int) *uint16 {
	return windows.StringToUTF16Ptr(fmt.Sprintf(`Local\DecompQuest-Open-%d`, port))
}

func requestAppWindow(port int) bool {
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, windowEventName(port))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(event)
	return windows.SetEvent(event) == nil
}

func watchAppWindowRequests(port int, url string) {
	dashboardProfile = windowProfile(url)
	event, err := windows.CreateEvent(nil, 0, 0, windowEventName(port))
	if err != nil {
		if event != 0 {
			windows.CloseHandle(event)
		}
		return
	}
	go func() {
		defer windows.CloseHandle(event)
		for {
			if result, err := windows.WaitForSingleObject(event, windows.INFINITE); err != nil || result != windows.WAIT_OBJECT_0 {
				return
			}
			openAppWindow(url)
		}
	}()
}

var appBrowsers sync.Map    // PID to launched browser, removed on exit
var dashboardProfile string // set once at desktop startup, empty for --no-window

// Chromium routes launches through a message-only window named for the
// user-data directory. Its owner may outlive the server that launched it.
// Only consider that exact profile on this desktop, never a title alone.
func profileBrowserPID() uint32 {
	if dashboardProfile == "" {
		return 0
	}
	const hwndMessage = ^uintptr(2) // HWND_MESSAGE (-3)
	name := windows.StringToUTF16Ptr(dashboardProfile)
	class := windows.StringToUTF16Ptr("Chrome_MessageWindow")
	h, _, _ := u32.NewProc("FindWindowExW").Call(hwndMessage, 0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)))
	var pid uint32
	if h != 0 {
		windowOwner.Call(h, uintptr(unsafe.Pointer(&pid)))
	}
	return pid
}

func updateWindowOpen() *bool {
	open := findAppWindow() != 0
	return &open
}

func trackAppBrowser(cmd *exec.Cmd) {
	pid := uint32(cmd.Process.Pid)
	appBrowsers.Store(pid, cmd)
	go func() {
		_ = cmd.Wait()
		appBrowsers.CompareAndDelete(pid, cmd)
	}()
}

type windowLookup struct {
	profilePID uint32
	found      uintptr
}

// Windows callbacks are never freed. EnumWindows passes each synchronous
// lookup its own result pointer so all lookups can share one callback.
var (
	windowOwner       = u32.NewProc("GetWindowThreadProcessId")
	windowVisible     = u32.NewProc("IsWindowVisible")
	windowText        = u32.NewProc("GetWindowTextW")
	windowClass       = u32.NewProc("GetClassNameW")
	enumWindows       = u32.NewProc("EnumWindows")
	appWindowCallback = syscall.NewCallback(func(h uintptr, lookup *windowLookup) uintptr {
		var pid uint32
		windowOwner.Call(h, uintptr(unsafe.Pointer(&pid)))
		if _, ok := appBrowsers.Load(pid); !ok && (pid == 0 || pid != lookup.profilePID) {
			return 1
		}
		if v, _, _ := windowVisible.Call(h); v == 0 {
			return 1
		}
		var b [256]uint16
		windowText.Call(h, uintptr(unsafe.Pointer(&b[0])), 256)
		if syscall.UTF16ToString(b[:]) != "DecompQuest" {
			return 1
		}
		windowClass.Call(h, uintptr(unsafe.Pointer(&b[0])), 256)
		if !strings.HasPrefix(syscall.UTF16ToString(b[:]), "Chrome_WidgetWin") {
			return 1
		}
		lookup.found = h
		return 0
	})
)

// A title and class can match another instance. Only target our own live browser processes.
func findAppWindow() uintptr {
	lookup := windowLookup{profilePID: profileBrowserPID()}
	enumWindows.Call(appWindowCallback, uintptr(unsafe.Pointer(&lookup)))
	return lookup.found
}

// Wait for Chromium to release the dedicated profile before the updater
// relaunches us. A browser still starting may not have a window yet.
func closeAppWindow() {
	var closing uintptr
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		active := false
		appBrowsers.Range(func(_, _ any) bool { active = true; return false })
		if !active && profileBrowserPID() == 0 {
			return
		}
		if h := findAppWindow(); h != 0 && h != closing {
			u32.NewProc("PostMessageW").Call(h, 0x0010, 0, 0) // WM_CLOSE
			closing = h
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func focusAppWindow() bool {
	found := findAppWindow()
	if found == 0 {
		return false
	}
	if min, _, _ := u32.NewProc("IsIconic").Call(found); min != 0 {
		u32.NewProc("ShowWindow").Call(found, 9) // SW_RESTORE
	}
	u32.NewProc("SetForegroundWindow").Call(found)
	return true
}

// createShortcut writes a .lnk through Windows' own ShellLink object.
func createShortcut(link, target string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || errors.Is(err, syscall.Errno(1)) {
		defer windows.CoUninitialize()
	}
	clsid := windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidLink := windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	var shell *comObject
	if r, _, _ := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1,
		uintptr(unsafe.Pointer(&iidLink)), uintptr(unsafe.Pointer(&shell))); int32(r) < 0 || shell == nil {
		return fmt.Errorf("ShellLink is unavailable (0x%x)", uint32(r))
	}
	defer shell.call(2)
	// IShellLinkW: 7 SetDescription, 9 SetWorkingDirectory, 17 SetIconLocation, 20 SetPath
	for _, step := range []struct {
		method int
		text   string
	}{{20, target}, {9, filepath.Dir(target)}, {7, "Rebuild classic games with your spare AI usage"}, {17, target}} {
		p, err := syscall.UTF16PtrFromString(step.text)
		if err != nil {
			return err
		}
		r := shell.call(step.method, uintptr(unsafe.Pointer(p)), 0)
		runtime.KeepAlive(p)
		if int32(r) < 0 {
			return fmt.Errorf("ShellLink step %d failed (0x%x)", step.method, uint32(r))
		}
	}
	if r := shell.call(0, uintptr(unsafe.Pointer(&persistFileID)), uintptr(unsafe.Pointer(&persistFile))); int32(r) < 0 || persistFile == nil {
		return fmt.Errorf("ShellLink cannot be saved (0x%x)", uint32(r))
	}
	defer persistFile.call(2)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	p, err := syscall.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	r := persistFile.call(6, uintptr(unsafe.Pointer(p)), 1) // IPersistFile::Save
	runtime.KeepAlive(p)
	if int32(r) < 0 {
		return fmt.Errorf("the shortcut could not be saved (0x%x)", uint32(r))
	}
	return nil
}

// Globals, because Windows writes through their address and a goroutine's stack can move.
var (
	persistFileID = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	persistFile   *comObject
)

type comObject struct{ vtbl *[32]uintptr }

func (o *comObject) call(method int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

// smartAppControlOn: Windows 11's strictest setting, on by default on some new PCs, blocks programs that
// are neither signed nor well known. The original compilers are 20 years old and unsigned.
func smartAppControlOn() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\CI\Policy`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	state, _, err := k.GetIntegerValue("VerifiedAndReputablePolicyState")
	return err == nil && state == 1 // 0 off, 2 still evaluating (blocks nothing)
}

// windowsDrives lists built-in and plugged-in disks. Network drives are left out: asking a disconnected
// one can hang for half a minute, and builds there would crawl.
func windowsDrives() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []string
	for i := 0; i < 26; i++ {
		root := string(rune('A'+i)) + `:\`
		p, _ := windows.UTF16PtrFromString(root)
		if mask&(1<<i) != 0 {
			if kind := windows.GetDriveType(p); kind == windows.DRIVE_FIXED || kind == windows.DRIVE_REMOVABLE {
				out = append(out, root)
			}
		}
	}
	return out
}
