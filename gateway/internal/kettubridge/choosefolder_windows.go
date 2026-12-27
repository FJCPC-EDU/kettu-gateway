package kettubridge

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

// Both shell classes implement IFileDialog (shobjidl_core.h). Use only
// this shared interface, including for FOS_PICKFOLDERS on FileOpenDialog.
const (
	openClass     = "{DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}"
	saveClass     = "{C0B4E2F3-BA21-4773-8DBA-335EC946EB8B}"
	iidFileDialog = "{42F85136-DB7E-439C-85F1-E4075D135FC8}"
	iidShellItem  = "{43826D1E-E718-42EE-BC55-A1E261C37BFE}"

	showDialog  = 3
	setOptions  = 9
	getOptions  = 10
	setFolder   = 12
	setFileName = 15
	setTitle    = 17
	getResult   = 20
	closeDialog = 23

	overwritePrompt = 0x2
	noChangeDir     = 0x8
	pickFolders     = 0x20
	forceFS         = 0x40
	pathMustExist   = 0x800
	fileMustExist   = 0x1000
	cancelledHR     = 0x800704C7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
)

func (HostDialogs) PickFolder(ctx context.Context, title, dir string) (string, error) {
	return shellDialog(ctx, openClass, pickFolders, title, "", dir)
}

func (HostDialogs) OpenFile(ctx context.Context, title, dir string) (string, error) {
	return shellDialog(ctx, openClass, fileMustExist, title, "", dir)
}

func (HostDialogs) SavePath(ctx context.Context, title, name, dir string) (string, error) {
	return shellDialog(ctx, saveClass, overwritePrompt, title, name, dir)
}

// Keep pointer arguments alive and stable across the Windows call.
//
//go:uintptrescapes
func comCall(obj *ole.IUnknown, slot int, args ...uintptr) error {
	vt := unsafe.Pointer(obj.RawVTable)
	fn := *(*uintptr)(unsafe.Add(vt, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	hr, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(unsafe.Pointer(obj))}, args...)...)
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

var createShellItem = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")

func configureDialog(d *ole.IUnknown, flags uint32, title, name, dir string) error {
	var options uint32
	if err := comCall(d, getOptions, uintptr(unsafe.Pointer(&options))); err != nil {
		return err
	}
	if err := comCall(d, setOptions, uintptr(options|flags|forceFS|pathMustExist|noChangeDir)); err != nil {
		return err
	}
	for _, field := range []struct {
		slot int
		text string
	}{{setTitle, title}, {setFileName, name}} {
		if field.text == "" {
			continue
		}
		p, err := windows.UTF16PtrFromString(field.text)
		if err != nil {
			return err
		}
		if err := comCall(d, field.slot, uintptr(unsafe.Pointer(p))); err != nil {
			return err
		}
	}
	// A stale initial directory is only a hint, not a reason to fail the picker.
	if dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			p, err := windows.UTF16PtrFromString(dir)
			if err != nil {
				return err
			}
			var item *ole.IUnknown
			hr, _, _ := createShellItem.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(ole.NewGUID(iidShellItem))), uintptr(unsafe.Pointer(&item)))
			if int32(hr) >= 0 && item != nil {
				defer item.Release()
				return comCall(d, setFolder, uintptr(unsafe.Pointer(item)))
			}
		}
	}
	return nil
}

// Show runs a modal message loop. A thread timer calls Close on that same
// STA, never through an apartment-bound pointer from a cancellation goroutine.
// Windows callback thunks cannot be freed; allocate just one, on first use.
var (
	user32       = windows.NewLazySystemDLL("user32.dll")
	setTimer     = user32.NewProc("SetTimer")
	killTimer    = user32.NewProc("KillTimer")
	dialogTimers sync.Map // timer ID -> func(), only while Show is active
	timerProc    = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(_, _, id, _ uintptr) uintptr {
			if tick, ok := dialogTimers.Load(id); ok {
				tick.(func())()
			}
			return 0
		})
	})
)

func showWithCancel(ctx context.Context, d *ole.IUnknown) error {
	id, _, err := setTimer.Call(0, 0, 100, timerProc())
	if id == 0 {
		return err
	}
	defer killTimer.Call(0, id)
	thread := windows.GetCurrentThreadId()
	dialogTimers.Store(id, func() {
		if ctx.Err() != nil && windows.GetCurrentThreadId() == thread {
			_ = comCall(d, closeDialog, cancelledHR)
		}
	})
	defer dialogTimers.Delete(id)
	if ctx.Err() != nil {
		return syscall.Errno(cancelledHR)
	}
	return comCall(d, showDialog, 0)
}

func shellDialog(ctx context.Context, class string, flags uint32, title, name, dir string) (string, error) {
	if ctx.Err() != nil {
		return "", nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err != nil && err != syscall.Errno(1) { // S_FALSE still needs CoUninitialize
		return "", err
	}
	defer windows.CoUninitialize()
	d, err := ole.CreateInstance(ole.NewGUID(class), ole.NewGUID(iidFileDialog))
	if err != nil {
		return "", err
	}
	defer d.Release()
	if err := configureDialog(d, flags, title, name, dir); err != nil {
		return "", err
	}
	err = showWithCancel(ctx, d)
	if ctx.Err() != nil || errors.Is(err, syscall.Errno(cancelledHR)) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var item *ole.IUnknown
	if err := comCall(d, getResult, uintptr(unsafe.Pointer(&item))); err != nil {
		return "", err
	}
	if item == nil {
		return "", errors.New("file dialog returned no shell item")
	}
	defer item.Release()
	const getDisplayName, sigdnFileSysPath = 5, 0x80058000
	var path *uint16
	if err := comCall(item, getDisplayName, sigdnFileSysPath, uintptr(unsafe.Pointer(&path))); err != nil {
		return "", err
	}
	if path == nil {
		return "", errors.New("file dialog returned no filesystem path")
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	return windows.UTF16PtrToString(path), nil
}
