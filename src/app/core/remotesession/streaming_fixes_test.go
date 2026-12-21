//go:build windows

package remotesession

import (
	"bytes"
	"context"
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"discovery/app/core/screen"
	"discovery/app/core/screen/videoenc"
)

func TestEncodeFramedHvidMatchesTwoStepAndSingleAlloc(t *testing.T) {
	payload := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21}
	const (
		seq    uint32 = 42
		ts     uint32 = 123456789
		width  uint16 = 1920
		height uint16 = 1080
	)

	framed := EncodeFramedHvid(seq, ts, width, height, HvidCodecH264, true, true, payload)
	if len(framed) != frameHeaderLen+HvidHeaderLen+len(payload) {
		t.Fatalf("len(framed) = %d, want %d", len(framed), frameHeaderLen+HvidHeaderLen+len(payload))
	}

	if got := binary.BigEndian.Uint32(framed[0:4]); got != seq {
		t.Fatalf("seq = %d, want %d", got, seq)
	}
	if got := binary.BigEndian.Uint32(framed[4:8]); got != ts {
		t.Fatalf("ts = %d, want %d", got, ts)
	}
	if got := binary.BigEndian.Uint16(framed[8:10]); got != width {
		t.Fatalf("width = %d, want %d", got, width)
	}
	if got := binary.BigEndian.Uint16(framed[10:12]); got != height {
		t.Fatalf("height = %d, want %d", got, height)
	}

	legacy := EncodeHvidPayload(HvidCodecH264, true, true, payload)
	if !bytes.Equal(framed[frameHeaderLen:], legacy) {
		t.Fatal("EncodeFramedHvid body does not match EncodeHvidPayload")
	}

	pkt, err := DecodeHvidPayload(framed[frameHeaderLen:])
	if err != nil {
		t.Fatalf("DecodeHvidPayload error: %v", err)
	}
	if pkt.CodecID != HvidCodecH264 || !pkt.IsKeyframe || !pkt.IsHardware || !bytes.Equal(pkt.Payload, payload) {
		t.Fatalf("decoded HVID mismatch: %+v", pkt)
	}

	allocs := testing.AllocsPerRun(100, func() {
		_ = EncodeFramedHvid(seq, ts, width, height, HvidCodecH264, true, true, payload)
	})
	if allocs > 1 {
		t.Fatalf("EncodeFramedHvid allocated %.1f times, want <= 1", allocs)
	}
}

func TestRequestKeyFrameFromRTCPThrottle(t *testing.T) {
	s := &SessionScreen{sessionID: "pli-throttle"}

	if !s.RequestKeyFrameFromRTCP() {
		t.Fatal("first RTCP PLI keyframe request should succeed")
	}
	if !s.forceKeyFrame.Load() || !s.forceVideoIDR.Load() {
		t.Fatal("first RTCP PLI request must arm forceKeyFrame and forceVideoIDR")
	}

	s.forceKeyFrame.Store(false)
	s.forceVideoIDR.Store(false)

	// Immediate second PLI within 350ms cooldown must be coalesced/throttled.
	if s.RequestKeyFrameFromRTCP() {
		t.Fatal("second RTCP PLI within cooldown should be throttled")
	}
	if s.forceKeyFrame.Load() || s.forceVideoIDR.Load() {
		t.Fatal("throttled PLI must not re-arm keyframe flags")
	}

	// Simulate cooldown elapsed.
	s.lastPLIKeyFrameUnixMs.Store(time.Now().Add(-400 * time.Millisecond).UnixMilli())
	if !s.RequestKeyFrameFromRTCP() {
		t.Fatal("RTCP PLI after cooldown should succeed")
	}
	if !s.forceKeyFrame.Load() || !s.forceVideoIDR.Load() {
		t.Fatal("RTCP PLI after cooldown must arm keyframe flags")
	}
}

type fakeForceFullCapturer struct {
	forced atomic.Int32
}

func (f *fakeForceFullCapturer) AcquireNextFrame() (*screen.Frame, error) {
	return nil, screen.ErrNoNewFrame
}
func (f *fakeForceFullCapturer) ReleaseFrame()                    {}
func (f *fakeForceFullCapturer) Close() error                     { return nil }
func (f *fakeForceFullCapturer) Name() string                     { return "dxgi" }
func (f *fakeForceFullCapturer) Geometry() (x, y, w, h int)       { return 0, 0, 1920, 1080 }
func (f *fakeForceFullCapturer) ForceFullFrame()                  { f.forced.Add(1) }
func (f *fakeForceFullCapturer) D3D11Device() uintptr             { return 0x1234 }
func (f *fakeForceFullCapturer) CanZeroCopyGPU() bool             { return true }
func (f *fakeForceFullCapturer) AcquireNextGPUFrame() (uintptr, int, int, int, int, error) {
	return 0, 0, 0, 0, 0, screen.ErrNoNewFrame
}
func (f *fakeForceFullCapturer) ReleaseGPUFrame() {}

func TestSuspendVideoCallsForceFullFrame(t *testing.T) {
	cap := &fakeForceFullCapturer{}
	s := &SessionScreen{
		sessionID: "suspend-force-full",
		capturer:  cap,
	}

	s.SuspendVideo("test-suspend")
	if cap.forced.Load() != 1 {
		t.Fatalf("ForceFullFrame calls = %d, want 1", cap.forced.Load())
	}
}

type fakeHWVideoEnc struct{}

func (f *fakeHWVideoEnc) EncodeBGRA([]byte, int, time.Duration) (*videoenc.EncodedSample, error) {
	return nil, nil
}
func (f *fakeHWVideoEnc) EncodeD3D11Texture(uintptr, time.Duration) (*videoenc.EncodedSample, error) {
	return nil, nil
}
func (f *fakeHWVideoEnc) ForceKeyframe()       {}
func (f *fakeHWVideoEnc) SetBitrate(int) error { return nil }
func (f *fakeHWVideoEnc) Close() error         { return nil }
func (f *fakeHWVideoEnc) Codec() videoenc.Codec {
	return videoenc.CodecH264
}
func (f *fakeHWVideoEnc) Name() string      { return "fake-hw" }
func (f *fakeHWVideoEnc) IsHardware() bool  { return true }

func TestCanUseGPUZeroCopyBlockedWhileEncodeInFlight(t *testing.T) {
	cap := &fakeForceFullCapturer{}
	s := &SessionScreen{
		capturer: cap,
		videoPolicy: WebRtcPolicy{
			VideoCodecMode:        "auto",
			HardwareEncodeEnabled: true,
		},
		videoEnc: &fakeHWVideoEnc{},
	}

	if !s.canUseGPUZeroCopy(cap, 1.0) {
		t.Fatal("expected canUseGPUZeroCopy == true when encodeInFlight == 0")
	}

	s.encodeInFlight.Store(1)
	if s.canUseGPUZeroCopy(cap, 1.0) {
		t.Fatal("expected canUseGPUZeroCopy == false when encodeInFlight > 0")
	}
}

func TestHasValidReceptionReport(t *testing.T) {
	if hasValidReceptionReport(nil) {
		t.Fatal("nil reports must not be valid")
	}
	if hasValidReceptionReport([]rtcp.ReceptionReport{}) {
		t.Fatal("empty reports must not be valid")
	}
	if hasValidReceptionReport([]rtcp.ReceptionReport{{SSRC: 1, LastSequenceNumber: 0}}) {
		t.Fatal("report with LastSequenceNumber == 0 must not be valid")
	}
	if !hasValidReceptionReport([]rtcp.ReceptionReport{
		{SSRC: 1, LastSequenceNumber: 0},
		{SSRC: 2, LastSequenceNumber: 15},
	}) {
		t.Fatal("report with LastSequenceNumber > 0 must be valid")
	}
}

func TestBoundVideoTrackUnbind(t *testing.T) {
	st, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
		"screen",
		"stream-test",
	)
	if err != nil {
		t.Fatalf("NewTrackLocalStaticSample: %v", err)
	}
	bt := &boundVideoTrack{TrackLocalStaticSample: st}
	bt.bound.Store(true)
	if !bt.isBound() {
		t.Fatal("expected isBound() == true")
	}
	_ = bt.Unbind(nil)
	if bt.isBound() {
		t.Fatal("expected isBound() == false after Unbind()")
	}
}

func TestTileModeAtomicConcurrent(t *testing.T) {
	s := &SessionScreen{useDirtyRect: true}
	frame := &screen.Frame{Width: 100, Height: 100, Stride: 400}
	rects := []screen.DirtyRect{{X: 0, Y: 0, Width: 16, Height: 16}}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			s.SetTileMode(i%2 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_, _ = s.decideFrameKind(frame, rects)
		}
	}()
	wg.Wait()
}

func TestSleepOrStopCancelsImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stopCh := make(chan struct{})

	cancel()
	start := time.Now()
	if sleepOrStop(ctx, stopCh, 5*time.Second) {
		t.Fatal("expected sleepOrStop to return false on cancelled ctx")
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("sleepOrStop took too long on ctx cancel: %v", time.Since(start))
	}

	close(stopCh)
	start = time.Now()
	if sleepOrStop(context.Background(), stopCh, 5*time.Second) {
		t.Fatal("expected sleepOrStop to return false on closed stopCh")
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("sleepOrStop took too long on stopCh close: %v", time.Since(start))
	}
}
