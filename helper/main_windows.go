//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/getlantern/systray"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed icon.ico
var iconData []byte

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	pMessageBox = user32.NewProc("MessageBoxW")
)

const (
	mbOK          = 0x0
	mbYesNo       = 0x4
	mbIconInfo    = 0x40
	mbIconWarn    = 0x30
	mbTopmost     = 0x40000
	mbSetFore     = 0x10000
	idYes         = 6
	runKey        = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue      = "NuvuVR PC Helper"
	maxFolderMenu = 8
)

func msgBox(title, text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := pMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags|mbTopmost|mbSetFore)
	return int(r)
}

// pickFolder opens the standard Windows folder chooser (through PowerShell, no extra files).
func pickFolder() string {
	ps := `[Console]::OutputEncoding=[Text.Encoding]::UTF8; Add-Type -AssemblyName System.Windows.Forms; ` +
		`$f=New-Object System.Windows.Forms.Form; $f.TopMost=$true; ` +
		`$d=New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description='NuvuVR 헤드셋에서 볼 동영상 폴더를 고르세요'; ` +
		`if($d.ShowDialog($f) -eq 'OK'){[Console]::Out.Write($d.SelectedPath)}`
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func autoStartOn() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

func setAutoStart(on bool) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if on {
		exe, _ := os.Executable()
		k.SetStringValue(runValue, `"`+exe+`"`)
	} else {
		k.DeleteValue(runValue)
	}
}

var app *App

func main() {
	if thumbChild() {
		return
	}
	// one copy only
	name, _ := windows.UTF16PtrFromString("NuvuVR-PC-Helper-once")
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS {
		msgBox("NuvuVR PC 도우미", "이미 실행 중이에요. 작업 표시줄 오른쪽 아래(숨겨진 아이콘)에 있어요.", mbOK|mbIconInfo)
		return
	}
	cfgDir, _ := os.UserConfigDir()
	app = &App{cfgPath: filepath.Join(cfgDir, "NuvuVR", "pc-helper.json")}
	app.load()
	first := !autoStartOn() && !app.cfg.AutoStart
	if first {
		setAutoStart(true) // on by default; can be turned off in the menu
		app.cfg.AutoStart = true
		app.save()
	}
	app.showCode = func(code string) {
		msgBox("NuvuVR PC 도우미 - 연결 코드",
			"헤드셋에 이 숫자를 넣어 주세요:\n\n        "+code+"\n\n(5분 안에 넣어야 해요. 내가 연결하려던 게 아니면 무시하세요.)", mbOK|mbIconInfo)
	}
	if err := app.serve(); err != nil {
		msgBox("NuvuVR PC 도우미", "시작하지 못했어요 (포트 47820이 이미 쓰이는 중일 수 있어요):\n"+err.Error(), mbOK|mbIconWarn)
		return
	}
	if first {
		go msgBox("NuvuVR PC 도우미",
			"켜졌어요! 이제 헤드셋의 NuvuVR → 동영상 목록 → 🖥 PC · NAS 에서 이 PC("+pcName()+")를 누르세요.\n\n"+
				"• 공유하는 폴더: "+strings.Join(app.cfg.Folders, ", ")+"\n"+
				"• 폴더는 작업 표시줄의 NuvuVR 아이콘을 눌러 바꿀 수 있어요.\n"+
				"• Windows 방화벽 창이 뜨면 '개인 네트워크'에서 허용을 눌러 주세요.", mbOK|mbIconInfo)
	}
	systray.Run(onReady, func() {})
}

func onReady() {
	systray.SetIcon(iconData)
	systray.SetTitle("NuvuVR")
	systray.SetTooltip("NuvuVR PC 도우미 - " + pcName())
	head := systray.AddMenuItem("NuvuVR PC 도우미 1.1 켜짐 ("+pcName()+")", "")
	head.Disable()
	systray.AddSeparator()
	label := systray.AddMenuItem("헤드셋에서 보는 폴더 (누르면 빼기)", "")
	label.Disable()
	var folderItems []*systray.MenuItem
	for i := 0; i < maxFolderMenu; i++ {
		it := systray.AddMenuItem("", "이 폴더를 목록에서 빼요")
		it.Hide()
		folderItems = append(folderItems, it)
		go func(i int, it *systray.MenuItem) {
			for range it.ClickedCh {
				app.mu.Lock()
				f := ""
				if i < len(app.cfg.Folders) {
					f = app.cfg.Folders[i]
				}
				app.mu.Unlock()
				if f != "" && msgBox("NuvuVR PC 도우미", "이 폴더를 헤드셋 목록에서 뺄까요?\n"+f+"\n(파일은 지워지지 않아요)", mbYesNo|mbIconInfo) == idYes {
					app.removeFolder(i)
				}
			}
		}(i, it)
	}
	add := systray.AddMenuItem("＋ 폴더 추가…", "")
	systray.AddSeparator()
	devs := systray.AddMenuItem("", "")
	forget := systray.AddMenuItem("연결된 헤드셋 모두 끊기", "다시 연결하려면 헤드셋에서 코드를 새로 넣어요")
	auto := systray.AddMenuItemCheckbox("Windows 켤 때 자동 실행", "", autoStartOn())
	systray.AddSeparator()
	quit := systray.AddMenuItem("끄기", "")

	refresh := func() {
		app.mu.Lock()
		folders := append([]string(nil), app.cfg.Folders...)
		n := len(app.cfg.Devices)
		app.mu.Unlock()
		for i, it := range folderItems {
			if i < len(folders) {
				it.SetTitle("📁 " + folders[i])
				it.Show()
			} else {
				it.Hide()
			}
		}
		devs.SetTitle(fmt.Sprintf("연결된 헤드셋 %d대", n))
		devs.Disable()
	}
	app.onChange = refresh
	refresh()
	go func() {
		for {
			select {
			case <-add.ClickedCh:
				if p := pickFolder(); p != "" {
					app.addFolder(p)
				}
			case <-forget.ClickedCh:
				if msgBox("NuvuVR PC 도우미", "연결된 헤드셋을 모두 끊을까요?", mbYesNo|mbIconInfo) == idYes {
					app.forgetDevices()
				}
			case <-auto.ClickedCh:
				on := !auto.Checked()
				setAutoStart(on)
				if on {
					auto.Check()
				} else {
					auto.Uncheck()
				}
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}
