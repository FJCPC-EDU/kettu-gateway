package kettubridge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// chooseFolderCmd builds the command that shows the system folder picker
// without a shell: arguments and environment only, never an interpolated
// string. Windows uses PowerShell's FolderBrowserDialog with the title and
// starting folder passed through the environment; macOS uses osascript;
// Linux uses zenity or kdialog. A host without any of them answers an error,
// which bridge.chooseFolder reports as -32000 so the page falls back to the
// typed-path field.
func chooseFolderCmd(ctx context.Context, goos, title, defPath string) (*exec.Cmd, error) {
	title = cleanDialogText(title, 120)
	defPath = cleanDialogText(defPath, 1024)
	switch goos {
	case "windows":
		const ps = `Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.FolderBrowserDialog; ` +
			`if ($env:KG_DLG_TITLE) { $d.Description = $env:KG_DLG_TITLE }; ` +
			`if ($env:KG_DLG_DEFAULT -and (Test-Path -LiteralPath $env:KG_DLG_DEFAULT)) { $d.SelectedPath = $env:KG_DLG_DEFAULT }; ` +
			`if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.SelectedPath) } else { exit 1 }`
		exe, err := exec.LookPath("powershell.exe")
		if err != nil {
			return nil, errors.New("powershell.exe is not available to show the folder picker")
		}
		cmd := exec.CommandContext(ctx, exe, "-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden", "-Command", ps)
		cmd.Env = append(cleanEnv("KG_DLG_TITLE", "KG_DLG_DEFAULT"), "KG_DLG_TITLE="+title, "KG_DLG_DEFAULT="+defPath)
		return cmd, nil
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

// saveDialogCmd builds the command for a native "Save as" dialog: arguments
// and environment only, never an interpolated string. Windows uses
// PowerShell's SaveFileDialog (the dialog itself asks before replacing an
// existing file); macOS uses osascript; Linux uses zenity or kdialog.
func saveDialogCmd(ctx context.Context, goos, title, defaultName, defaultDir string) (*exec.Cmd, error) {
	title = cleanDialogText(title, 120)
	defaultName = cleanDialogText(defaultName, 200)
	defaultDir = cleanDialogText(defaultDir, 1024)
	switch goos {
	case "windows":
		const ps = `Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.SaveFileDialog; ` +
			`if ($env:KG_DLG_TITLE) { $d.Title = $env:KG_DLG_TITLE }; ` +
			`if ($env:KG_DLG_DEFAULT) { $d.FileName = $env:KG_DLG_DEFAULT }; ` +
			`if ($env:KG_DLG_DIR -and (Test-Path -LiteralPath $env:KG_DLG_DIR)) { $d.InitialDirectory = $env:KG_DLG_DIR }; ` +
			`if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.FileName) } else { exit 1 }`
		exe, err := exec.LookPath("powershell.exe")
		if err != nil {
			return nil, errors.New("powershell.exe is not available to show the save dialog")
		}
		cmd := exec.CommandContext(ctx, exe, "-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden", "-Command", ps)
		cmd.Env = append(cleanEnv("KG_DLG_TITLE", "KG_DLG_DEFAULT", "KG_DLG_DIR"),
			"KG_DLG_TITLE="+title, "KG_DLG_DEFAULT="+defaultName, "KG_DLG_DIR="+defaultDir)
		return cmd, nil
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

// savePathCommand is the real host's save dialog: it builds the platform
// command, runs it and reads the chosen file path from stdout ("" on
// cancel, error when the dialog cannot be started).
func savePathCommand(ctx context.Context, title, defaultName, defaultDir string) (string, error) {
	cmd, err := saveDialogCmd(ctx, runtime.GOOS, title, defaultName, defaultDir)
	if err != nil {
		return "", err
	}
	out, runErr := runDialogCmd(cmd)
	if runErr != nil {
		if ctx.Err() != nil || len(strings.TrimSpace(string(out))) == 0 {
			return "", nil
		}
		return "", runErr
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for _, ln := range lines {
		if s := strings.TrimSpace(ln); s != "" {
			return s, nil
		}
	}
	return "", nil
}

// openFileCmd builds the command for a native "Open file" dialog: arguments
// and environment only, never an interpolated string. Windows uses
// PowerShell's OpenFileDialog; macOS uses osascript; Linux uses zenity or
// kdialog.
func openFileCmd(ctx context.Context, goos, title, defaultDir string) (*exec.Cmd, error) {
	title = cleanDialogText(title, 120)
	defaultDir = cleanDialogText(defaultDir, 1024)
	switch goos {
	case "windows":
		const ps = `Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.OpenFileDialog; ` +
			`if ($env:KG_DLG_TITLE) { $d.Title = $env:KG_DLG_TITLE }; ` +
			`if ($env:KG_DLG_DEFAULT -and (Test-Path -LiteralPath $env:KG_DLG_DEFAULT)) { $d.InitialDirectory = $env:KG_DLG_DEFAULT }; ` +
			`if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.FileName) } else { exit 1 }`
		exe, err := exec.LookPath("powershell.exe")
		if err != nil {
			return nil, errors.New("powershell.exe is not available to show the file dialog")
		}
		cmd := exec.CommandContext(ctx, exe, "-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden", "-Command", ps)
		cmd.Env = append(cleanEnv("KG_DLG_TITLE", "KG_DLG_DEFAULT"), "KG_DLG_TITLE="+title, "KG_DLG_DEFAULT="+defaultDir)
		return cmd, nil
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

// openFilePathCommand runs the open dialog and returns the chosen file
// path ("" on cancel).
func openFilePathCommand(ctx context.Context, title, defaultDir string) (string, error) {
	cmd, err := openFileCmd(ctx, runtime.GOOS, title, defaultDir)
	if err != nil {
		return "", err
	}
	out, runErr := runDialogCmd(cmd)
	if runErr != nil {
		if ctx.Err() != nil || len(strings.TrimSpace(string(out))) == 0 {
			return "", nil
		}
		return "", runErr
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for _, ln := range lines {
		if s := strings.TrimSpace(ln); s != "" {
			return s, nil
		}
	}
	return "", nil
}

// cleanEnv is os.Environ() without the named variables, so a stale value
// from the caller's environment never reaches the dialog.
func cleanEnv(names ...string) []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+len(names))
	skip := make(map[string]bool, len(names))
	for _, n := range names {
		skip[strings.ToUpper(n)] = true
	}
	for _, kv := range env {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if skip[strings.ToUpper(key)] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// runDialogCmd runs the picker command to its end and returns its stdout.
// It is a variable so tests can stand in for the real dialog process.
var runDialogCmd = func(cmd *exec.Cmd) ([]byte, error) { return cmd.Output() }

// chooseFolderCommand is the real host's picker: it builds the platform
// command, runs it and reads the picked folder from stdout. A cancelled
// dialog (non-zero exit, killed because the caller went away, or an empty
// answer) returns "" (cancelled); a dialog that cannot be started is an
// error.
func chooseFolderCommand(ctx context.Context, title, defPath string) (string, error) {
	cmd, err := chooseFolderCmd(ctx, runtime.GOOS, title, defPath)
	if err != nil {
		return "", err
	}
	out, runErr := runDialogCmd(cmd)
	if runErr != nil {
		if ctx.Err() != nil {
			return "", nil
		}
		// The user closing the dialog is the normal "cancelled" case: the
		// script exits non-zero with nothing on stdout.
		if len(strings.TrimSpace(string(out))) == 0 {
			return "", nil
		}
		return "", runErr
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for _, ln := range lines {
		if s := strings.TrimSpace(ln); s != "" {
			return s, nil
		}
	}
	return "", nil
}
