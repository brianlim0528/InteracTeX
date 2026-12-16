package pick

import (
	"os/exec"
	"syscall"
)

// hide keeps PowerShell's console window from flashing up; the dialog
// itself still shows.
func hide(cmd *exec.Cmd) {
	// Not HideWindow: that would also hide the first window shown (the dialog).
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
