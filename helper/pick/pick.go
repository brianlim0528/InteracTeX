// Package pick shows the system's "open file" dialog so the user can choose
// a main .tex file. The browser cannot hand the helper a real path, so the
// dialog is opened by the helper itself, on the user's desktop.
package pick

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ErrNoDialog means no dialog program was found (Linux without zenity or
// kdialog).
var ErrNoDialog = errors.New("no file dialog is available on this system")

const winScript = `
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = 'Choose the main .tex file'
$d.Filter = 'TeX files (*.tex)|*.tex'
if ($env:TEXVIEW_DIR) { $d.InitialDirectory = $env:TEXVIEW_DIR }
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) }
`

const macScript = `POSIX path of (choose file of type {"tex", "org.tug.tex"} with prompt "Choose the main .tex file" default location (POSIX file (system attribute "TEXVIEW_DIR")))`

// TexFile asks the user for a .tex file, starting in dir. It returns "" if
// the user cancelled.
func TexFile(ctx context.Context, dir string) (string, error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-STA", "-Command", winScript)
	case "darwin":
		cmd = exec.CommandContext(ctx, "osascript", "-e", macScript)
	default:
		if p, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.CommandContext(ctx, p, "--file-selection", "--title=Choose the main .tex file",
				"--file-filter=TeX files | *.tex", "--filename="+strings.TrimRight(dir, "/")+"/")
		} else if p, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.CommandContext(ctx, p, "--getopenfilename", dir, "*.tex")
		} else {
			return "", ErrNoDialog
		}
	}
	cmd.Env = append(os.Environ(), "TEXVIEW_DIR="+dir)
	hide(cmd)
	out, err := cmd.Output()
	path := strings.TrimSpace(string(out))
	if err != nil {
		var ee *exec.ExitError
		// zenity, kdialog and osascript exit non-zero on Cancel.
		if errors.As(err, &ee) && path == "" && ctx.Err() == nil {
			return "", nil
		}
		return "", err
	}
	return path, nil
}
