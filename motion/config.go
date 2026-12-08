package motion

import (
	"os"

	log "github.com/sirupsen/logrus"

	"gopkg.in/yaml.v2"
)

// Config contains the parameters for Motion detection
type Config struct {
	Skip                bool    `yaml:"skip,omitempty"`
	Padding             int     `yaml:"padding,omitempty"`
	ScaleWidth          int     `yaml:"scaleWidth,omitempty"`
	MinimumPercentage   float64 `yaml:"minPercentage,omitempty"`
	MaximumPercentage   int     `yaml:"maxPercentage,omitempty"`
	MaxMotions          int     `yaml:"maxMotions,omitempty"`
	OverloadPercent     int     `yaml:"overloadPercent,omitempty"`
	ThresholdPercent    int     `yaml:"thresholdPercent,omitempty"`
	NoiseReduction      int     `yaml:"noiseReduction,omitempty"`
	HighlightColor      string  `yaml:"highlightColor,omitempty"`
	HighlightThickness  int     `yaml:"highlightThickness,omitempty"`
	BackgroundHistory   int     `yaml:"backgroundHistory,omitempty"`
	BackgroundThreshold int     `yaml:"backgroundThreshold,omitempty"`
	DetectShadows       *bool   `yaml:"detectShadows,omitempty"`
	ClosingSize         int     `yaml:"closingSize,omitempty"`
	MinMotionFrames     int     `yaml:"minMotionFrames,omitempty"`
	MergeOverlapPercent int     `yaml:"mergeOverlapPercent,omitempty"`
	GridSize            int     `yaml:"gridSize,omitempty"`
	MergeDistance       int     `yaml:"mergeDistance,omitempty"`
}

// NewConfig creates a new Config
func NewConfig(configPath string) *Config {
	c := &Config{
		MinimumPercentage:   -1,
		MergeOverlapPercent: -1,
		MergeDistance:       -1,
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
	return c
}
