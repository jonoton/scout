package monitor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewConfigDefaultCaptureTimeout(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test_config.yaml")

	yamlContent := `
maxSourceFps: 10
maxOutputFps: 10
quality: 80
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	conf := NewConfig(configPath)
	if conf == nil {
		t.Fatalf("expected non-nil config")
	}

	if conf.CaptureTimeoutMilliSeconds != 3000 {
		t.Errorf("expected default CaptureTimeoutMilliSeconds to be 3000, got %d", conf.CaptureTimeoutMilliSeconds)
	}
}

func TestNewConfigCustomCaptureTimeout(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test_config.yaml")

	yamlContent := `
maxSourceFps: 10
maxOutputFps: 10
captureTimeoutMilliSeconds: 5000
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	conf := NewConfig(configPath)
	if conf == nil {
		t.Fatalf("expected non-nil config")
	}

	if conf.CaptureTimeoutMilliSeconds != 5000 {
		t.Errorf("expected custom CaptureTimeoutMilliSeconds to be 5000, got %d", conf.CaptureTimeoutMilliSeconds)
	}
}

func TestNewConfigCaptureOptionsAndTolerance(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test_config.yaml")

	yamlContent := `
url: "rtsp://10.0.0.1:554/stream"
maxSourceFps: 15
maxOutputFps: 15
captureOptions: "rtsp_transport;tcp|err_detect;explode"
captureMaxFailureTolerance: 5
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	conf := NewConfig(configPath)
	if conf == nil {
		t.Fatalf("expected non-nil config")
	}

	if conf.CaptureOptions != "rtsp_transport;tcp|err_detect;explode" {
		t.Errorf("expected CaptureOptions to be 'rtsp_transport;tcp|err_detect;explode', got %s", conf.CaptureOptions)
	}
	if conf.CaptureMaxFailureTolerance != 5 {
		t.Errorf("expected CaptureMaxFailureTolerance to be 5, got %d", conf.CaptureMaxFailureTolerance)
	}
}

func TestHighFpsConfigParsingAndDefaults(t *testing.T) {
	tempDir := t.TempDir()

	// Defaults when omitted
	monDefaultPath := filepath.Join(tempDir, "mon_default.yaml")
	if err := os.WriteFile(monDefaultPath, []byte("maxSourceFps: 30\nmaxOutputFps: 30\n"), 0644); err != nil {
		t.Fatal(err)
	}
	monDef := NewConfig(monDefaultPath)
	if monDef == nil {
		t.Fatal("expected non-nil default monitor config")
	}
	if monDef.PassthroughEnabled() {
		t.Errorf("expected PassthroughEnabled default false")
	}
	if monDef.MaxDetectionFps != 0 || monDef.MaxDecodeFps != 0 || monDef.DetectionOverlayTimeoutMs != nil || monDef.DetectionOverlayTimeout() != 1000 {
		t.Errorf("expected defaults det=0 dec=0 overlay=nil(1000), got det=%d dec=%d overlay=%v(%d)",
			monDef.MaxDetectionFps, monDef.MaxDecodeFps, monDef.DetectionOverlayTimeoutMs, monDef.DetectionOverlayTimeout())
	}

	// Explicit detectionOverlayTimeoutMs: 0 disables live-view wait
	monZeroOverlayPath := filepath.Join(tempDir, "mon_zero_overlay.yaml")
	if err := os.WriteFile(monZeroOverlayPath, []byte("maxSourceFps: 30\nmaxOutputFps: 30\ndetectionOverlayTimeoutMs: 0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	monZeroOverlay := NewConfig(monZeroOverlayPath)
	if monZeroOverlay == nil || monZeroOverlay.DetectionOverlayTimeoutMs == nil || monZeroOverlay.DetectionOverlayTimeout() != 0 {
		t.Errorf("expected explicit detectionOverlayTimeoutMs: 0 to return 0, got %+v", monZeroOverlay)
	}

	// Explicit high-FPS monitor config
	monPath := filepath.Join(tempDir, "mon_highfps.yaml")
	monYAML := `
maxSourceFps: 30
maxOutputFps: 30
maxDetectionFps: 5
maxDecodeFps: 10
detectionOverlayTimeoutMs: 750
passthrough: true
`
	if err := os.WriteFile(monPath, []byte(monYAML), 0644); err != nil {
		t.Fatal(err)
	}
	monConf := NewConfig(monPath)
	if monConf == nil {
		t.Fatal("expected non-nil high-fps monitor config")
	}
	if monConf.MaxDetectionFps != 5 || monConf.MaxDecodeFps != 10 || monConf.DetectionOverlayTimeout() != 750 || !monConf.PassthroughEnabled() {
		t.Errorf("unexpected high-fps monitor config: %+v", monConf)
	}

	// RecordConfig defaults & explicit values
	recDef := &RecordConfig{}
	if recDef.PassthroughEnabled() || recDef.HardwareEncodeEnabled() || recDef.AsyncPortableEnabled() {
		t.Errorf("expected RecordConfig high-fps options to default to false")
	}
	recPath := filepath.Join(tempDir, "record.yaml")
	recYAML := `
recordObjects: true
maxPreSec: 4
timeoutSec: 10
maxSec: 60
passthrough: true
hardwareEncode: true
asyncPortable: true
`
	if err := os.WriteFile(recPath, []byte(recYAML), 0644); err != nil {
		t.Fatal(err)
	}
	recConf := NewRecordConfig(recPath)
	if recConf == nil || !recConf.PassthroughEnabled() || !recConf.HardwareEncodeEnabled() || !recConf.AsyncPortableEnabled() {
		t.Errorf("expected all RecordConfig high-fps flags true, got %+v", recConf)
	}

	// ContinuousConfig defaults & explicit values
	contDef := &ContinuousConfig{}
	if contDef.PassthroughEnabled() || contDef.HardwareEncodeEnabled() || contDef.AsyncPortableEnabled() {
		t.Errorf("expected ContinuousConfig high-fps options to default to false")
	}
	contPath := filepath.Join(tempDir, "continuous.yaml")
	contYAML := `
timeoutSec: 10
maxSec: 60
passthrough: true
hardwareEncode: true
asyncPortable: true
`
	if err := os.WriteFile(contPath, []byte(contYAML), 0644); err != nil {
		t.Fatal(err)
	}
	contConf := NewContinuousConfig(contPath)
	if contConf == nil || !contConf.PassthroughEnabled() || !contConf.HardwareEncodeEnabled() || !contConf.AsyncPortableEnabled() {
		t.Errorf("expected all ContinuousConfig high-fps flags true, got %+v", contConf)
	}
}

