package kettubridge

import (
	"context"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

// Exercise the real COM interface and vtable without calling Show.
func TestShellDialogConfiguration(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	for _, tc := range []struct {
		class string
		flags uint32
		name  string
	}{{openClass, pickFolders, ""}, {openClass, fileMustExist, ""}, {saveClass, overwritePrompt, "清单 🦊.csv"}} {
		d, err := ole.CreateInstance(ole.NewGUID(tc.class), ole.NewGUID(iidFileDialog))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Release()
		if err := configureDialog(d, tc.flags, "选择文件", tc.name, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		var flags uint32
		want := tc.flags | forceFS | noChangeDir | pathMustExist
		if err := comCall(d, getOptions, uintptr(unsafe.Pointer(&flags))); err != nil || flags&want != want {
			t.Fatalf("options = %x, want %x: %v", flags, want, err)
		}
		if tc.name != "" {
			const getFileName = 16
			var name *uint16
			if err := comCall(d, getFileName, uintptr(unsafe.Pointer(&name))); err != nil {
				t.Fatal(err)
			}
			defer windows.CoTaskMemFree(unsafe.Pointer(name))
			if windows.UTF16PtrToString(name) != tc.name {
				t.Fatal("suggested file name did not round trip")
			}
		}
	}
}

func TestCancelledShellDialogs(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := HostDialogs{}
	for _, run := range []func() (string, error){
		func() (string, error) { return d.PickFolder(ctx, "", "") },
		func() (string, error) { return d.OpenFile(ctx, "", "") },
		func() (string, error) { return d.SavePath(ctx, "", "", "") },
	} {
		if path, err := run(); path != "" || err != nil {
			t.Fatalf("pre-cancelled dialog: %q %v", path, err)
		}
	}
}
