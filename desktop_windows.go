//go:build desktop

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func init() {
	// The app has no console of its own. When it is started from one, use it.
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	if ok, _, _ := attach.Call(^uintptr(0)); ok != 0 {
		if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout, os.Stderr = out, out
		}
	}
}

func startsAtLogin() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("Driftdrop")
	return err == nil
}

func setStartAtLogin(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		return k.DeleteValue("Driftdrop")
	}
	p, err := ownPath()
	if err != nil {
		return err
	}
	return k.SetStringValue("Driftdrop", `"`+p+`" --no-open`)
}

// The words come from other devices, so they travel as environment variables
// and are set as text, never as part of the script or of the XML.
const toast = `
$key = 'HKCU:\Software\Classes\AppUserModelId\Driftdrop'
if (-not (Test-Path $key)) { New-Item $key -Force | Out-Null }
Set-ItemProperty $key DisplayName 'Driftdrop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom, ContentType = WindowsRuntime] | Out-Null
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml('<toast activationType="protocol"><visual><binding template="ToastGeneric"><text/><text/></binding></visual></toast>')
$xml.DocumentElement.SetAttribute('launch', $env:DD_LINK)
$text = $xml.GetElementsByTagName('text')
$text.Item(0).InnerText = $env:DD_TITLE
$text.Item(1).InnerText = $env:DD_BODY
$note = New-Object Windows.UI.Notifications.ToastNotification $xml
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Driftdrop').Show($note)
`

func toastCommand(title, body, link string) *exec.Cmd {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", toast)
	clean := strings.NewReplacer("\x00", "")
	cmd.Env = append(os.Environ(), "DD_TITLE="+clean.Replace(title), "DD_BODY="+clean.Replace(body), "DD_LINK="+link)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func notify(title, body, link string) { go toastCommand(title, body, link).Run() }

func alert(title, body string) {
	t, _ := windows.UTF16PtrFromString(title)
	b, _ := windows.UTF16PtrFromString(body)
	windows.MessageBox(0, b, t, windows.MB_OK|windows.MB_ICONERROR)
}

func hasTray() bool { return true }
