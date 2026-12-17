//go:build windows

package screenshot

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type mfGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	ole32MF     = syscall.NewLazyDLL("ole32.dll")
	mfplatDLL   = syscall.NewLazyDLL("mfplat.dll")
	mfreadwrite = syscall.NewLazyDLL("mfreadwrite.dll")

	procCoInitializeEx           = ole32MF.NewProc("CoInitializeEx")
	procCoUninitialize           = ole32MF.NewProc("CoUninitialize")
	procMFStartup                = mfplatDLL.NewProc("MFStartup")
	procMFShutdown               = mfplatDLL.NewProc("MFShutdown")
	procMFCreateAttributes       = mfplatDLL.NewProc("MFCreateAttributes")
	procMFCreateMediaType        = mfplatDLL.NewProc("MFCreateMediaType")
	procMFCreateMemoryBuffer     = mfplatDLL.NewProc("MFCreateMemoryBuffer")
	procMFCreateSample           = mfplatDLL.NewProc("MFCreateSample")
	procMFCreateSinkWriterFromUL = mfreadwrite.NewProc("MFCreateSinkWriterFromURL")

	mfMTMajorType                 = mfGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	mfMTSubtype                   = mfGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	mfMTAvgBitrate                = mfGUID{0x20332624, 0xfb0d, 0x4d9e, [8]byte{0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e}}
	mfMTInterlaceMode             = mfGUID{0xe2724bb8, 0xe676, 0x4806, [8]byte{0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd}}
	mfMTFrameSize                 = mfGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	mfMTFrameRate                 = mfGUID{0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}}
	mfMTPixelAspectRatio          = mfGUID{0xc6376a1e, 0x8d0a, 0x4027, [8]byte{0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6}}
	mfMTDefaultStride             = mfGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	mfMTMpeg2Profile              = mfGUID{0xad76a80b, 0x2d5c, 0x4e0b, [8]byte{0x84, 0xfd, 0x1d, 0x5c, 0x5f, 0x83, 0xf2, 0x59}}
	mfSinkWriterDisableThrottling = mfGUID{0x08b845d8, 0x2b74, 0x4afe, [8]byte{0x9d, 0x53, 0xbe, 0x16, 0xd2, 0xd5, 0xae, 0x4f}}

	mfMediaTypeVideo   = mfGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFormatH264  = mfGUID{0x34363248, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFormatRGB32 = mfGUID{0x00000016, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
)

const (
	mfVersion            = 0x00020070
	mfStartupLite        = 0x00000001
	mfVideoInterlaceProg = 2
	mfH264ProfileMain    = 77
	sOK                  = 0x00000000
	sFalse               = 0x00000001
	rpcEChangedMode      = 0x80010106
)

func mfPackUint64(hi, lo uint32) uint64 {
	return (uint64(hi) << 32) | uint64(lo)
}

func mfCheckHR(op string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s falhou: HRESULT=0x%08X", op, uint32(hr))
	}
	return nil
}

func comVTableSlot(obj uintptr, index uintptr) uintptr {
	vtable := *(*uintptr)(unsafe.Pointer(obj))
	return *(*uintptr)(unsafe.Pointer(vtable + index*unsafe.Sizeof(uintptr(0))))
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	_, _, _ = syscall.SyscallN(comVTableSlot(obj, 2), obj)
}

func mfAttrSetUINT32(obj uintptr, key *mfGUID, val uint32) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(obj, 21), obj, uintptr(unsafe.Pointer(key)), uintptr(val))
	return mfCheckHR("IMFAttributes::SetUINT32", hr)
}

func mfAttrSetUINT64(obj uintptr, key *mfGUID, val uint64) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(obj, 22), obj, uintptr(unsafe.Pointer(key)), uintptr(val))
	return mfCheckHR("IMFAttributes::SetUINT64", hr)
}

func mfAttrSetGUID(obj uintptr, key *mfGUID, val *mfGUID) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(obj, 24), obj, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(val)))
	return mfCheckHR("IMFAttributes::SetGUID", hr)
}

func mfBufferLock(buf uintptr) (uintptr, error) {
	var ptr uintptr
	var maxLen, curLen uint32
	hr, _, _ := syscall.SyscallN(
		comVTableSlot(buf, 3),
		buf,
		uintptr(unsafe.Pointer(&ptr)),
		uintptr(unsafe.Pointer(&maxLen)),
		uintptr(unsafe.Pointer(&curLen)),
	)
	if err := mfCheckHR("IMFMediaBuffer::Lock", hr); err != nil {
		return 0, err
	}
	return ptr, nil
}

func mfBufferUnlock(buf uintptr) {
	_, _, _ = syscall.SyscallN(comVTableSlot(buf, 4), buf)
}

func mfBufferSetCurrentLength(buf uintptr, length uint32) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(buf, 6), buf, uintptr(length))
	return mfCheckHR("IMFMediaBuffer::SetCurrentLength", hr)
}

func mfSampleSetTime(sample uintptr, hns int64) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(sample, 36), sample, uintptr(hns))
	return mfCheckHR("IMFSample::SetSampleTime", hr)
}

func mfSampleSetDuration(sample uintptr, hns int64) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(sample, 38), sample, uintptr(hns))
	return mfCheckHR("IMFSample::SetSampleDuration", hr)
}

func mfSampleAddBuffer(sample, buf uintptr) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(sample, 42), sample, buf)
	return mfCheckHR("IMFSample::AddBuffer", hr)
}

func mfSinkAddStream(writer, mediaType uintptr) (uint32, error) {
	var streamIdx uint32
	hr, _, _ := syscall.SyscallN(comVTableSlot(writer, 3), writer, mediaType, uintptr(unsafe.Pointer(&streamIdx)))
	if err := mfCheckHR("IMFSinkWriter::AddStream", hr); err != nil {
		return 0, err
	}
	return streamIdx, nil
}

func mfSinkSetInputMediaType(writer uintptr, streamIdx uint32, mediaType uintptr) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(writer, 4), writer, uintptr(streamIdx), mediaType, 0)
	return mfCheckHR("IMFSinkWriter::SetInputMediaType", hr)
}

func mfSinkBeginWriting(writer uintptr) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(writer, 5), writer)
	return mfCheckHR("IMFSinkWriter::BeginWriting", hr)
}

func mfSinkWriteSample(writer uintptr, streamIdx uint32, sample uintptr) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(writer, 6), writer, uintptr(streamIdx), sample)
	return mfCheckHR("IMFSinkWriter::WriteSample", hr)
}

func mfSinkFinalize(writer uintptr) error {
	hr, _, _ := syscall.SyscallN(comVTableSlot(writer, 11), writer)
	return mfCheckHR("IMFSinkWriter::Finalize", hr)
}

type mp4VideoWriter struct {
	mu           sync.Mutex
	width        int
	height       int
	tempPath     string
	writer       uintptr
	streamIdx    uint32
	comOwned     bool
	mfStarted    bool
	threadLocked bool
	closed       bool
}

func newMP4VideoWriter(width, height, fps, bitrate int) (*mp4VideoWriter, error) {
	evenW := width &^ 1
	evenH := height &^ 1
	if evenW < 2 || evenH < 2 {
		return nil, fmt.Errorf("resolucao invalida para video MP4: %dx%d", width, height)
	}
	if fps <= 0 {
		fps = 4
	}
	if bitrate <= 0 {
		bitrate = 600_000
	}

	tmp, err := os.CreateTemp("", "discovery-rec-*.mp4")
	if err != nil {
		return nil, fmt.Errorf("criar arquivo temporario mp4: %w", err)
	}
	tempPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tempPath)

	runtime.LockOSThread()
	w := &mp4VideoWriter{
		width:        evenW,
		height:       evenH,
		tempPath:     tempPath,
		threadLocked: true,
	}

	cleanupOnErr := func(cause error) (*mp4VideoWriter, error) {
		w.cleanup(true)
		return nil, cause
	}

	hrCo, _, _ := procCoInitializeEx.Call(0, 0)
	if int32(hrCo) < 0 && uint32(hrCo) != rpcEChangedMode {
		return cleanupOnErr(mfCheckHR("CoInitializeEx", hrCo))
	}
	if uint32(hrCo) == sOK || uint32(hrCo) == sFalse {
		w.comOwned = true
	}

	hrMF, _, _ := procMFStartup.Call(mfVersion, mfStartupLite)
	if err := mfCheckHR("MFStartup", hrMF); err != nil {
		return cleanupOnErr(err)
	}
	w.mfStarted = true

	var attrs uintptr
	if hr, _, _ := procMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1); int32(hr) >= 0 && attrs != 0 {
		_ = mfAttrSetUINT32(attrs, &mfSinkWriterDisableThrottling, 1)
		defer comRelease(attrs)
	}

	urlPtr, err := syscall.UTF16PtrFromString(tempPath)
	if err != nil {
		return cleanupOnErr(err)
	}
	hrSW, _, _ := procMFCreateSinkWriterFromUL.Call(
		uintptr(unsafe.Pointer(urlPtr)),
		0,
		attrs,
		uintptr(unsafe.Pointer(&w.writer)),
	)
	if err := mfCheckHR("MFCreateSinkWriterFromURL", hrSW); err != nil {
		return cleanupOnErr(err)
	}

	var outType uintptr
	hrOT, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&outType)))
	if err := mfCheckHR("MFCreateMediaType(out)", hrOT); err != nil {
		return cleanupOnErr(err)
	}
	defer comRelease(outType)

	frameSize := mfPackUint64(uint32(evenW), uint32(evenH))
	frameRate := mfPackUint64(uint32(fps), 1)
	aspect := mfPackUint64(1, 1)

	for _, errStep := range []error{
		mfAttrSetGUID(outType, &mfMTMajorType, &mfMediaTypeVideo),
		mfAttrSetGUID(outType, &mfMTSubtype, &mfVideoFormatH264),
		mfAttrSetUINT32(outType, &mfMTAvgBitrate, uint32(bitrate)),
		mfAttrSetUINT32(outType, &mfMTInterlaceMode, mfVideoInterlaceProg),
		mfAttrSetUINT64(outType, &mfMTFrameSize, frameSize),
		mfAttrSetUINT64(outType, &mfMTFrameRate, frameRate),
		mfAttrSetUINT64(outType, &mfMTPixelAspectRatio, aspect),
		mfAttrSetUINT32(outType, &mfMTMpeg2Profile, mfH264ProfileMain),
	} {
		if errStep != nil {
			return cleanupOnErr(errStep)
		}
	}

	streamIdx, err := mfSinkAddStream(w.writer, outType)
	if err != nil {
		return cleanupOnErr(err)
	}
	w.streamIdx = streamIdx

	var inType uintptr
	hrIT, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&inType)))
	if err := mfCheckHR("MFCreateMediaType(in)", hrIT); err != nil {
		return cleanupOnErr(err)
	}
	defer comRelease(inType)

	for _, errStep := range []error{
		mfAttrSetGUID(inType, &mfMTMajorType, &mfMediaTypeVideo),
		mfAttrSetGUID(inType, &mfMTSubtype, &mfVideoFormatRGB32),
		mfAttrSetUINT32(inType, &mfMTDefaultStride, uint32(evenW*4)),
		mfAttrSetUINT32(inType, &mfMTInterlaceMode, mfVideoInterlaceProg),
		mfAttrSetUINT64(inType, &mfMTFrameSize, frameSize),
		mfAttrSetUINT64(inType, &mfMTFrameRate, frameRate),
		mfAttrSetUINT64(inType, &mfMTPixelAspectRatio, aspect),
	} {
		if errStep != nil {
			return cleanupOnErr(errStep)
		}
	}

	if err := mfSinkSetInputMediaType(w.writer, w.streamIdx, inType); err != nil {
		return cleanupOnErr(err)
	}
	if err := mfSinkBeginWriting(w.writer); err != nil {
		return cleanupOnErr(err)
	}

	return w, nil
}

func (w *mp4VideoWriter) WriteBGRA(bgra []byte, stride int, timestamp, duration time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.writer == 0 {
		return fmt.Errorf("mp4 writer encerrado")
	}
	rowBytes := w.width * 4
	if stride <= 0 {
		stride = rowBytes
	}
	if stride < rowBytes || len(bgra) < (w.height-1)*stride+rowBytes {
		return fmt.Errorf("buffer BGRA insuficiente para %dx%d (stride=%d len=%d)", w.width, w.height, stride, len(bgra))
	}

	totalBytes := uint32(rowBytes * w.height)
	var buf uintptr
	hrBuf, _, _ := procMFCreateMemoryBuffer.Call(uintptr(totalBytes), uintptr(unsafe.Pointer(&buf)))
	if err := mfCheckHR("MFCreateMemoryBuffer", hrBuf); err != nil {
		return err
	}
	defer comRelease(buf)

	dstPtr, err := mfBufferLock(buf)
	if err != nil {
		return err
	}
	dst := unsafe.Slice((*byte)(unsafe.Pointer(dstPtr)), int(totalBytes))
	if stride == rowBytes {
		copy(dst, bgra[:int(totalBytes)])
	} else {
		for y := 0; y < w.height; y++ {
			srcOff := y * stride
			dstOff := y * rowBytes
			copy(dst[dstOff:dstOff+rowBytes], bgra[srcOff:srcOff+rowBytes])
		}
	}
	mfBufferUnlock(buf)

	if err := mfBufferSetCurrentLength(buf, totalBytes); err != nil {
		return err
	}

	var sample uintptr
	hrSample, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&sample)))
	if err := mfCheckHR("MFCreateSample", hrSample); err != nil {
		return err
	}
	defer comRelease(sample)

	if err := mfSampleAddBuffer(sample, buf); err != nil {
		return err
	}
	if err := mfSampleSetTime(sample, timestamp.Nanoseconds()/100); err != nil {
		return err
	}
	if err := mfSampleSetDuration(sample, duration.Nanoseconds()/100); err != nil {
		return err
	}

	return mfSinkWriteSample(w.writer, w.streamIdx, sample)
}

func (w *mp4VideoWriter) CurrentSizeBytes() int64 {
	w.mu.Lock()
	path := w.tempPath
	w.mu.Unlock()
	if path == "" {
		return 0
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

func (w *mp4VideoWriter) FinalizeToFile() (string, int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return "", 0, fmt.Errorf("mp4 writer ja finalizado")
	}
	var finErr error
	if w.writer != 0 {
		finErr = mfSinkFinalize(w.writer)
	}
	path := w.tempPath
	w.cleanup(false)
	if finErr != nil {
		_ = os.Remove(path)
		return "", 0, finErr
	}
	st, err := os.Stat(path)
	if err != nil {
		_ = os.Remove(path)
		return "", 0, fmt.Errorf("stat arquivo mp4 gerado: %w", err)
	}
	return path, st.Size(), nil
}

func (w *mp4VideoWriter) Finalize() ([]byte, error) {
	path, _, err := w.FinalizeToFile()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	_ = os.Remove(path)
	if err != nil {
		return nil, fmt.Errorf("ler arquivo mp4 gerado: %w", err)
	}
	return data, nil
}

func (w *mp4VideoWriter) Abort() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cleanup(true)
}

func (w *mp4VideoWriter) cleanup(removeFile bool) {
	if w.closed {
		return
	}
	w.closed = true
	if w.writer != 0 {
		comRelease(w.writer)
		w.writer = 0
	}
	if w.mfStarted {
		_, _, _ = procMFShutdown.Call()
		w.mfStarted = false
	}
	if w.comOwned {
		_, _, _ = procCoUninitialize.Call()
		w.comOwned = false
	}
	if w.threadLocked {
		runtime.UnlockOSThread()
		w.threadLocked = false
	}
	if removeFile && w.tempPath != "" {
		_ = os.Remove(w.tempPath)
	}
}
