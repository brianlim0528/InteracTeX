package pick

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const winSaveScript = `
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$d = New-Object System.Windows.Forms.SaveFileDialog
$d.Title = 'Save the PDF'
$d.Filter = 'PDF files (*.pdf)|*.pdf'
$d.DefaultExt = 'pdf'
$d.FileName = $env:TEXVIEW_NAME
if ($env:TEXVIEW_DIR) { $d.InitialDirectory = $env:TEXVIEW_DIR }
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) }
`

const macSaveScript = `POSIX path of (choose file name with prompt "Save the PDF" default name (system attribute "TEXVIEW_NAME") default location (POSIX file (system attribute "TEXVIEW_DIR")))`

// SavePath asks where to save a file named name, starting in dir (the
// system's "Save as" dialog). It returns "" if the user cancelled.
func SavePath(ctx context.Context, dir, name string) (string, error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-STA", "-Command", winSaveScript)
	case "darwin":
		cmd = exec.CommandContext(ctx, "osascript", "-e", macSaveScript)
	default:
		if p, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.CommandContext(ctx, p, "--file-selection", "--save", "--confirm-overwrite",
				"--title=Save the PDF", "--filename="+filepath.Join(dir, name))
		} else if p, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.CommandContext(ctx, p, "--getsavefilename", filepath.Join(dir, name), "*.pdf")
		} else {
			return "", ErrNoDialog
		}
	}
	cmd.Env = append(os.Environ(), "TEXVIEW_DIR="+dir, "TEXVIEW_NAME="+name)
	hide(cmd)
	out, err := cmd.Output()
	path := strings.TrimSpace(string(out))
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && path == "" && ctx.Err() == nil {
			return "", nil // cancelled
		}
		return "", err
	}
	return path, nil
}
