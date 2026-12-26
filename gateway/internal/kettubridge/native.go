package kettubridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

var (
	execLookPath = exec.LookPath
	runtimeGOOS  = runtime.GOOS
)

// Tier 3 (0.3.0): native host capabilities the Tier 2 QuickJS sandbox cannot
// reach on its own — LAN interface discovery, a native folder picker, native
// "save as" exports and revealing a saved file in the system file manager.

// Dialogs is the native dialog implementation of the kettugw process.
// HostDialogs implements it (system folder picker and save dialog); tests
// substitute a fake.
type Dialogs interface {
	// PickFolder asks for a folder in the system's picker: "" when the
	// user cancels. ctx bounds the dialog; a cancelled context answers "".
	PickFolder(ctx context.Context, title, defaultPath string) (string, error)
	// SavePath asks where to save a file (a native "Save as" dialog):
	// defaultName is the suggested file name, defaultDir the folder it
	// starts in. "" when the user cancels.
	SavePath(ctx context.Context, title, defaultName, defaultDir string) (string, error)
	// OpenFile asks for one file to read (a native "Open" dialog):
	// "" when the user cancels.
	OpenFile(ctx context.Context, title, defaultDir string) (string, error)
}

// HostDialogs is the process's real dialogs: Windows.chooseFolder /
// savePathCommand / openFilePathCommand (PowerShell dialogs on Windows,
// osascript on macOS, zenity/kdialog on Linux). Its gui.Windows ChooseFolder
// stays the headless no-op because the GUI interface has no caller context.
type HostDialogs struct{}

func (HostDialogs) PickFolder(ctx context.Context, title, defaultPath string) (string, error) {
	return Windows{}.chooseFolder(ctx, title, defaultPath)
}

func (HostDialogs) SavePath(ctx context.Context, title, defaultName, defaultDir string) (string, error) {
	return savePathCommand(ctx, title, defaultName, defaultDir)
}

func (HostDialogs) OpenFile(ctx context.Context, title, defaultDir string) (string, error) {
	return openFilePathCommand(ctx, title, defaultDir)
}

// FolderPicker is the dialogs value a Bridge uses when Options.Dialogs is
// nil; cmd/kettugw keeps the default (HostDialogs).
var FolderPicker Dialogs = HostDialogs{}

// runDialog serialises system dialogs (one at a time): the second request
// answers -32001 conflict instead of queueing a second dialog.
func runDialog(mu *sync.Mutex, fn func() (string, error)) (string, error) {
	if !mu.TryLock() {
		return "", rpcError(CodeConflict, "another system dialog is already open", nil)
	}
	defer mu.Unlock()
	return fn()
}

// saveFileMaxBytes bounds bridge.saveFile content (raw bytes, before the
// base64 the JSON-RPC frame carries; the host's 1 MiB message limit applies
// to the frame itself, so callers stream larger files in parts).
const saveFileMaxBytes = 24 << 20

var stdBase64 = base64.StdEncoding

// LanAddressInfo is one usable LAN IPv4 address of this computer: the
// address, an http URL on the current gateway port, how Magpie classifies
// it ("local" network or "internet"), and the interface it belongs to.
type LanAddressInfo struct {
	Address   string `json:"address"`
	URL       string `json:"url"`
	Kind      string `json:"kind"`
	Interface string `json:"interface,omitempty"`
}

// LanInterface is one up, non-loopback interface's IPv4 addresses.
type LanInterface struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
}

// LanNetwork is the answer of bridge.lan and is merged into gateway.status
// as its "network" field, so a page can show the real LAN addresses (the
// gateway's /api/providers and /api/settings only list them while LAN
// sharing is on).
type LanNetwork struct {
	Hostname    string           `json:"hostname"`
	Interfaces  []LanInterface   `json:"interfaces"`
	Addresses   []LanAddressInfo `json:"addresses"`
	Primary     string           `json:"primary"`
	PrimaryURL  string           `json:"primaryUrl"`
	GatewayPort int              `json:"gatewayPort"`
	LANEnabled  bool             `json:"lanEnabled"`
}

// ifaceLister lists this computer's up, non-loopback interfaces with their
// IPv4 addresses; a variable so tests can pin a machine's network shape.
var ifaceLister = listHostInterfaces

func listHostInterfaces() []LanInterface {
	out := []LanInterface{}
	ifs, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		var v4 []string
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				v4 = append(v4, n.IP.String())
			}
		}
		if len(v4) > 0 {
			out = append(out, LanInterface{Name: i.Name, Addresses: v4})
		}
	}
	return out
}

// lanHostsFn is Magpie's gateway.LANHosts (private, CGNAT/Tailscale, public
// first-to-last, proxy TUNs and host-only VM bridges left out); a variable
// for tests.
var lanHostsFn = gateway.LANHosts

// dialogsBusy serialises pickers: one system dialog at a time. The second
// request answers -32001 conflict instead of queueing a second dialog.
var dialogsMu sync.Mutex

func (b *Bridge) picker() Dialogs {
	if b.dialogs != nil {
		return b.dialogs
	}
	return FolderPicker
}

// buildLanNetwork reads the host's interfaces with the same filter Magpie's
// gateway.LANHosts uses and joins every entry with the current gateway port.
func buildLanNetwork() LanNetwork {
	host, _ := os.Hostname()
	port := gatewayPort()
	hosts := append([]string(nil), lanHostsFn()...)
	ifaces := make([]LanInterface, 0, 4)
	ifaces = append(ifaces, ifaceLister()...)
	names := map[string]string{}
	ifaceAddrs := map[string]bool{}
	for _, ni := range ifaces {
		for _, a := range ni.Addresses {
			names[a] = ni.Name
			ifaceAddrs[a] = true
		}
	}
	infos := make([]LanAddressInfo, 0, len(hosts))
	for _, h := range hosts {
		u := "http://" + net.JoinHostPort(h, port)
		infos = append(infos, LanAddressInfo{Address: h, URL: u, Kind: gateway.URLKind(u), Interface: names[h]})
	}
	// Interfaces with an address Magpie's filter leaves out (a VM bridge, a
	// proxy TUN, a link-local 169.254 address) still appear in Interfaces,
	// so the page can explain why they are not offered.
	out := LanNetwork{
		Hostname:    host,
		Interfaces:  ifaces,
		Addresses:   infos,
		GatewayPort: parseIntOr(port, DefaultPort),
		LANEnabled:  settings.Load().LAN,
	}
	if len(infos) > 0 {
		out.Primary = infos[0].Address
		out.PrimaryURL = infos[0].URL
	}
	return out
}

func parseIntOr(s string, def int) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int(c-'0')
	}
	if n == 0 {
		return def
	}
	return n
}

// Capabilities is the answer of bridge.capabilities (0.3.0): what native
// host features this kettugw build and this computer have, so the console
// can show or hide its native buttons instead of failing on click.
type Capabilities struct {
	Tier           int      `json:"tier"`
	Version        string   `json:"version"`
	Platform       string   `json:"platform"`
	FolderPicker   bool     `json:"folderPicker"`
	SaveDialog     bool     `json:"saveDialog"`
	OpenFileDialog bool     `json:"openFileDialog"`
	SaveFile       bool     `json:"saveFile"`
	ReadFile       bool     `json:"readFile"`
	RevealPath     bool     `json:"revealPath"`
	LanInfo        bool     `json:"lanInfo"`
	Dialogs        []string `json:"dialogs"` // what the picker runs: powershell | osascript | zenity | kdialog
}

// dialogBackend names the native dialog program available on this host, ""
// when none (so the page falls back to typed paths).
func dialogBackend(goos string, look func(string) (string, error)) string {
	switch goos {
	case "windows":
		if _, err := look("powershell.exe"); err == nil {
			return "powershell"
		}
	case "darwin":
		if _, err := look("osascript"); err == nil {
			return "osascript"
		}
	case "linux":
		for _, n := range []string{"zenity", "kdialog"} {
			if _, err := look(n); err == nil {
				return n
			}
		}
	}
	return ""
}

// dialogLook is exec.LookPath, a variable so tests can pin a host.
var dialogLook = execLookPath

var (
	dialogGoos   = runtimeGOOS
	dialogLookup = dialogLook
)

func (b *Bridge) handleCapabilities(raw json.RawMessage) (Capabilities, error) {
	var params struct{}
	if err := decodeParams(raw, &params); err != nil {
		return Capabilities{}, err
	}
	backend := dialogBackend(dialogGoos, dialogLookup)
	dialogs := []string{}
	if backend != "" {
		dialogs = append(dialogs, backend)
	}
	hasDialogs := backend != ""
	return Capabilities{
		Tier:           3,
		Version:        b.version,
		Platform:       dialogGoos,
		FolderPicker:   hasDialogs,
		SaveDialog:     hasDialogs,
		OpenFileDialog: hasDialogs,
		SaveFile:       true,
		ReadFile:       true,
		RevealPath:     true,
		LanInfo:        true,
		Dialogs:        dialogs,
	}, nil
}

func (b *Bridge) handleLan(raw json.RawMessage) (LanNetwork, error) {
	var params struct{}
	if err := decodeParams(raw, &params); err != nil {
		return LanNetwork{}, err
	}
	return buildLanNetwork(), nil
}

// handleChooseFolder opens the system folder picker (Windows: the shell's
// IFileOpenDialog with FOS_PICKFOLDERS; macOS/Linux: osascript, zenity or
// kdialog, the same helpers the vendored core's desktop dialogs use). It
// answers {path, canceled}: {path:"", canceled:true} when the user closes
// the dialog, -32000 when no picker can be shown on this host, and -32001
// when another picker is already open. The request's context (a timeout or
// a cancelled frame) closes the dialog.
func (b *Bridge) handleChooseFolder(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var params struct {
		Title       string `json:"title"`
		DefaultPath string `json:"defaultPath"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	title := cleanDialogText(params.Title, 120)
	if title == "" {
		title = "Choose a folder"
	}
	def := cleanDialogText(params.DefaultPath, 1024)
	picker := b.picker()
	if picker == nil {
		return nil, rpcError(CodeInternal, "no native folder picker is available on this host", nil)
	}
	if !dialogsMu.TryLock() {
		return nil, rpcError(CodeConflict, "another folder picker is already open", nil)
	}
	defer dialogsMu.Unlock()
	return b.runPickFolder(ctx, picker, title, def)
}

// runPickFolder is handleChooseFolder with the dialog lock held.
func (b *Bridge) runPickFolder(ctx context.Context, picker Dialogs, title, def string) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return map[string]any{"path": "", "canceled": true}, nil
	}
	// The user may take a while in the dialog: five minutes at most, and the
	// dialog closes as soon as the caller goes away.
	pickCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	dir, err := picker.PickFolder(pickCtx, title, def)
	if ctx.Err() != nil {
		return map[string]any{"path": "", "canceled": true}, nil
	}
	if err != nil {
		return nil, err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return map[string]any{"path": "", "canceled": true}, nil
	}
	return map[string]any{"path": dir, "canceled": false}, nil
}

// handleSaveDialog opens the native "Save as" dialog and answers
// {path, canceled}: the destination the page then writes through
// bridge.saveFile. It runs the same one-dialog-at-a-time rule and five
// minute cap as bridge.chooseFolder.
func (b *Bridge) handleSaveDialog(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var params struct {
		Title       string `json:"title"`
		DefaultName string `json:"defaultName"`
		DefaultDir  string `json:"defaultDir"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	title := cleanDialogText(params.Title, 120)
	if title == "" {
		title = "Save file"
	}
	name := cleanDialogText(params.DefaultName, 200)
	if strings.ContainsAny(name, `/\:*?"<>|`) {
		return nil, invalidParams("defaultName", "defaultName must be a file name, not a path")
	}
	dir := cleanDialogText(params.DefaultDir, 1024)
	picker := b.picker()
	if picker == nil {
		return nil, rpcError(CodeInternal, "no native save dialog is available on this host", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, err := runDialog(&dialogsMu, func() (string, error) {
		pickCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		p, err := picker.SavePath(pickCtx, title, name, dir)
		if err != nil && ctx.Err() == nil {
			return "", rpcError(CodeInternal, "save dialog failed: "+err.Error(), nil)
		}
		return p, err
	})
	if err != nil {
		var re *RPCError
		if errors.As(err, &re) {
			return nil, re
		}
		return nil, rpcError(CodeInternal, "save dialog failed: "+err.Error(), nil)
	}
	path = strings.TrimSpace(path)
	if ctx.Err() != nil || path == "" {
		return map[string]any{"path": "", "canceled": true}, nil
	}
	return map[string]any{"path": path, "canceled": false}, nil
}

// allowReadMaxBytes bounds bridge.readFile content.
const allowReadMaxBytes = 8 << 20

// handleOpenDialog opens the native "Open file" dialog and answers
// {path, canceled}: the file the page then reads with bridge.readFile.
func (b *Bridge) handleOpenDialog(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var params struct {
		Title      string `json:"title"`
		DefaultDir string `json:"defaultDir"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	title := cleanDialogText(params.Title, 120)
	if title == "" {
		title = "Open file"
	}
	dir := cleanDialogText(params.DefaultDir, 1024)
	picker := b.picker()
	if picker == nil {
		return nil, rpcError(CodeInternal, "no native file dialog is available on this host", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, err := runDialog(&dialogsMu, func() (string, error) {
		pickCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		p, err := picker.OpenFile(pickCtx, title, dir)
		if err != nil && ctx.Err() == nil {
			return "", rpcError(CodeInternal, "file dialog failed: "+err.Error(), nil)
		}
		return p, err
	})
	if err != nil {
		var re *RPCError
		if errors.As(err, &re) {
			return nil, re
		}
		return nil, rpcError(CodeInternal, "file dialog failed: "+err.Error(), nil)
	}
	path = strings.TrimSpace(path)
	if ctx.Err() != nil || path == "" {
		return map[string]any{"path": "", "canceled": true}, nil
	}
	return map[string]any{"path": path, "canceled": false}, nil
}

// handleReadFile reads a text or binary file the user chose through a
// native dialog (never an arbitrary page-supplied path: the page passes the
// path bridge.openDialog answered). It answers {ok, path, bytes, base64}
// (or text for UTF-8 files); files over the 8 MiB cap are refused.
func (b *Bridge) handleReadFile(raw json.RawMessage) (map[string]any, error) {
	var params struct {
		Path string `json:"path"`
		As   string `json:"as"` // "text" | "base64" (default: base64 unless valid UTF-8)
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	p := strings.TrimSpace(params.Path)
	if p == "" || strings.ContainsAny(p, "\x00\r\n") || !filepath.IsAbs(p) {
		return nil, invalidParams("path", "path must be an absolute file path")
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, rpcError(CodeNotFound, "file does not exist: "+p, nil)
	}
	if fi.IsDir() {
		return nil, invalidParams("path", "path is a folder")
	}
	if fi.Size() > allowReadMaxBytes {
		return nil, invalidParams("path", fmt.Sprintf("file is %d bytes, over the %d byte limit", fi.Size(), allowReadMaxBytes))
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, rpcError(CodeInternal, "read file: "+err.Error(), nil)
	}
	out := map[string]any{"ok": true, "path": p, "bytes": len(data)}
	asText := params.As == "text" || (params.As == "" && looksLikeText(data))
	if asText {
		out["text"] = string(data)
	} else {
		out["base64"] = stdBase64.EncodeToString(data)
	}
	return out, nil
}

// looksLikeText reports whether data is valid UTF-8 text the console can
// read back as text.
func looksLikeText(data []byte) bool { return utf8.Valid(data) }

// pluginsChoose answers POST /api/plugins/choose (the Plugins page's browse
// button): the same {dir} JSON the vendored route returns, with the bridge's
// context-bound picker (a cancel frame closes the dialog; a host with no
// picker answers an HTTP 500 error JSON like the vendored fail()).
func (b *Bridge) pluginsChoose(ctx context.Context) (any, error) {
	picker := b.picker()
	if picker == nil {
		return httpInlineResponse{Status: 500, Headers: map[string]string{"content-type": "application/json"}, Body: `{"error":"no native folder picker is available on this host"}`}, nil
	}
	if !dialogsMu.TryLock() {
		return httpInlineResponse{Status: 409, Headers: map[string]string{"content-type": "application/json"}, Body: `{"error":"another folder picker is already open"}`}, nil
	}
	defer dialogsMu.Unlock()
	out, err := b.runPickFolder(ctx, picker, "Choose a plugin folder", "")
	if err != nil {
		return httpInlineResponse{Status: 500, Headers: map[string]string{"content-type": "application/json"}, Body: `{"error":` + jsonQuote(err.Error()) + `}`}, nil
	}
	dir, _ := out["path"].(string)
	body, _ := json.Marshal(map[string]string{"dir": dir})
	return httpInlineResponse{Status: 200, Headers: map[string]string{"content-type": "application/json"}, Body: string(body)}, nil
}

func jsonQuote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// cleanDialogText sanitises a dialog title, suggested name or starting
// folder: control characters (NUL, CR, LF, TAB, ...) become spaces, runs of
// whitespace collapse, and the result is trimmed and capped.
func cleanDialogText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}

// handleSaveFile writes text or base64 bytes to the file path the user
// chose (a native "Save as" dialog's answer or a folder the user picked).
// The parent folder must exist; an existing file is only replaced with
// overwrite:true. Answer: {ok, path, bytes, overwritten}.
func (b *Bridge) handleSaveFile(raw json.RawMessage) (map[string]any, error) {
	var params struct {
		Path      string `json:"path"`
		Name      string `json:"name"`
		Text      string `json:"text"`
		Base64    string `json:"base64"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, invalidParams("params", "invalid bridge.saveFile params: "+err.Error())
	}
	if params.Text != "" && params.Base64 != "" {
		return nil, invalidParams("base64", "give either text or base64, not both")
	}
	path, err := safeSavePath(params.Path, params.Name)
	if err != nil {
		return nil, invalidParams("path", err.Error())
	}
	if params.Text == "" && params.Base64 == "" {
		return nil, invalidParams("text", "text or base64 content is required")
	}
	var data []byte
	if params.Base64 != "" {
		if len(params.Base64) > saveFileMaxBytes*4/3+8 {
			return nil, invalidParams("base64", fmt.Sprintf("content is over the %d byte limit", saveFileMaxBytes))
		}
		decoded, derr := decodeBase64Lenient(params.Base64)
		if derr != nil {
			return nil, invalidParams("base64", "content is not valid base64")
		}
		data = decoded
	} else {
		data = []byte(params.Text)
	}
	if len(data) > saveFileMaxBytes {
		return nil, invalidParams("text", fmt.Sprintf("content is over the %d byte limit", saveFileMaxBytes))
	}
	dir := filepath.Dir(path)
	if fi, serr := os.Stat(dir); serr != nil || !fi.IsDir() {
		return nil, rpcError(CodeNotFound, "folder does not exist: "+dir, nil)
	}
	overwritten := false
	if fi, serr := os.Stat(path); serr == nil {
		if fi.IsDir() {
			return nil, invalidParams("path", "path is a folder")
		}
		if !params.Overwrite {
			return nil, rpcError(CodeConflict, "file already exists: "+path, nil)
		}
		overwritten = true
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return nil, rpcError(CodeInternal, "save file: "+err.Error(), nil)
	}
	return map[string]any{"ok": true, "path": path, "bytes": len(data), "overwritten": overwritten}, nil
}

// handleOpenPath reveals a file or folder in the system file manager (or
// opens it with the default app), for a path that exists on this computer.
func (b *Bridge) handleOpenPath(raw json.RawMessage) (map[string]any, error) {
	var params struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	p := strings.TrimSpace(params.Path)
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return nil, invalidParams("path", "path is required")
	}
	if _, err := os.Stat(p); err != nil {
		return nil, rpcError(CodeNotFound, "path does not exist: "+p, nil)
	}
	mode := params.Mode
	if mode != "open" {
		mode = "reveal"
	}
	if b.revealPath != nil {
		if err := b.revealPath(p); err != nil {
			return nil, rpcError(CodeInternal, "reveal: "+err.Error(), nil)
		}
		return map[string]any{"ok": true, "path": p, "mode": mode}, nil
	}
	if err := (Windows{}).OpenFolder(p); err != nil {
		return nil, rpcError(CodeInternal, "reveal: "+err.Error(), nil)
	}
	return map[string]any{"ok": true, "path": p, "mode": mode}, nil
}

// safeSavePath validates the save destination: an absolute path to a file.
// When path is empty, Name is saved into the user's Downloads folder.
func safeSavePath(rawPath, rawName string) (string, error) {
	p := strings.TrimSpace(strings.ReplaceAll(rawPath, "\x00", ""))
	if p == "" {
		name := strings.TrimSpace(strings.ReplaceAll(rawName, "\x00", ""))
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\|:<>"?*`) {
			return "", fmt.Errorf("path is required")
		}
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("path is required")
		}
		p = filepath.Join(home, "Downloads", name)
	}
	if strings.ContainsAny(p, "\r\n") || !filepath.IsAbs(p) {
		return "", fmt.Errorf("path must be an absolute file path")
	}
	return filepath.Clean(p), nil
}

func decodeBase64Lenient(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && strings.HasSuffix(s, "=") {
		return stdBase64.DecodeString(s)
	}
	return base64.RawStdEncoding.DecodeString(s)
}
