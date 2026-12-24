//go:build windows

package main

import (
	"context"
	"errors"
	"image"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The thumbnail Windows Explorer shows for a file (IShellItemImageFactory), as an image.
// Only real thumbnails: no generic icons.

var (
	shell32                      = windows.NewLazySystemDLL("shell32.dll")
	ole32                        = windows.NewLazySystemDLL("ole32.dll")
	gdi32                        = windows.NewLazySystemDLL("gdi32.dll")
	pSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
	pCoInitializeEx              = ole32.NewProc("CoInitializeEx")
	pCoUninitialize              = ole32.NewProc("CoUninitialize")
	pGetObjectW                  = gdi32.NewProc("GetObjectW")
	pGetDIBits                   = gdi32.NewProc("GetDIBits")
	pDeleteObject                = gdi32.NewProc("DeleteObject")
	pCreateCompatibleDC          = gdi32.NewProc("CreateCompatibleDC")
	pDeleteDC                    = gdi32.NewProc("DeleteDC")
	iidShellItemImageFactory     = windows.GUID{Data1: 0xbcc18b79, Data2: 0xba16, Data3: 0x442f, Data4: [8]byte{0x80, 0xc4, 0x8a, 0x59, 0xc3, 0x0c, 0x46, 0x3b}}
)

const (
	siigbfBiggerSizeOK  = 0x1
	siigbfThumbnailOnly = 0x8
)

type bitmapInfo struct {
	Type, Width, Height, WidthBytes int32
	Planes, BitsPixel               uint16
	Bits                            uintptr
}

type bitmapInfoHeader struct {
	Size                         uint32
	Width, Height                int32
	Planes, BitCount             uint16
	Compression, SizeImage       uint32
	XPelsPerMeter, YPelsPerMeter int32
	ClrUsed, ClrImportant        uint32
}

func shellThumb(path string, size int) (image.Image, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := pCoInitializeEx.Call(0, 0x2) // COINIT_APARTMENTTHREADED
	if hr == 0 || hr == 1 {                  // S_OK / S_FALSE: balanced by CoUninitialize
		defer pCoUninitialize.Call()
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var factory uintptr
	hr, _, _ = pSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&iidShellItemImageFactory)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == 0 {
		return nil, errors.New("no shell item")
	}
	vtbl := *(*[4]uintptr)(unsafe.Pointer(*(*uintptr)(unsafe.Pointer(factory))))
	defer syscall.SyscallN(vtbl[2], factory) // Release
	var hbm uintptr
	sz := uintptr(uint32(size)) | uintptr(uint32(size))<<32 // SIZE{cx, cy} by value
	hr, _, _ = syscall.SyscallN(vtbl[3], factory, sz, siigbfThumbnailOnly|siigbfBiggerSizeOK, uintptr(unsafe.Pointer(&hbm)))
	if int32(hr) < 0 || hbm == 0 {
		return nil, errors.New("no thumbnail")
	}
	defer pDeleteObject.Call(hbm)
	var bi bitmapInfo
	if r, _, _ := pGetObjectW.Call(hbm, unsafe.Sizeof(bi), uintptr(unsafe.Pointer(&bi))); r == 0 || bi.Width <= 0 || bi.Height <= 0 {
		return nil, errors.New("bad bitmap")
	}
	w, h := int(bi.Width), int(bi.Height)
	hdr := bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	buf := make([]byte, w*h*4)
	dc, _, _ := pCreateCompatibleDC.Call(0)
	defer pDeleteDC.Call(dc)
	// BITMAPINFO = header + (unused for 32 bpp) colour table
	var info [64]byte
	*(*bitmapInfoHeader)(unsafe.Pointer(&info[0])) = hdr
	if r, _, _ := pGetDIBits.Call(dc, hbm, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&info[0])), 0); r == 0 {
		return nil, errors.New("GetDIBits failed")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ { // BGRA → RGBA, opaque
		img.Pix[i*4] = buf[i*4+2]
		img.Pix[i*4+1] = buf[i*4+1]
		img.Pix[i*4+2] = buf[i*4]
		img.Pix[i*4+3] = 255
	}
	return img, nil
}

// thumbJPEG asks a short-lived copy of this program for the thumbnail, so a shell extension that
// misbehaves on some file can never take the helper itself down.
func thumbJPEG(p string) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--thumb", p)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil || len(out) < 100 {
		return nil, errors.New("no thumbnail")
	}
	return out, nil
}

// thumbChild runs in the child: writes the JPEG to stdout. Returns false when not asked to.
func thumbChild() bool {
	if len(os.Args) < 3 || os.Args[1] != "--thumb" {
		return false
	}
	b, err := makeThumbJPEG(os.Args[2])
	if err != nil {
		os.Exit(2)
	}
	os.Stdout.Write(b)
	os.Exit(0)
	return true
}
