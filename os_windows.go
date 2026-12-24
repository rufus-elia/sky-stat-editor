package main

import (
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

func regString(root syscall.Handle, path, name string) string {
	p, _ := syscall.UTF16PtrFromString(path)
	n, _ := syscall.UTF16PtrFromString(name)
	var h syscall.Handle
	if syscall.RegOpenKeyEx(root, p, 0, syscall.KEY_READ, &h) != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	var typ uint32
	buf := make([]uint16, 1024)
	size := uint32(len(buf) * 2)
	if syscall.RegQueryValueEx(h, n, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func steamRoots() []string {
	var out []string
	for _, s := range []string{
		regString(syscall.HKEY_CURRENT_USER, `Software\Valve\Steam`, "SteamPath"),
		regString(syscall.HKEY_LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"),
		`C:\Program Files (x86)\Steam`,
	} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// savedGames returns the user's Saved Games folder, which can be moved in Windows.
func savedGames() string {
	id := syscall.GUID{Data1: 0x4C5C32FF, Data2: 0xBB9D, Data3: 0x43B0, Data4: [8]byte{0xB5, 0xB4, 0x2D, 0x72, 0xE5, 0x4E, 0xAA, 0xA4}}
	var p *uint16
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("SHGetKnownFolderPath").Call(uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if p == nil {
		return ""
	}
	defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(p)))
	if r != 0 {
		return ""
	}
	return syscall.UTF16ToString((*[1 << 15]uint16)(unsafe.Pointer(p))[:])
}

func gameRunning() bool {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	e := syscall.ProcessEntry32{}
	e.Size = uint32(unsafe.Sizeof(e))
	for err = syscall.Process32First(h, &e); err == nil; err = syscall.Process32Next(h, &e) {
		if strings.EqualFold(syscall.UTF16ToString(e.ExeFile[:]), "sora_1st.exe") {
			return true
		}
	}
	return false
}

func openFolder(dir string) error { return exec.Command("explorer.exe", dir).Start() }

func isLocked(err error) bool {
	var e syscall.Errno
	return errors.As(err, &e) && (e == 32 || e == 33 || e == 1224)
}

func alert(msg string) {
	t, _ := syscall.UTF16PtrFromString("Sky Stat Editor")
	m, _ := syscall.UTF16PtrFromString(msg)
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x30)
}
