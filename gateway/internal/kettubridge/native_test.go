package kettubridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDialogs is a Dialogs implementation for tests: PickFolder/SavePath
// return canned values, errors or block until their ctx is cancelled.
type fakeDialogs struct {
	folder     string
	folderErr  error
	savePath   string
	saveErr    error
	openFile   string
	openErr    error
	block      chan struct{}
	lastTitle  string
	lastDef    string
	lastName   string
	lastDir    string
	blockCalls chan struct{}
}

func (f *fakeDialogs) PickFolder(ctx context.Context, title, def string) (string, error) {
	f.lastTitle, f.lastDef = title, def
	if f.block != nil {
		if f.blockCalls != nil {
			select {
			case f.blockCalls <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-f.block:
		}
	}
	return f.folder, f.folderErr
}

func (f *fakeDialogs) SavePath(ctx context.Context, title, name, dir string) (string, error) {
	f.lastTitle, f.lastName, f.lastDir = title, name, dir
	if f.block != nil {
		if f.blockCalls != nil {
			select {
			case f.blockCalls <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-f.block:
		}
	}
	return f.savePath, f.saveErr
}

func (f *fakeDialogs) OpenFile(ctx context.Context, title, dir string) (string, error) {
	f.lastTitle, f.lastDir = title, dir
	if f.block != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-f.block:
		}
	}
	return f.openFile, f.openErr
}

func newNativeTestBridge(t *testing.T, d Dialogs) *Bridge {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("MAGPIE_ADDR", "")
	magpieDir := filepath.Join(dir, "magpie")
	if err := os.MkdirAll(magpieDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(magpieDir, "settings.json"), []byte(`{"port":18425}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := New(Options{DataDir: dir, Version: "0.3.0", Dialogs: d})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLanNetworkListsInterfacesAndAddresses(t *testing.T) {
	wasHosts, wasIfaces := lanHostsFn, ifaceLister
	t.Cleanup(func() { lanHostsFn, ifaceLister = wasHosts, wasIfaces })
	lanHostsFn = func() []string { return []string{"192.168.1.23", "100.64.0.9", "203.0.113.7"} }
	ifaceLister = func() []LanInterface {
		return []LanInterface{
			{Name: "Ethernet", Addresses: []string{"192.168.1.23"}},
			{Name: "Tailscale", Addresses: []string{"100.64.0.9"}},
			{Name: "vEthernet (WSL)", Addresses: []string{"172.20.0.1"}},
		}
	}
	b := newNativeTestBridge(t, &fakeDialogs{})
	res, rpcErr := rpcCall(t, b, "bridge.lan", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("bridge.lan error: %+v", rpcErr)
	}
	var net LanNetwork
	if err := json.Unmarshal(res, &net); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, res)
	}
	if len(net.Addresses) != 3 {
		t.Fatalf("addresses = %+v", net.Addresses)
	}
	if net.Primary != "192.168.1.23" || net.PrimaryURL != "http://192.168.1.23:18425" {
		t.Fatalf("primary = %q %q", net.Primary, net.PrimaryURL)
	}
	if net.Addresses[0].Kind != "local" || net.Addresses[0].Interface != "Ethernet" {
		t.Fatalf("first address = %+v", net.Addresses[0])
	}
	if net.Addresses[1].Kind != "local" || net.Addresses[2].Kind != "internet" {
		t.Fatalf("address kinds = %+v", net.Addresses)
	}
	if len(net.Interfaces) != 3 || net.Interfaces[2].Name != "vEthernet (WSL)" {
		t.Fatalf("interfaces = %+v", net.Interfaces)
	}
	if net.GatewayPort != 18425 || net.Hostname == "" {
		t.Fatalf("port/hostname = %d %q", net.GatewayPort, net.Hostname)
	}

	// gateway.status carries the same network block while LAN is off.
	st, rpcErr := rpcCall(t, b, "gateway.status", nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var gs GatewayState
	if err := json.Unmarshal(st, &gs); err != nil {
		t.Fatal(err)
	}
	if gs.Network == nil || gs.Network.Primary != "192.168.1.23" || gs.LANEnabled {
		t.Fatalf("gateway.status network = %+v (lanEnabled=%v)", gs.Network, gs.LANEnabled)
	}
}

func TestLanNetworkWithoutAddresses(t *testing.T) {
	wasHosts, wasIfaces := lanHostsFn, ifaceLister
	t.Cleanup(func() { lanHostsFn, ifaceLister = wasHosts, wasIfaces })
	lanHostsFn = func() []string { return nil }
	ifaceLister = func() []LanInterface { return nil }
	net := buildLanNetwork()
	if net.Addresses == nil || len(net.Addresses) != 0 || net.Primary != "" || net.PrimaryURL != "" {
		t.Fatalf("empty network = %+v", net)
	}
	if net.Interfaces == nil {
		t.Fatalf("interfaces must be an empty array, not null")
	}
}

func TestChooseFolderAnswersPickedAndCanceled(t *testing.T) {
	d := &fakeDialogs{folder: `C:\plugins\demo`}
	b := newNativeTestBridge(t, d)
	res, rpcErr := rpcCall(t, b, "bridge.chooseFolder", map[string]any{"title": "Choose a folder", "defaultPath": `C:\plugins`})
	if rpcErr != nil {
		t.Fatalf("chooseFolder error: %+v", rpcErr)
	}
	var out struct {
		Path     string `json:"path"`
		Canceled bool   `json:"canceled"`
	}
	_ = json.Unmarshal(res, &out)
	if out.Path != `C:\plugins\demo` || out.Canceled {
		t.Fatalf("picked = %+v", out)
	}
	if d.lastTitle != "Choose a folder" || d.lastDef != `C:\plugins` {
		t.Fatalf("dialog args = %q %q", d.lastTitle, d.lastDef)
	}

	// Cancel: the picker returns "" -> canceled answer, not an error.
	d.folder = ""
	res, rpcErr = rpcCall(t, b, "bridge.chooseFolder", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("cancelled chooseFolder error: %+v", rpcErr)
	}
	_ = json.Unmarshal(res, &out)
	if out.Path != "" || !out.Canceled {
		t.Fatalf("cancel = %+v", out)
	}
	if d.lastTitle != "Choose a folder" {
		t.Fatalf("default title = %q", d.lastTitle)
	}

	// Picker failure -> -32000 with the reason, so the page can fall back.
	d.folderErr = errors.New("zenity missing")
	if _, rpcErr := rpcCall(t, b, "bridge.chooseFolder", map[string]any{}); rpcErr == nil || rpcErr.Code != CodeInternal || !strings.Contains(rpcErr.Message, "zenity missing") {
		t.Fatalf("picker error = %+v", rpcErr)
	}
}

func TestChooseFolderConflictAndCancelWhileOpen(t *testing.T) {
	d := &fakeDialogs{block: make(chan struct{}), blockCalls: make(chan struct{}, 1)}
	b := newNativeTestBridge(t, d)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan *rpcResponse, 1)
	go func() {
		line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "dlg-1", "method": "bridge.chooseFolder", "params": map[string]any{}})
		done <- b.handleLine(ctx, line)
	}()
	select {
	case <-d.blockCalls:
	case <-time.After(3 * time.Second):
		t.Fatal("dialog did not open")
	}

	// A second request while the first dialog is open answers -32001 conflict.
	line2, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "dlg-2", "method": "bridge.chooseFolder", "params": map[string]any{}})
	resp2 := b.handleLine(ctx, line2)
	if resp2 == nil || resp2.Error == nil || resp2.Error.Code != CodeConflict {
		t.Fatalf("second dialog = %+v", resp2)
	}

	// A cancel notification naming the first request cancels it and it answers
	// a cancelled result at once.
	lineCancel, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "cancel", "params": map[string]any{"id": "dlg-1"}})
	if r := b.handleLine(ctx, lineCancel); r != nil {
		t.Fatalf("cancel notification answered: %+v", r)
	}
	select {
	case resp := <-done:
		if resp == nil || resp.Error != nil {
			t.Fatalf("cancelled dialog response = %+v", resp)
		}
		var out struct {
			Path     string `json:"path"`
			Canceled bool   `json:"canceled"`
		}
		_ = json.Unmarshal(resp.Result, &out)
		if out.Path != "" || !out.Canceled {
			t.Fatalf("cancelled answer = %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled dialog did not answer")
	}
}

func TestSaveDialogReturnsPathOrCancel(t *testing.T) {
	d := &fakeDialogs{savePath: `C:\Users\me\Downloads\usage.csv`}
	b := newNativeTestBridge(t, d)
	res, rpcErr := rpcCall(t, b, "bridge.saveDialog", map[string]any{"title": "Export CSV", "defaultName": "usage.csv", "defaultDir": `C:\Users\me\Downloads`})
	if rpcErr != nil {
		t.Fatalf("saveDialog error: %+v", rpcErr)
	}
	var out struct {
		Path     string `json:"path"`
		Canceled bool   `json:"canceled"`
	}
	_ = json.Unmarshal(res, &out)
	if out.Path != `C:\Users\me\Downloads\usage.csv` || out.Canceled {
		t.Fatalf("saveDialog picked = %+v", out)
	}
	if d.lastName != "usage.csv" || d.lastDir != `C:\Users\me\Downloads` || d.lastTitle != "Export CSV" {
		t.Fatalf("save args = %q %q %q", d.lastTitle, d.lastName, d.lastDir)
	}
	d.savePath = ""
	res, _ = rpcCall(t, b, "bridge.saveDialog", map[string]any{"defaultName": "usage.csv"})
	_ = json.Unmarshal(res, &out)
	if out.Path != "" || !out.Canceled {
		t.Fatalf("saveDialog cancel = %+v", out)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.saveDialog", map[string]any{"defaultName": `..\evil.csv`}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("path-like defaultName = %+v", rpcErr)
	}
}

func TestSaveFileWritesTextAndBase64AndValidates(t *testing.T) {
	b := newNativeTestBridge(t, &fakeDialogs{})
	dir := t.TempDir()
	txt := filepath.Join(dir, "words.txt")

	// Round-trip of a base64 binary (PNG) and a plain text export.
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff}
	bin := filepath.Join(dir, "card.png")
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": bin, "base64": base64.StdEncoding.EncodeToString(png)}); rpcErr != nil {
		t.Fatalf("saveFile base64: %+v", rpcErr)
	}
	if got, _ := os.ReadFile(bin); string(got) != string(png) {
		t.Fatalf("binary content = %v", got)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": txt, "text": "alpha\nbeta\n"}); rpcErr != nil {
		t.Fatalf("saveFile text: %+v", rpcErr)
	}
	got, _ := os.ReadFile(txt)
	if string(got) != "alpha\nbeta\n" {
		t.Fatalf("file content = %q", got)
	}

	// Existing file is refused without overwrite:true.
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": txt, "text": "new"}); rpcErr == nil || rpcErr.Code != CodeConflict {
		t.Fatalf("overwrite refusal = %+v", rpcErr)
	}
	// With overwrite:true it is replaced and reported.
	res, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": txt, "text": "new", "overwrite": true})
	if rpcErr != nil {
		t.Fatalf("saveFile overwrite: %+v", rpcErr)
	}
	var out struct {
		OK          bool   `json:"ok"`
		Path        string `json:"path"`
		Bytes       int    `json:"bytes"`
		Overwritten bool   `json:"overwritten"`
	}
	_ = json.Unmarshal(res, &out)
	if !out.OK || out.Path != txt || out.Bytes != 3 || !out.Overwritten {
		t.Fatalf("overwrite result = %+v", out)
	}
	if got, _ = os.ReadFile(txt); string(got) != "new" {
		t.Fatalf("overwritten content = %q", got)
	}

	// Validation: missing folder, relative path, both contents, empty.
	missing := filepath.Join(dir, "no-such-folder", "x.txt")
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": missing, "text": "x"}); rpcErr == nil || rpcErr.Code != CodeNotFound {
		t.Fatalf("missing folder = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": "relative.txt", "text": "x"}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("relative path = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": txt, "text": "a", "base64": "YQ=="}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("both contents = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": txt}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("empty content = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.saveFile", map[string]any{"path": dir, "text": "x"}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("path is folder = %+v", rpcErr)
	}
}

func TestOpenPathRevealsExistingPath(t *testing.T) {
	b := newNativeTestBridge(t, &fakeDialogs{})
	var revealed string
	b.revealPath = func(p string) error { revealed = p; return nil }
	dir := t.TempDir()
	res, rpcErr := rpcCall(t, b, "bridge.openPath", map[string]any{"path": dir})
	if rpcErr != nil {
		t.Fatalf("openPath error: %+v", rpcErr)
	}
	var out struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(res, &out)
	if !out.OK || out.Path != dir || out.Mode != "reveal" || revealed != dir {
		t.Fatalf("openPath = %+v revealed=%q", out, revealed)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.openPath", map[string]any{"path": filepath.Join(dir, "nope")}); rpcErr == nil || rpcErr.Code != CodeNotFound {
		t.Fatalf("missing path = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.openPath", map[string]any{"path": ""}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("empty path = %+v", rpcErr)
	}
}

func TestPluginsChooseRouteUsesContextPicker(t *testing.T) {
	d := &fakeDialogs{folder: `C:\my-plugin`}
	b := newNativeTestBridge(t, d)
	res, rpcErr := rpcCall(t, b, "http.request", map[string]any{"method": "POST", "path": "/api/plugins/choose", "body": "{}"})
	if rpcErr != nil {
		t.Fatalf("http.request /api/plugins/choose: %+v", rpcErr)
	}
	var out httpInlineResponse
	if err := json.Unmarshal(res, &out); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, res)
	}
	if out.Status != 200 {
		t.Fatalf("status = %d body=%s", out.Status, out.Body)
	}
	var body struct {
		Dir string `json:"dir"`
	}
	_ = json.Unmarshal([]byte(out.Body), &body)
	if body.Dir != `C:\my-plugin` {
		t.Fatalf("dir = %q body=%s", body.Dir, out.Body)
	}
	if d.lastTitle != "Choose a plugin folder" {
		t.Fatalf("picker title = %q", d.lastTitle)
	}
	// A cancelled picker answers {"dir":""} with HTTP 200 (the page leaves
	// the field as typed).
	d.folder = ""
	res, _ = rpcCall(t, b, "http.request", map[string]any{"method": "POST", "path": "/api/plugins/choose"})
	_ = json.Unmarshal(res, &out)
	if out.Status != 200 || strings.TrimSpace(out.Body) != `{"dir":""}` {
		t.Fatalf("cancel = %d %q", out.Status, out.Body)
	}
	// A failing picker answers HTTP 500 with an error JSON (not an RPC error):
	// the page's statusErr shows it and the typed path keeps working.
	d.folderErr = errors.New("dialogs unavailable")
	res, rpcErr = rpcCall(t, b, "http.request", map[string]any{"method": "POST", "path": "/api/plugins/choose"})
	if rpcErr != nil {
		t.Fatalf("failing picker should be an HTTP answer: %+v", rpcErr)
	}
	_ = json.Unmarshal(res, &out)
	if out.Status != 500 || !strings.Contains(out.Body, "dialogs unavailable") {
		t.Fatalf("failure = %d %q", out.Status, out.Body)
	}
}

func TestCapabilitiesReportBackend(t *testing.T) {
	wasGoos, wasLook := dialogGoos, dialogLookup
	t.Cleanup(func() { dialogGoos, dialogLookup = wasGoos, wasLook })
	dialogGoos = "windows"
	dialogLookup = func(name string) (string, error) {
		if name == "powershell.exe" {
			return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil
		}
		return "", errors.New("not found")
	}
	b := newNativeTestBridge(t, &fakeDialogs{})
	caps, err := b.handleCapabilities(json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if caps.Tier != 3 || caps.Platform != "windows" || !caps.FolderPicker || !caps.SaveDialog || !caps.OpenFileDialog {
		t.Fatalf("caps = %+v", caps)
	}
	if len(caps.Dialogs) != 1 || caps.Dialogs[0] != "powershell" {
		t.Fatalf("dialogs = %v", caps.Dialogs)
	}
	// A host without any dialog program: the dialog flags are false so the
	// page hides the native buttons and keeps the typed-path fallback.
	dialogLookup = func(string) (string, error) { return "", errors.New("not found") }
	caps, _ = b.handleCapabilities(json.RawMessage("{}"))
	if caps.Tier != 3 || caps.FolderPicker || caps.SaveDialog || len(caps.Dialogs) != 0 {
		t.Fatalf("no-dialog caps = %+v", caps)
	}
}

func TestChooseFolderCmdIsArgvEnvOnly(t *testing.T) {
	ctx := context.Background()
	// Windows: title and default go through the environment, never argv.
	cmd, err := chooseFolderCmd(ctx, "windows", `a"; Remove-Item -Recurse C:\`+"\n"+`x`, `C:\Start`)
	if err != nil {
		t.Skipf("windows dialog command unavailable: %v", err)
	}
	script := strings.Join(cmd.Args, " ")
	if strings.Contains(script, "Remove-Item") || strings.Contains(script, "C:\\Start") {
		t.Fatalf("title/default interpolated into the script: %q", script)
	}
	foundTitle, foundDefault := false, false
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "KG_DLG_TITLE=") {
			foundTitle = true
		}
		if strings.HasPrefix(kv, "KG_DLG_DEFAULT=") {
			foundDefault = true
		}
	}
	if !foundTitle || !foundDefault {
		t.Fatalf("dialog env missing: %v", cmd.Env)
	}
	if err := ctx.Err(); err != nil {
		t.Fatal(err)
	}
	// A newline in the title is stripped from the environment value.
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "KG_DLG_TITLE=") && strings.ContainsAny(kv, "\r\n") {
			t.Fatalf("title kept a line break: %q", kv)
		}
	}
	// macOS: title is an argument after "--", never part of the script.
	mac, err := chooseFolderCmd(ctx, "darwin", "Pick; rm -rf /", "")
	if err == nil {
		if mac.Args[len(mac.Args)-2] != "--" || mac.Args[len(mac.Args)-1] != "Pick; rm -rf /" {
			t.Fatalf("osascript args = %v", mac.Args)
		}
		if strings.Contains(mac.Args[2], "rm -rf") {
			t.Fatalf("title interpolated into osascript script")
		}
	}
	// Linux: zenity/kdialog absent on this host answers an error, not a panic.
	if _, err := chooseFolderCmd(ctx, "plan9", "x", ""); err == nil {
		t.Fatalf("unsupported goos should error")
	}
	// Save dialog: the suggested name goes through env, not the script.
	sc, err := saveDialogCmd(ctx, "windows", `t"x`, `name".csv`, `C:\Dir`)
	if err == nil {
		joined := strings.Join(sc.Args, " ")
		if strings.Contains(joined, `name".csv`) || strings.Contains(joined, "C:\\Dir") {
			t.Fatalf("save dialog args interpolate values: %q", joined)
		}
	}
}

func TestOpenDialogAndReadFile(t *testing.T) {
	d := &fakeDialogs{openFile: ""}
	b := newNativeTestBridge(t, d)
	// Pick a file through the dialog, then read it back as text and base64.
	dir := t.TempDir()
	txt := filepath.Join(dir, "words.txt")
	if err := os.WriteFile(txt, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.openFile = txt
	res, rpcErr := rpcCall(t, b, "bridge.openDialog", map[string]any{"title": "Open a list", "defaultDir": dir})
	if rpcErr != nil {
		t.Fatalf("openDialog error: %+v", rpcErr)
	}
	var picked struct {
		Path     string `json:"path"`
		Canceled bool   `json:"canceled"`
	}
	_ = json.Unmarshal(res, &picked)
	if picked.Path != txt || picked.Canceled || d.lastTitle != "Open a list" || d.lastDir != dir {
		t.Fatalf("openDialog = %+v (title %q dir %q)", picked, d.lastTitle, d.lastDir)
	}
	res, rpcErr = rpcCall(t, b, "bridge.readFile", map[string]any{"path": picked.Path})
	if rpcErr != nil {
		t.Fatalf("readFile text: %+v", rpcErr)
	}
	var read struct {
		OK     bool   `json:"ok"`
		Path   string `json:"path"`
		Bytes  int    `json:"bytes"`
		Text   string `json:"text"`
		Base64 string `json:"base64"`
	}
	_ = json.Unmarshal(res, &read)
	if !read.OK || read.Text != "one\ntwo\n" || read.Base64 != "" || read.Bytes != 8 {
		t.Fatalf("readFile text = %+v", read)
	}
	res, rpcErr = rpcCall(t, b, "bridge.readFile", map[string]any{"path": txt, "as": "base64"})
	if rpcErr != nil {
		t.Fatalf("readFile base64: %+v", rpcErr)
	}
	read = struct {
		OK     bool   `json:"ok"`
		Path   string `json:"path"`
		Bytes  int    `json:"bytes"`
		Text   string `json:"text"`
		Base64 string `json:"base64"`
	}{}
	_ = json.Unmarshal(res, &read)
	if read.Base64 != base64.StdEncoding.EncodeToString([]byte("one\ntwo\n")) || read.Text != "" {
		t.Fatalf("readFile base64 = %+v", read)
	}

	// Cancel -> canceled answer.
	d.openFile = ""
	res, _ = rpcCall(t, b, "bridge.openDialog", map[string]any{})
	_ = json.Unmarshal(res, &picked)
	if picked.Path != "" || !picked.Canceled {
		t.Fatalf("openDialog cancel = %+v", picked)
	}
	// Errors: missing file, folder, relative path.
	if _, rpcErr := rpcCall(t, b, "bridge.readFile", map[string]any{"path": filepath.Join(dir, "nope.txt")}); rpcErr == nil || rpcErr.Code != CodeNotFound {
		t.Fatalf("missing readFile = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.readFile", map[string]any{"path": dir}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("folder readFile = %+v", rpcErr)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.readFile", map[string]any{"path": "rel.txt"}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("relative readFile = %+v", rpcErr)
	}
}

func TestSavePathCommandParsesStdoutAndCancel(t *testing.T) {
	was := runDialogCmd
	t.Cleanup(func() { runDialogCmd = was })
	runDialogCmd = func(cmd *exec.Cmd) ([]byte, error) { return []byte("C:/out/file.csv\r\n"), nil }
	got, err := savePathCommand(context.Background(), "Save", "file.csv", "")
	if err != nil || got != "C:/out/file.csv" {
		t.Fatalf("savePathCommand = %q %v", got, err)
	}
	runDialogCmd = func(cmd *exec.Cmd) ([]byte, error) { return nil, errors.New("exit status 1") }
	if got, err := savePathCommand(context.Background(), "Save", "file.csv", ""); err != nil || got != "" {
		t.Fatalf("cancelled savePathCommand = %q %v", got, err)
	}
}
