package kettubridge

import (
	"context"
	"os/exec"
	"runtime"
	"strings"

	"github.com/yetone/magpie/internal/gui"
	"github.com/yetone/magpie/internal/proc"
)

// Windows is the minimal gui.Windows implementation for the headless kettugw
// process: window chrome and panel operations are no-ops, URLs open in the
// system browser, folders in the system file manager, ChooseFolder opens the
// system folder picker (0.3.0: PowerShell's FolderBrowserDialog on Windows,
// osascript on macOS, zenity/kdialog on Linux; a host without a picker
// answers an error, which the UI shows), and Copy puts text on the system
// clipboard best-effort.
type Windows struct{}

var _ gui.Windows = Windows{}

func (Windows) HidePanel()                       {}
func (Windows) ShowMain(string)                  {}
func (Windows) Quit()                            {}
func (Windows) FitPanel(int, gui.Glide)          {}
func (Windows) TintPanel([4]uint8, int) bool     { return false }
func (Windows) TintTitleBar([4]uint8, bool) bool { return false }
func (Windows) SetTextSize(int)                  {}

// ChooseFolder is the gui.Windows method the vendored GUI's
// POST /api/plugins/choose calls (the Plugins page's browse button, 0.3.0).
// It opens the system folder picker with no caller context; "" means the
// user cancelled. bridge.chooseFolder (native.go) is the same dialog with
// the request's context and a starting folder.
func (Windows) ChooseFolder(title string) (string, error) {
	return chooseFolderCommand(context.Background(), title, "")
}

// OpenURL hands a link to the system browser.
func (Windows) OpenURL(url string) error { return proc.OpenBrowser(url) }

// OpenFolder reveals a folder in the system file manager.
func (Windows) OpenFolder(path string) error { return proc.RevealPath(path) }

// chooseFolder asks for a folder in the system picker (the platform dialog:
// PowerShell's FolderBrowserDialog on Windows, osascript on macOS, zenity or
// kdialog on Linux). "" means the user cancelled.
func (Windows) chooseFolder(ctx context.Context, title, defPath string) (string, error) {
	return chooseFolderCommand(ctx, title, defPath)
}

// copy puts text on the system clipboard with the platform's own tool.
func (Windows) Copy(text string) bool {
	if text == "" {
		return false
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("clip")
	case "darwin":
		cmd = exec.Command("pbcopy")
	default:
		if path, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command(path)
		} else if path, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command(path, "-selection", "clipboard")
		} else {
			return false
		}
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run() == nil
}
