package kettubridge

import (
	"os/exec"
	"runtime"
	"strings"

	"github.com/yetone/magpie/internal/gui"
	"github.com/yetone/magpie/internal/proc"
)

// Windows is the minimal gui.Windows implementation for the headless kettugw
// process: window chrome and panel operations are no-ops, URLs open in the
// system browser, folders in the system file manager, ChooseFolder reports a
// cancelled picker, and Copy puts text on the system clipboard best-effort.
type Windows struct{}

var _ gui.Windows = Windows{}

func (Windows) HidePanel()                       {}
func (Windows) ShowMain(string)                  {}
func (Windows) Quit()                            {}
func (Windows) FitPanel(int, gui.Glide)          {}
func (Windows) TintPanel([4]uint8, int) bool     { return false }
func (Windows) TintTitleBar([4]uint8, bool) bool { return false }
func (Windows) SetTextSize(int)                  {}

// OpenURL hands a link to the system browser.
func (Windows) OpenURL(url string) error { return proc.OpenBrowser(url) }

// OpenFolder reveals a folder in the system file manager.
func (Windows) OpenFolder(path string) error { return proc.RevealPath(path) }

// ChooseFolder asks for a folder in the system picker. The headless bridge has
// no picker; it reports a cancelled pick ("").
func (Windows) ChooseFolder(string) (string, error) { return "", nil }

// Copy puts text on the system clipboard with the platform's own tool.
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
