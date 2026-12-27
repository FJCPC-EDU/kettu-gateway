//go:build !windows

package kettubridge

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// The macOS and Linux pickers receive user text as arguments, not script source.
func chooseFolderCmd(ctx context.Context, goos, title, defPath string) (*exec.Cmd, error) {
	title = cleanDialogText(title, 120)
	defPath = cleanDialogText(defPath, 1024)
	switch goos {
	case "darwin":
		script := `on run argv
set p to item 1 of argv
if p is not "" then
  set picked to choose folder with prompt p
else
  set picked to choose folder
end if
return POSIX path of picked
end run`
		exe, err := exec.LookPath("osascript")
		if err != nil {
			return nil, errors.New("osascript is not available to show the folder picker")
		}
		return exec.CommandContext(ctx, exe, "-e", script, "--", title), nil
	case "linux":
		for _, name := range []string{"zenity", "kdialog"} {
			exe, err := exec.LookPath(name)
			if err != nil {
				continue
			}
			if name == "zenity" {
				args := []string{"--file-selection", "--directory", "--separator=\n"}
				if title != "" {
					args = append(args, "--title="+title)
				}
				if defPath != "" {
					args = append(args, "--filename="+strings.TrimRight(defPath, "/\\")+"/")
				}
				return exec.CommandContext(ctx, exe, args...), nil
			}
			args := []string{"--getexistingdirectory", "."}
			if title != "" {
				args = append(args, "--title", title)
			}
			return exec.CommandContext(ctx, exe, args...), nil
		}
		return nil, errors.New("neither zenity nor kdialog is installed to show the folder picker")
	default:
		return nil, errors.New("no folder picker is available on " + goos)
	}
}

func saveDialogCmd(ctx context.Context, goos, title, defaultName, defaultDir string) (*exec.Cmd, error) {
	title = cleanDialogText(title, 120)
	defaultName = cleanDialogText(defaultName, 200)
	defaultDir = cleanDialogText(defaultDir, 1024)
	switch goos {
	case "darwin":
		script := `on run argv
set p to item 1 of argv
set n to item 2 of argv
if p is not "" and n is not "" then
  set picked to choose file name with prompt p default name n
else if p is not "" then
  set picked to choose file name with prompt p
else if n is not "" then
  set picked to choose file name default name n
else
  set picked to choose file name
end if
return POSIX path of picked
end run`
		exe, err := exec.LookPath("osascript")
		if err != nil {
			return nil, errors.New("osascript is not available to show the save dialog")
		}
		return exec.CommandContext(ctx, exe, "-e", script, "--", title, defaultName), nil
	case "linux":
		for _, name := range []string{"zenity", "kdialog"} {
			exe, err := exec.LookPath(name)
			if err != nil {
				continue
			}
			if name == "zenity" {
				args := []string{"--file-selection", "--save", "--confirm-overwrite"}
				if title != "" {
					args = append(args, "--title="+title)
				}
				if defaultDir != "" || defaultName != "" {
					args = append(args, "--filename="+strings.TrimRight(defaultDir, "/\\")+"/"+defaultName)
				}
				return exec.CommandContext(ctx, exe, args...), nil
			}
			args := []string{"--getsavefilename", strings.TrimRight(defaultDir, "/\\") + "/" + defaultName}
			if title != "" {
				args = append(args, "--title", title)
			}
			return exec.CommandContext(ctx, exe, args...), nil
		}
		return nil, errors.New("neither zenity nor kdialog is installed to show the save dialog")
	default:
		return nil, errors.New("no save dialog is available on " + goos)
	}
}

func openFileCmd(ctx context.Context, goos, title, defaultDir string) (*exec.Cmd, error) {
	title = cleanDialogText(title, 120)
	defaultDir = cleanDialogText(defaultDir, 1024)
	switch goos {
	case "darwin":
		script := `on run argv
set p to item 1 of argv
if p is not "" then
  set picked to choose file with prompt p
else
  set picked to choose file
end if
return POSIX path of picked
end run`
		exe, err := exec.LookPath("osascript")
		if err != nil {
			return nil, errors.New("osascript is not available to show the file dialog")
		}
		return exec.CommandContext(ctx, exe, "-e", script, "--", title), nil
	case "linux":
		for _, name := range []string{"zenity", "kdialog"} {
			exe, err := exec.LookPath(name)
			if err != nil {
				continue
			}
			if name == "zenity" {
				args := []string{"--file-selection", "--separator=\n"}
				if title != "" {
					args = append(args, "--title="+title)
				}
				if defaultDir != "" {
					args = append(args, "--filename="+strings.TrimRight(defaultDir, "/\\")+"/")
				}
				return exec.CommandContext(ctx, exe, args...), nil
			}
			args := []string{"--getopenfilename", "."}
			if title != "" {
				args = append(args, "--title", title)
			}
			return exec.CommandContext(ctx, exe, args...), nil
		}
		return nil, errors.New("neither zenity nor kdialog is installed to show the file dialog")
	default:
		return nil, errors.New("no file dialog is available on " + goos)
	}
}

func (HostDialogs) PickFolder(ctx context.Context, title, defPath string) (string, error) {
	cmd, err := chooseFolderCmd(ctx, runtime.GOOS, title, defPath)
	return runPicker(ctx, cmd, err)
}

func (HostDialogs) SavePath(ctx context.Context, title, name, dir string) (string, error) {
	cmd, err := saveDialogCmd(ctx, runtime.GOOS, title, name, dir)
	return runPicker(ctx, cmd, err)
}

func (HostDialogs) OpenFile(ctx context.Context, title, dir string) (string, error) {
	cmd, err := openFileCmd(ctx, runtime.GOOS, title, dir)
	return runPicker(ctx, cmd, err)
}

func runPicker(ctx context.Context, cmd *exec.Cmd, err error) (string, error) {
	if err != nil {
		return "", err
	}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", nil
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(strings.TrimSpace(string(out))) == 0 {
			return "", nil // closed without choosing
		}
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if path := strings.TrimSpace(line); path != "" {
			return path, nil
		}
	}
	return "", nil
}
