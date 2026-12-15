package web

import (
	"errors"
	"os/exec"
	"runtime"
)

// OpenWindowsSecurity opens Windows Security at "Virus & threat protection",
// where Protection history is, so the user can choose to allow a program.
// It only opens the page; it changes no settings.
func OpenWindowsSecurity() error {
	if runtime.GOOS != "windows" {
		return errors.New("only available on Windows")
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", "windowsdefender://threat/").Start()
}
