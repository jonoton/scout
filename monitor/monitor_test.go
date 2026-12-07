package monitor

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonoton/go-videosource"
	"github.com/jonoton/scout/face"
	"github.com/jonoton/scout/motion"
	"github.com/jonoton/scout/tensor"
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
