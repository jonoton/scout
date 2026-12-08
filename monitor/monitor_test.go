package monitor

import (
	"encoding/json"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonoton/go-videosource"
	"github.com/jonoton/scout/face"
	"github.com/jonoton/scout/motion"
	"github.com/jonoton/scout/tensor"
	"gocv.io/x/gocv"
)

func TestMonitorStopNotStarted(t *testing.T) {
	mon := NewMonitor("test-unstarted", nil)

	done := make(chan bool)
	go func() {
		mon.Stop()
		mon.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Monitor.Stop() timed out when not started")
	}
}

func TestMonitorStopMultipleTimes(t *testing.T) {
	mon := NewMonitor("test-multi-stop", nil)

	done := make(chan bool)
	go func() {
		mon.Stop()
		mon.Stop()
		mon.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Monitor.Stop() timed out on multiple calls")
	}
}

func TestMonitorStopWithDelayBufferAndZeroFrames(t *testing.T) {
	reader := videosource.NewVideoReader(videosource.NewFileSource("offline", "/nonexistent/video.mp4"), 8, 8)
	mon := NewMonitor("test-offline-delay", reader)
	mon.SetBufferSeconds(2)
	mon.SetDelayBufferDuration(250)
	mon.SetStaleConfig(1, 3)
	tmpDir := t.TempDir()
	mon.SetRecord(tmpDir, &RecordConfig{
		RecordObjects:    true,
		MaxPreSec:        4,
		TimeoutSec:       10,
		MaxSec:           120,
		DeleteAfterHours: 72,
		DeleteAfterGB:    2,
	})
	mon.SetContinuous(tmpDir, &ContinuousConfig{
		TimeoutSec:       10,
		MaxSec:           10,
		DeleteAfterHours: 36,
		DeleteAfterGB:    2,
	})
	mon.SetAlert(nil, nil, tmpDir, &AlertConfig{
		IntervalMinutes:           4,
		MaxImagesPerInterval:      2,
		MaxSendAttachmentsPerHour: 5,
		SaveQuality:               75,
		DeleteAfterHours:          24,
		DeleteAfterGB:             2,
	})
	mon.Start()

	time.Sleep(200 * time.Millisecond)

	done := make(chan bool)
	go func() {
		mon.Stop()
		mon.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(4 * time.Second):
		t.Fatal("Monitor.Stop() and Wait() timed out on started monitor with delayBuffer and zero frames")
	}
}

func TestAudioEnabledConfigDefaults(t *testing.T) {
	boolPtr := func(b bool) *bool { return &b }

	if (&Config{}).AudioEnabled() {
		t.Errorf("expected Config.AudioEnabled() to default to false (opt-in)")
	}
	if !(&Config{Audio: boolPtr(true)}).AudioEnabled() {
		t.Errorf("expected Config.AudioEnabled() to be true when set true")
	}
	if (&Config{Audio: boolPtr(false)}).AudioEnabled() {
		t.Errorf("expected Config.AudioEnabled() to be false when set false")
	}
	if (&RecordConfig{}).AudioEnabled() {
		t.Errorf("expected RecordConfig.AudioEnabled() to default to false (opt-in)")
	}
	if !(&RecordConfig{Audio: boolPtr(true)}).AudioEnabled() {
		t.Errorf("expected RecordConfig.AudioEnabled() to be true when set true")
	}
	if (&RecordConfig{Audio: boolPtr(false)}).AudioEnabled() {
		t.Errorf("expected RecordConfig.AudioEnabled() to be false when set false")
	}
	if (&ContinuousConfig{}).AudioEnabled() {
		t.Errorf("expected ContinuousConfig.AudioEnabled() to default to false (opt-in)")
	}
	if !(&ContinuousConfig{Audio: boolPtr(true)}).AudioEnabled() {
		t.Errorf("expected ContinuousConfig.AudioEnabled() to be true when set true")
	}
	if (&ContinuousConfig{Audio: boolPtr(false)}).AudioEnabled() {
		t.Errorf("expected ContinuousConfig.AudioEnabled() to be false when set false")
	}
}

type ffprobeOutput struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Duration  string `json:"duration"`
	} `json:"streams"`
}

func probeMedia(t *testing.T, path string) ffprobeOutput {
	t.Helper()
	cmd := exec.Command("ffprobe", "-v", "error", "-show_streams", "-of", "json", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe failed on %s: %v\n%s", path, err, string(out))
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("failed to parse ffprobe json: %v\n%s", err, string(out))
	}
	return parsed
}

func TestMonitorEndToEndAudioLiveAndContinuousRecording(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not found in PATH")
	}

	tmpDir := t.TempDir()
	inputFile := filepath.Join(tmpDir, "cam_g711.mkv")
	// Generate a 3-second 320x240 10fps video + 8kHz G.711 mu-law mono audio file (typical IP camera stream).
	cmd := exec.Command("ffmpeg", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=3:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=8000:duration=3",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "pcm_mulaw", "-ar", "8000", "-ac", "1",
		inputFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to generate synthetic A/V test file: %v\n%s", err, string(out))
	}

	audioOn := true
	fs := videosource.NewFileSource("audio-cam", inputFile)
	fs.SetAudioEnabled(true)
	reader := videosource.NewVideoReader(fs, 10, 10)
	mon := NewMonitor("audio-cam", reader)
	mon.SetMotion(&motion.Config{Skip: true})
	mon.SetTensor(&tensor.Config{Skip: true})
	mon.SetFace(&face.Config{Skip: true})
	mon.SetBufferSeconds(2)
	mon.SetContinuous(tmpDir, &ContinuousConfig{
		TimeoutSec:       5,
		MaxSec:           30,
		DeleteAfterHours: 24,
		DeleteAfterGB:    2,
		BufferSeconds:    2,
		FileType:         "mp4",
		Audio:            &audioOn,
	})

	audioSub := mon.SubscribeAudio(128)
	defer audioSub.Unsubscribe()

	var receivedChunks atomic.Int64
	var receivedBytes atomic.Int64
	var sawHasAudio atomic.Bool
	var sawFormatValid atomic.Bool
	audioDone := make(chan struct{})
	go func() {
		defer close(audioDone)
		for msg := range audioSub.Ch {
			if len(msg.Data.Data) > 0 && msg.Data.Format().IsValid() {
				receivedChunks.Add(1)
				receivedBytes.Add(int64(len(msg.Data.Data)))
				if mon.HasAudio() {
					sawHasAudio.Store(true)
				}
				if mon.AudioFormat().IsValid() {
					sawFormatValid.Store(true)
				}
			}
		}
	}()

	mon.Start()

	// Wait for the 3-second file to finish streaming naturally or up to 10s.
	waitDone := make(chan struct{})
	go func() {
		mon.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(10 * time.Second):
		mon.Stop()
		<-waitDone
	}
	<-audioDone

	if !sawHasAudio.Load() {
		t.Fatalf("expected Monitor.HasAudio() to be true while streaming A/V source")
	}
	if !sawFormatValid.Load() {
		t.Fatalf("expected valid Monitor.AudioFormat() while streaming A/V source")
	}

	if receivedChunks.Load() == 0 || receivedBytes.Load() == 0 {
		t.Fatalf("expected live audio subscriber to receive PCM chunks, got chunks=%d bytes=%d",
			receivedChunks.Load(), receivedBytes.Load())
	}

	contDir := filepath.Join(tmpDir, "continuous")
	entries, err := os.ReadDir(contDir)
	if err != nil {
		t.Fatalf("failed to read continuous dir: %v", err)
	}
	var mp4Files []string
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".mp4" {
			mp4Files = append(mp4Files, filepath.Join(contDir, e.Name()))
		}
	}
	if len(mp4Files) == 0 {
		t.Fatalf("expected at least one recorded continuous MP4 in %s", contDir)
	}

	for _, f := range mp4Files {
		probe := probeMedia(t, f)
		hasVideo := false
		hasAAC := false
		for _, s := range probe.Streams {
			if s.CodecType == "video" {
				hasVideo = true
			}
			if s.CodecType == "audio" && s.CodecName == "aac" {
				hasAAC = true
			}
		}
		if !hasVideo || !hasAAC {
			t.Errorf("recorded file %s expected video+aac streams, got %+v", f, probe.Streams)
		}
	}
}

func TestMonitorStopWithDelayBufferAndAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found in PATH")
	}

	tmpDir := t.TempDir()
	inputFile := filepath.Join(tmpDir, "cam_delay_audio.mp4")
	cmd := exec.Command("ffmpeg", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=5:size=320x240:rate=8",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=5",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ar", "16000", "-ac", "1",
		inputFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to generate synthetic A/V test file: %v\n%s", err, string(out))
	}

	fs := videosource.NewFileSource("delay-audio-cam", inputFile)
	fs.SetAudioEnabled(true)
	reader := videosource.NewVideoReader(fs, 8, 8)
	mon := NewMonitor("delay-audio-cam", reader)
	mon.SetMotion(&motion.Config{Skip: true})
	mon.SetTensor(&tensor.Config{Skip: true})
	mon.SetFace(&face.Config{Skip: true})
	mon.SetDelayBufferDuration(250)

	mon.Start()
	// Allow enough time for both delayBuffer and audioDelayBuffer to accumulate buffered chunks.
	time.Sleep(600 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		mon.Stop()
		mon.Wait()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Monitor.Stop()/Wait() timed out with delayBufferMilliSeconds > 0 and active audio")
	}
}

func countVideoPackets(t *testing.T, mediaPath string) int {
	t.Helper()
	cmd := exec.Command("ffprobe", "-v", "error", "-count_packets", "-select_streams", "v:0",
		"-show_entries", "stream=nb_read_packets", "-of", "json", mediaPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe count_packets failed on %s: %v\n%s", mediaPath, err, string(out))
	}
	var res struct {
		Streams []struct {
			NbReadPackets string `json:"nb_read_packets"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &res); err != nil || len(res.Streams) == 0 {
		t.Fatalf("ffprobe parse failed on %s: %v\n%s", mediaPath, err, string(out))
	}
	n, err := strconv.Atoi(res.Streams[0].NbReadPackets)
	if err != nil {
		t.Fatalf("invalid nb_read_packets %q: %v", res.Streams[0].NbReadPackets, err)
	}
	return n
}

func TestDetectionSlotDropOldestAndCleanup(t *testing.T) {
	slot := newDetectionSlot()

	m1 := gocv.NewMatWithSize(16, 16, gocv.MatTypeCV8UC3)
	img1 := videosource.NewImage(m1)
	det1 := newPendingDetection()
	m2 := gocv.NewMatWithSize(32, 32, gocv.MatTypeCV8UC3)
	img2 := videosource.NewImage(m2)
	det2 := newPendingDetection()

	if dropped := slot.Offer(img1, det1); dropped {
		t.Fatalf("expected first Offer not to report drop")
	}
	if dropped := slot.Offer(img2, det2); !dropped {
		t.Fatalf("expected second Offer to drop oldest unconsumed frame")
	}

	// Dropped frame's pendingDetection must be completed immediately with empty results
	select {
	case <-det1.done:
	default:
		t.Fatalf("expected dropped frame's pendingDetection to be completed immediately")
	}

	got, gotDet, ok := slot.Take()
	if !ok || got == nil || gotDet != det2 {
		t.Fatalf("expected Take() to return latest frame and its pendingDetection")
	}
	if got.Width() != 32 || got.Height() != 32 {
		t.Fatalf("expected latest 32x32 frame, got %dx%d", got.Width(), got.Height())
	}
	select {
	case <-det2.done:
		t.Fatalf("expected taken frame's pendingDetection to remain open until detection completes")
	default:
	}
	got.Cleanup()

	// Close() (natural EOF) preserves a queued frame so Take() drains it before returning ok=false
	mQueued := gocv.NewMatWithSize(24, 24, gocv.MatTypeCV8UC3)
	imgQueued := videosource.NewImage(mQueued)
	detQueued := newPendingDetection()
	if dropped := slot.Offer(imgQueued, detQueued); dropped {
		t.Fatalf("expected Offer to empty slot not to drop")
	}
	slot.Close()
	gotLast, gotLastDet, ok := slot.Take()
	if !ok || gotLast == nil || gotLastDet != detQueued || gotLast.Width() != 24 {
		t.Fatalf("expected Take() after Close() to drain final queued 24x24 frame")
	}
	gotLast.Cleanup()
	// Subsequent Take() after Close() returns ok=false immediately
	if _, _, ok := slot.Take(); ok {
		t.Fatalf("expected Take() to return ok=false after draining Close()")
	}

	// Cancel() (Stop) discards a queued frame and completes its pendingDetection immediately
	slotCancel := newDetectionSlot()
	mCancel := gocv.NewMatWithSize(20, 20, gocv.MatTypeCV8UC3)
	imgCancel := videosource.NewImage(mCancel)
	detCancel := newPendingDetection()
	slotCancel.Offer(imgCancel, detCancel)
	slotCancel.Cancel()
	select {
	case <-detCancel.done:
	default:
		t.Fatalf("expected Cancel() to complete queued frame's pendingDetection immediately")
	}
	if _, _, ok := slotCancel.Take(); ok {
		t.Fatalf("expected Take() to return ok=false after Cancel()")
	}

	// Closing wakes a blocked Take()
	slot2 := newDetectionSlot()
	takeDone := make(chan bool, 1)
	go func() {
		_, _, ok := slot2.Take()
		takeDone <- ok
	}()
	time.Sleep(20 * time.Millisecond)
	slot2.Close()

	select {
	case ok := <-takeDone:
		if ok {
			t.Fatalf("expected Take() to return ok=false after Close()")
		}
	case <-time.After(time.Second):
		t.Fatal("Take() did not unblock on Close()")
	}

	// Offer after Close cleans up and completes pendingDetection immediately without panicking
	m3 := gocv.NewMatWithSize(16, 16, gocv.MatTypeCV8UC3)
	img3 := videosource.NewImage(m3)
	det3 := newPendingDetection()
	if dropped := slot.Offer(img3, det3); dropped {
		t.Fatalf("expected Offer after Close to return dropped=false")
	}
	select {
	case <-det3.done:
	default:
		t.Fatalf("expected Offer after Close to complete pendingDetection")
	}
}

func TestMonitorLiveViewExactFrameOverlay(t *testing.T) {
	mon := NewMonitor("overlay-cam", nil)
	mon.SetDetectionOverlayTimeoutMs(60)
	defer mon.pubsub.Close()

	sub := mon.Subscribe(16)
	defer sub.Unsubscribe()

	liveChan := make(chan fastFrame, 16)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go mon.publishLiveView(liveChan, wg)

	makeFrame := func(w, h int) *videosource.ProcessedImage {
		mat := gocv.NewMatWithSize(h, w, gocv.MatTypeCV8UC3)
		return videosource.NewProcessedImage(*videosource.NewImage(mat))
	}

	// 1) Analyzed frame with detections -> receives its exact detections
	f1 := makeFrame(32, 32)
	det1 := newPendingDetection()
	mon.enqueueInFlightDetection(f1.Original.SharedMat, det1)
	liveChan <- fastFrame{img: f1, det: det1}

	res1 := f1.Ref()
	res1.Motions = []videosource.MotionInfo{{Rect: image.Rect(1, 2, 10, 20)}}
	res1.Objects = []videosource.ObjectInfo{{Rect: image.Rect(5, 6, 30, 30), Description: "person", Percentage: 91}}
	res1.Faces = []videosource.FaceInfo{{Rect: image.Rect(8, 9, 20, 25), Percentage: 88}}
	mon.completeInFlightDetection(res1)
	res1.Cleanup()

	// 2) Unanalyzed frame (e.g. skipped by maxDetectionFps) -> MUST NOT inherit f1's detections
	f2 := makeFrame(34, 34)
	liveChan <- fastFrame{img: f2, det: nil}

	// 3) Analyzed frame after object leaves view (empty detections) -> MUST be unmarked
	f3 := makeFrame(36, 36)
	det3 := newPendingDetection()
	mon.enqueueInFlightDetection(f3.Original.SharedMat, det3)
	liveChan <- fastFrame{img: f3, det: det3}

	res3 := f3.Ref()
	mon.completeInFlightDetection(res3)
	res3.Cleanup()

	// 4) Analyzed frame whose detection times out -> emitted unmarked without stalling
	f4 := makeFrame(38, 38)
	det4 := newPendingDetection()
	mon.enqueueInFlightDetection(f4.Original.SharedMat, det4)
	liveChan <- fastFrame{img: f4, det: det4}

	// 5) Subsequent analyzed frame completing -> skips uncompleted f4 in queue and marks f5 accurately
	f5 := makeFrame(40, 40)
	det5 := newPendingDetection()
	mon.enqueueInFlightDetection(f5.Original.SharedMat, det5)
	liveChan <- fastFrame{img: f5, det: det5}

	res5 := f5.Ref()
	res5.Objects = []videosource.ObjectInfo{{Rect: image.Rect(2, 3, 25, 25), Description: "car", Percentage: 85}}
	// Complete f5 after f4's timeout expires so we test both timeout on f4 and queue cleanup on f5
	time.AfterFunc(80*time.Millisecond, func() {
		mon.completeInFlightDetection(res5)
		res5.Cleanup()
	})

	recv := func(idx int) *videosource.ProcessedImage {
		t.Helper()
		select {
		case msg, ok := <-sub.Ch:
			if !ok || msg.Data == nil {
				t.Fatalf("frame %d: unexpected closed/nil message", idx)
			}
			return msg.Data
		case <-time.After(2 * time.Second):
			t.Fatalf("frame %d: timed out waiting for published live frame", idx)
			return nil
		}
	}

	got1 := recv(1)
	defer got1.Cleanup()
	if got1.Original.Width() != 32 || len(got1.Motions) != 1 || len(got1.Objects) != 1 || len(got1.Faces) != 1 {
		t.Fatalf("frame 1: expected exact detections on 32x32 frame, got w=%d m=%d o=%d f=%d",
			got1.Original.Width(), len(got1.Motions), len(got1.Objects), len(got1.Faces))
	}
	if got1.Objects[0].Description != "person" || got1.Objects[0].Percentage != 91 {
		t.Fatalf("frame 1: unexpected object: %+v", got1.Objects[0])
	}

	got2 := recv(2)
	defer got2.Cleanup()
	if got2.Original.Width() != 34 || got2.HasMotion() || got2.HasObject() || got2.HasFace() {
		t.Fatalf("frame 2: unanalyzed frame must never be mis-marked, got w=%d m=%d o=%d f=%d",
			got2.Original.Width(), len(got2.Motions), len(got2.Objects), len(got2.Faces))
	}

	got3 := recv(3)
	defer got3.Cleanup()
	if got3.Original.Width() != 36 || got3.HasMotion() || got3.HasObject() || got3.HasFace() {
		t.Fatalf("frame 3: empty detection result must leave frame unmarked, got w=%d m=%d o=%d f=%d",
			got3.Original.Width(), len(got3.Motions), len(got3.Objects), len(got3.Faces))
	}

	got4 := recv(4)
	defer got4.Cleanup()
	if got4.Original.Width() != 38 || got4.HasMotion() || got4.HasObject() || got4.HasFace() {
		t.Fatalf("frame 4: timed-out detection must publish unmarked, got w=%d m=%d o=%d f=%d",
			got4.Original.Width(), len(got4.Motions), len(got4.Objects), len(got4.Faces))
	}

	got5 := recv(5)
	defer got5.Cleanup()
	if got5.Original.Width() != 40 || len(got5.Objects) != 1 || got5.Objects[0].Description != "car" {
		t.Fatalf("frame 5: expected exact 'car' object on 40x40 frame, got w=%d objects=%+v",
			got5.Original.Width(), got5.Objects)
	}

	close(liveChan)
	wg.Wait()
	mon.clearInFlightDetections()
}

func TestMonitorLiveViewZeroOverlayTimeout(t *testing.T) {
	mon := NewMonitor("zero-overlay-cam", nil)
	mon.SetDetectionOverlayTimeoutMs(0)
	defer mon.pubsub.Close()

	sub := mon.Subscribe(16)
	defer sub.Unsubscribe()

	liveChan := make(chan fastFrame, 16)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go mon.publishLiveView(liveChan, wg)

	makeFrame := func(w, h int) *videosource.ProcessedImage {
		mat := gocv.NewMatWithSize(h, w, gocv.MatTypeCV8UC3)
		return videosource.NewProcessedImage(*videosource.NewImage(mat))
	}

	// 1) Incomplete detection with timeout=0 -> must publish immediately (well under 100ms) unmarked
	f1 := makeFrame(32, 32)
	det1 := newPendingDetection()
	start := time.Now()
	liveChan <- fastFrame{img: f1, det: det1}

	select {
	case msg := <-sub.Ch:
		elapsed := time.Since(start)
		if elapsed > 150*time.Millisecond {
			t.Fatalf("expected timeout=0 to publish immediately without waiting, took %v", elapsed)
		}
		if msg.Data.HasMotion() || msg.Data.HasObject() {
			t.Fatalf("expected incomplete detection with timeout=0 to publish unmarked")
		}
		msg.Data.Cleanup()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for immediate publish with timeout=0")
	}

	// 2) Already-completed detection with timeout=0 -> must still apply its boxes
	f2 := makeFrame(34, 34)
	det2 := newPendingDetection()
	res2 := f2.Ref()
	res2.Motions = []videosource.MotionInfo{{Rect: image.Rect(1, 2, 10, 20)}}
	det2.complete(res2)
	res2.Cleanup()
	liveChan <- fastFrame{img: f2, det: det2}

	select {
	case msg := <-sub.Ch:
		if len(msg.Data.Motions) != 1 {
			t.Fatalf("expected already-completed detection to apply even with timeout=0, got %d motions", len(msg.Data.Motions))
		}
		msg.Data.Cleanup()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for completed frame with timeout=0")
	}

	close(liveChan)
	wg.Wait()
}

func TestMonitorDecoupledHighFpsWithSlowLiveSubscriber(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not found in PATH")
	}

	tmpDir := t.TempDir()
	inputFile := filepath.Join(tmpDir, "cam_30fps.mp4")
	// 2 seconds at 30fps (60 frames)
	cmd := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=30",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "15", "-an",
		inputFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s", err, string(out))
	}

	fs := videosource.NewFileSource("highfps-cam", inputFile)
	reader := videosource.NewVideoReader(fs, 30, 30)
	mon := NewMonitor("highfps-cam", reader)
	// Motion enabled (real MOG2 detection), Tensor/Face skipped (no model weights required in unit test)
	mon.SetMotion(&motion.Config{Skip: false})
	mon.SetTensor(&tensor.Config{Skip: true})
	mon.SetFace(&face.Config{Skip: true})
	mon.SetMaxDetectionFps(5)
	mon.SetBufferSeconds(2)
	mon.SetContinuous(tmpDir, &ContinuousConfig{
		TimeoutSec:       5,
		MaxSec:           30,
		DeleteAfterHours: 24,
		DeleteAfterGB:    2,
		BufferSeconds:    2,
		FileType:         "mp4",
		PortableOnly:     true,
	})

	// Attach a deliberately stalled live subscriber (buffer=1, never drains during stream)
	slowSub := mon.Subscribe(1)
	defer func() {
		slowSub.Unsubscribe()
		for msg := range slowSub.Ch {
			if msg.Data != nil {
				msg.Data.Cleanup()
			}
		}
	}()

	// Attach a fast live subscriber to verify high-FPS throughput is unimpeded
	fastSub := mon.Subscribe(128)
	var fastFrames atomic.Int64
	fastDone := make(chan struct{})
	go func() {
		defer close(fastDone)
		for msg := range fastSub.Ch {
			if msg.Data != nil {
				fastFrames.Add(1)
				msg.Data.Cleanup()
			}
		}
	}()

	start := time.Now()
	mon.Start()

	waitDone := make(chan struct{})
	go func() {
		mon.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(10 * time.Second):
		mon.Stop()
		<-waitDone
		t.Fatal("Monitor stalled (slow subscriber or detection blocked fast path)")
	}
	fastSub.Unsubscribe()
	<-fastDone

	elapsed := time.Since(start)
	if elapsed > 6*time.Second {
		t.Fatalf("expected 2s 30fps stream to complete promptly without stalling, took %v", elapsed)
	}
	if got := fastFrames.Load(); got < 45 {
		t.Fatalf("expected fast live subscriber to receive >=45 frames at 30fps despite slow subscriber, got %d", got)
	}

	detStats := mon.GetDetectionStats()
	if detStats == nil || detStats.AcceptedTotal == 0 {
		t.Fatalf("expected decoupled detection lane to process frames, got %+v", detStats)
	}
	// Rate-limited to 5fps over 2s -> should process far fewer frames than the 60-frame fast path
	if detStats.AcceptedTotal > 25 {
		t.Fatalf("expected MaxDetectionFps(5) to cap detection frames below 25 over 2s, got %d", detStats.AcceptedTotal)
	}
}

func TestMonitorEndToEndPassthroughContinuousAndAsyncPortable(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not found in PATH")
	}

	tmpDir := t.TempDir()
	inputFile := filepath.Join(tmpDir, "cam_pt_30fps.mp4")
	// 3 seconds at 30fps (90 frames), GOP=15, 640x360 H.264 + 48kHz mono AAC
	cmd := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=3:size=640x360:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=3",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "15", "-keyint_min", "15", "-sc_threshold", "0",
		"-c:a", "aac", "-ar", "48000", "-ac", "1",
		inputFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s", err, string(out))
	}

	boolTrue := true
	fs := videosource.NewFileSource("pt-mon", inputFile)
	fs.SetAudioEnabled(true)
	fs.SetPacketPassthroughEnabled(true)
	fs.SetMaxDecodeFps(5)

	reader := videosource.NewVideoReader(fs, 30, 30)
	reader.SetPacketPassthroughEnabled(true)
	reader.SetMaxDecodeFps(5)

	mon := NewMonitor("pt-mon", reader)
	mon.SetMotion(&motion.Config{Skip: false})
	mon.SetTensor(&tensor.Config{Skip: true})
	mon.SetFace(&face.Config{Skip: true})
	mon.SetMaxDetectionFps(5)
	mon.SetBufferSeconds(2)
	mon.SetContinuous(tmpDir, &ContinuousConfig{
		TimeoutSec:       5,
		MaxSec:           30,
		DeleteAfterHours: 24,
		DeleteAfterGB:    2,
		BufferSeconds:    2,
		FileType:         "mp4",
		PortableOnly:     false,
		Audio:            &boolTrue,
		Passthrough:      &boolTrue,
		AsyncPortable:    &boolTrue,
	})

	mon.Start()

	waitDone := make(chan struct{})
	go func() {
		mon.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(15 * time.Second):
		mon.Stop()
		<-waitDone
		t.Fatal("Monitor passthrough test timed out")
	}

	contDir := filepath.Join(tmpDir, "continuous")
	entries, err := os.ReadDir(contDir)
	if err != nil {
		t.Fatalf("read continuous dir failed: %v", err)
	}
	var fullPath, portablePath, previewPath string
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, "_Full.mp4") {
			fullPath = filepath.Join(contDir, name)
		} else if strings.HasSuffix(name, "_Portable.mp4") {
			portablePath = filepath.Join(contDir, name)
		} else if strings.HasSuffix(name, ".preview") {
			previewPath = filepath.Join(contDir, name)
		}
	}
	if fullPath == "" || portablePath == "" || previewPath == "" {
		t.Fatalf("expected _Full.mp4, async _Portable.mp4, and .preview in %v", entries)
	}

	fullProbe := probeMedia(t, fullPath)
	hasH264, hasAAC := false, false
	for _, s := range fullProbe.Streams {
		if s.CodecType == "video" && s.CodecName == "h264" {
			hasH264 = true
		}
		if s.CodecType == "audio" && s.CodecName == "aac" {
			hasAAC = true
		}
	}
	if !hasH264 || !hasAAC {
		t.Fatalf("expected H.264 + AAC in %s, got %+v", fullPath, fullProbe.Streams)
	}
	if n := countVideoPackets(t, fullPath); n < 85 {
		t.Fatalf("expected >=85 full-FPS stream-copied packets in %s despite maxDecodeFps=5, got %d", fullPath, n)
	}

	portProbe := probeMedia(t, portablePath)
	pVideo, pAAC := false, false
	for _, s := range portProbe.Streams {
		if s.CodecType == "video" {
			pVideo = true
		}
		if s.CodecType == "audio" && s.CodecName == "aac" {
			pAAC = true
		}
	}
	if !pVideo || !pAAC {
		t.Fatalf("expected video + copied AAC in async portable %s, got %+v", portablePath, portProbe.Streams)
	}
}

func TestMonitorPassthroughEventRecordReplay(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not found in PATH")
	}

	tmpDir := t.TempDir()
	inputFile := filepath.Join(tmpDir, "replay_single_gop.mp4")
	// 2s @ 8fps (16 frames) with a single keyframe at frame 0 (GOP=60)
	cmd := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x180:rate=8",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "60", "-keyint_min", "60", "-sc_threshold", "0",
		inputFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s", err, string(out))
	}

	boolTrue := true
	fs := videosource.NewFileSource("replay-mon", inputFile)
	fs.SetPacketPassthroughEnabled(true)
	fs.SetMaxDecodeFps(4)

	reader := videosource.NewVideoReader(fs, 8, 4)
	reader.SetPacketPassthroughEnabled(true)
	reader.SetMaxDecodeFps(4)

	mon := NewMonitor("replay-mon", reader)
	mon.SetMotion(&motion.Config{Skip: true})
	mon.SetTensor(&tensor.Config{Skip: true})
	mon.SetFace(&face.Config{Skip: true})
	mon.SetRecord(tmpDir, &RecordConfig{
		RecordObjects:    true,
		MaxPreSec:        4,
		TimeoutSec:       5,
		MaxSec:           30,
		DeleteAfterHours: 24,
		DeleteAfterGB:    2,
		FileType:         "mp4",
		PortableOnly:     true,
		Passthrough:      &boolTrue,
	})
	mon.SetContinuous(tmpDir, &ContinuousConfig{
		TimeoutSec:       5,
		MaxSec:           30,
		DeleteAfterHours: 24,
		DeleteAfterGB:    2,
		FileType:         "mp4",
		PortableOnly:     true,
		Passthrough:      &boolTrue,
	})

	// Trigger event recording midway through the replay
	liveSub := mon.Subscribe(16)
	mon.Start()

	go func() {
		frames := 0
		for msg := range liveSub.Ch {
			if msg.Data != nil {
				msg.Data.Cleanup()
			}
			frames++
			if frames == 4 {
				mon.record.Trigger()
			}
		}
	}()

	waitDone := make(chan struct{})
	go func() {
		mon.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(15 * time.Second):
		mon.Stop()
		<-waitDone
		t.Fatal("Monitor replay test timed out")
	}
	liveSub.Unsubscribe()

	recEntries, err := os.ReadDir(filepath.Join(tmpDir, "recordings"))
	if err != nil {
		t.Fatalf("read recordings dir failed: %v", err)
	}
	var recPortable string
	for _, e := range recEntries {
		if strings.HasSuffix(e.Name(), "_Portable.mp4") {
			recPortable = filepath.Join(tmpDir, "recordings", e.Name())
		}
	}
	if recPortable == "" {
		t.Fatalf("expected passthrough event recording _Portable.mp4, got %v", recEntries)
	}
	if n := countVideoPackets(t, recPortable); n < 15 {
		t.Fatalf("expected >=15 stream-copied packets in event recording %s, got %d", recPortable, n)
	}

	contEntries, err := os.ReadDir(filepath.Join(tmpDir, "continuous"))
	if err != nil {
		t.Fatalf("read continuous dir failed: %v", err)
	}
	var contPortable string
	for _, e := range contEntries {
		if strings.HasSuffix(e.Name(), "_Portable.mp4") {
			contPortable = filepath.Join(tmpDir, "continuous", e.Name())
		}
	}
	if contPortable == "" {
		t.Fatalf("expected passthrough continuous _Portable.mp4, got %v", contEntries)
	}
}

func TestMonitorMaxDetectionFpsCadence(t *testing.T) {
	mon := NewMonitor("cadence_test", nil)
	defer mon.detectionStats.Close()
	mon.SetMaxDetectionFps(10) // 100ms interval, tolerance up to 5ms

	inChan := make(chan videosource.Image, 32)
	fastOut := make(chan fastFrame, 32)
	detSlot := newDetectionSlot()

	offered := 0
	var detWg sync.WaitGroup
	detWg.Add(1)
	go func() {
		defer detWg.Done()
		for {
			img, det, ok := detSlot.Take()
			if !ok {
				return
			}
			offered++
			det.complete(nil)
			img.Cleanup()
		}
	}()

	var fanWg sync.WaitGroup
	fanWg.Add(1)
	go func() {
		defer fanWg.Done()
		mon.fanOutReader(inChan, fastOut, detSlot)
	}()

	// Drain fastOut so fanOutReader never blocks.
	var fastWg sync.WaitGroup
	fastWg.Add(1)
	go func() {
		defer fastWg.Done()
		for f := range fastOut {
			if f.img != nil {
				f.img.Cleanup()
			}
		}
	}()

	// Send 13 frames spaced at 33ms (~30fps, total ~396ms -> expect 5 detection offers: 0, 3, 6, 9, 12).
	// Without drift-free cadence + jitter tolerance, 3*33ms=99ms < 100ms would drop to 4 frames (~7.5fps).
	start := time.Now()
	for i := 0; i < 13; i++ {
		if i > 0 {
			target := start.Add(time.Duration(i) * 33 * time.Millisecond)
			if d := time.Until(target); d > 0 {
				time.Sleep(d)
			}
		}
		mat := gocv.NewMatWithSize(16, 16, gocv.MatTypeCV8UC3)
		img := videosource.NewImage(mat)
		inChan <- *img
	}
	close(inChan)
	fanWg.Wait()
	fastWg.Wait()
	detWg.Wait()

	if offered < 5 {
		t.Fatalf("expected >=5 detection offers over ~400ms at maxDetectionFps=10 on 30fps input, got %d", offered)
	}
}

