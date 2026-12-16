package pick

import (
	"context"
	"os/exec"
	"runtime"
)

// OpenURL opens url in the system's default browser (Chrome, Edge, Safari,
// ...), the way clicking a link in another app does.
func OpenURL(ctx context.Context, url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", url)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", url)
	}
	hide(cmd)
	return cmd.Start()
}
