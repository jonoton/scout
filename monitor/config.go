package monitor

import (
	"os"

	log "github.com/sirupsen/logrus"

	"gopkg.in/yaml.v2"
)

// Config contains the parameters for Monitor
type Config struct {
	Filename                   string `yaml:"filename,omitempty"`
	URL                        string `yaml:"url,omitempty"`
	MaxSourceFps               int    `yaml:"maxSourceFps,omitempty"`
	MaxOutputFps               int    `yaml:"maxOutputFps,omitempty"`
	MaxDetectionFps            int    `yaml:"maxDetectionFps,omitempty"`
	MaxDecodeFps               int    `yaml:"maxDecodeFps,omitempty"`
	DetectionOverlayTimeoutMs  *int   `yaml:"detectionOverlayTimeoutMs,omitempty"`
	Quality                    int    `yaml:"quality,omitempty"`
	Audio                      *bool  `yaml:"audio,omitempty"`
	Passthrough                *bool  `yaml:"passthrough,omitempty"`
	CaptureTimeoutMilliSeconds int    `yaml:"captureTimeoutMilliSeconds,omitempty"`
	CaptureOptions             string `yaml:"captureOptions,omitempty"`
	CaptureMaxFailureTolerance int    `yaml:"captureMaxFailureTolerance,omitempty"`
	StaleTimeout               int    `yaml:"staleTimeout,omitempty"`
	StaleMaxRetry              int    `yaml:"staleMaxRetry,omitempty"`
	BufferSeconds              int    `yaml:"bufferSeconds,omitempty"`
	DelayBufferMilliSeconds    int    `yaml:"delayBufferMilliSeconds,omitempty"`
	MotionFilename             string `yaml:"motion,omitempty"`
	TensorFilename             string `yaml:"tensor,omitempty"`
	FaceFilename               string `yaml:"face,omitempty"`
	NotifyRxFilename           string `yaml:"notifyRx,omitempty"`
	AlertFilename              string `yaml:"alert,omitempty"`
	RecordFilename             string `yaml:"record,omitempty"`
	ContinuousFilename         string `yaml:"continuous,omitempty"`
}

// DetectionOverlayTimeout returns the configured live-view overlay wait timeout in milliseconds.
// Defaults to 1000 when omitted; explicit 0 (or negative) disables waiting.
func (c *Config) DetectionOverlayTimeout() int {
	if c == nil || c.DetectionOverlayTimeoutMs == nil {
		return 1000
	}
	if *c.DetectionOverlayTimeoutMs <= 0 {
		return 0
	}
	return *c.DetectionOverlayTimeoutMs
}

// AudioEnabled reports whether audio capture is enabled (opt-in; defaults to false when omitted).
func (c *Config) AudioEnabled() bool {
	if c == nil || c.Audio == nil {
		return false
	}
	return *c.Audio
}

// PassthroughEnabled reports whether compressed video packet passthrough capture is enabled (opt-in; defaults to false when omitted).
func (c *Config) PassthroughEnabled() bool {
	if c == nil || c.Passthrough == nil {
		return false
	}
	return *c.Passthrough
}

// NewConfig creates a new Config
func NewConfig(configPath string) *Config {
	c := &Config{
		CaptureTimeoutMilliSeconds: 3000,
	}
	yamlFile, err := os.ReadFile(configPath)
	if err != nil {
		log.Printf("yamlFile.Get err   #%v ", err)
		return nil
	}
	err = yaml.Unmarshal(yamlFile, c)
	if err != nil {
		log.Printf("Unmarshal: %v", err)
		return nil
	}
	if c.CaptureTimeoutMilliSeconds <= 0 {
		c.CaptureTimeoutMilliSeconds = 3000
	}
	return c
}

// RecordConfig contains the parameters for record settings
type RecordConfig struct {
	RecordObjects    bool   `yaml:"recordObjects,omitempty"`
	MaxPreSec        int    `yaml:"maxPreSec,omitempty"`
	TimeoutSec       int    `yaml:"timeoutSec,omitempty"`
	MaxSec           int    `yaml:"maxSec,omitempty"`
	DeleteAfterHours int    `yaml:"deleteAfterHours,omitempty"`
	DeleteAfterGB    int    `yaml:"deleteAfterGB,omitempty"`
	Codec            string `yaml:"codec,omitempty"`
	FileType         string `yaml:"fileType,omitempty"`
	BufferSeconds    int    `yaml:"bufferSeconds,omitempty"`
	PortableOnly     bool   `yaml:"portableOnly,omitempty"`
	Audio            *bool  `yaml:"audio,omitempty"`
	Passthrough      *bool  `yaml:"passthrough,omitempty"`
	HardwareEncode   *bool  `yaml:"hardwareEncode,omitempty"`
	AsyncPortable    *bool  `yaml:"asyncPortable,omitempty"`
}

// AudioEnabled reports whether recording audio is enabled (opt-in; defaults to false when omitted).
func (c *RecordConfig) AudioEnabled() bool {
	if c == nil || c.Audio == nil {
		return false
	}
	return *c.Audio
}

// PassthroughEnabled reports whether compressed packet stream-copy recording is enabled (opt-in; defaults to false when omitted).
func (c *RecordConfig) PassthroughEnabled() bool {
	if c == nil || c.Passthrough == nil {
		return false
	}
	return *c.Passthrough
}

// HardwareEncodeEnabled reports whether hardware video encoder probing is enabled (opt-in; defaults to false when omitted).
func (c *RecordConfig) HardwareEncodeEnabled() bool {
	if c == nil || c.HardwareEncode == nil {
		return false
	}
	return *c.HardwareEncode
}

// AsyncPortableEnabled reports whether Portable copies are generated asynchronously after Full clip close (opt-in; defaults to false when omitted).
func (c *RecordConfig) AsyncPortableEnabled() bool {
	if c == nil || c.AsyncPortable == nil {
		return false
	}
	return *c.AsyncPortable
}

// NewRecordConfig creates a new RecordConfig
func NewRecordConfig(configPath string) *RecordConfig {
	c := &RecordConfig{}
	yamlFile, err := os.ReadFile(configPath)
	if err != nil {
		log.Printf("yamlFile.Get err   #%v ", err)
		return nil
	}
	err = yaml.Unmarshal(yamlFile, c)
	if err != nil {
		log.Printf("Unmarshal: %v", err)
		return nil
	}
	return c
}

// ContinuousConfig contains the parameters for record settings
type ContinuousConfig struct {
	TimeoutSec       int    `yaml:"timeoutSec,omitempty"`
	MaxSec           int    `yaml:"maxSec,omitempty"`
	DeleteAfterHours int    `yaml:"deleteAfterHours,omitempty"`
	DeleteAfterGB    int    `yaml:"deleteAfterGB,omitempty"`
	Codec            string `yaml:"codec,omitempty"`
	FileType         string `yaml:"fileType,omitempty"`
	BufferSeconds    int    `yaml:"bufferSeconds,omitempty"`
	PortableOnly     bool   `yaml:"portableOnly,omitempty"`
	Audio            *bool  `yaml:"audio,omitempty"`
	Passthrough      *bool  `yaml:"passthrough,omitempty"`
	HardwareEncode   *bool  `yaml:"hardwareEncode,omitempty"`
	AsyncPortable    *bool  `yaml:"asyncPortable,omitempty"`
}

// AudioEnabled reports whether continuous recording audio is enabled (opt-in; defaults to false when omitted).
func (c *ContinuousConfig) AudioEnabled() bool {
	if c == nil || c.Audio == nil {
		return false
	}
	return *c.Audio
}

// PassthroughEnabled reports whether compressed packet stream-copy continuous recording is enabled (opt-in; defaults to false when omitted).
func (c *ContinuousConfig) PassthroughEnabled() bool {
	if c == nil || c.Passthrough == nil {
		return false
	}
	return *c.Passthrough
}

// HardwareEncodeEnabled reports whether hardware video encoder probing is enabled (opt-in; defaults to false when omitted).
func (c *ContinuousConfig) HardwareEncodeEnabled() bool {
	if c == nil || c.HardwareEncode == nil {
		return false
	}
	return *c.HardwareEncode
}

// AsyncPortableEnabled reports whether Portable copies are generated asynchronously after Full clip close (opt-in; defaults to false when omitted).
func (c *ContinuousConfig) AsyncPortableEnabled() bool {
	if c == nil || c.AsyncPortable == nil {
		return false
	}
	return *c.AsyncPortable
}

// NewContinuousConfig creates a new ContinuousConfig
func NewContinuousConfig(configPath string) *ContinuousConfig {
	c := &ContinuousConfig{}
	yamlFile, err := os.ReadFile(configPath)
	if err != nil {
		log.Printf("yamlFile.Get err   #%v ", err)
		return nil
	}
	err = yaml.Unmarshal(yamlFile, c)
	if err != nil {
		log.Printf("Unmarshal: %v", err)
		return nil
	}
	return c
}

// AlertConfig contains the parameters for alert notification settings
type AlertConfig struct {
	IntervalMinutes           int  `yaml:"intervalMinutes,omitempty"`
	MaxImagesPerInterval      int  `yaml:"maxImagesPerInterval,omitempty"`
	MaxSendAttachmentsPerHour int  `yaml:"maxSendAttachmentsPerHour,omitempty"`
	SaveQuality               int  `yaml:"saveQuality,omitempty"`
	SaveOriginal              bool `yaml:"saveOriginal,omitempty"`
	SaveHighlighted           bool `yaml:"saveHighlighted,omitempty"`
	SaveObjectsCount          int  `yaml:"saveObjectsCount,omitempty"`
	SaveFacesCount            int  `yaml:"saveFacesCount,omitempty"`
	TextAttachments           bool `yaml:"textAttachments,omitempty"`
	DeleteAfterHours          int  `yaml:"deleteAfterHours,omitempty"`
	DeleteAfterGB             int  `yaml:"deleteAfterGB,omitempty"`
}

// NewAlertConfig creates a new AlertConfig
func NewAlertConfig(configPath string) *AlertConfig {
	c := &AlertConfig{}
	yamlFile, err := os.ReadFile(configPath)
	if err != nil {
		log.Printf("yamlFile.Get err   #%v ", err)
		return nil
	}
	err = yaml.Unmarshal(yamlFile, c)
	if err != nil {
		log.Printf("Unmarshal: %v", err)
		return nil
	}
	return c
}
