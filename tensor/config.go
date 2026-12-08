package tensor

import (
	"os"

	log "github.com/sirupsen/logrus"

	"gopkg.in/yaml.v2"
)

// Config contains the parameters for tensor detection
type Config struct {
	Skip                    bool           `yaml:"skip,omitempty"`
	ForceCpu                bool           `yaml:"forceCpu,omitempty"`
	Padding                 int            `yaml:"padding,omitempty"`
	ModelFile               string         `yaml:"modelFile,omitempty"`
	ConfigFile              string         `yaml:"configFile,omitempty"`
	DescFile                string         `yaml:"descFile,omitempty"`
	ScaleWidth              int            `yaml:"scaleWidth,omitempty"`
	MinConfidencePercentage int            `yaml:"minConfidencePercentage,omitempty"`
	MinMotionFrames         int            `yaml:"minMotionFrames,omitempty"`
	MinPercentage           float64        `yaml:"minPercentage,omitempty"`
	MaxPercentage           int            `yaml:"maxPercentage,omitempty"`
	MinOverlapPercentage    int            `yaml:"minOverlapPercentage,omitempty"`
	SameOverlapPercentage   int            `yaml:"sameOverlapPercentage,omitempty"`
	AllowedList             []string       `yaml:"allowedList,omitempty"`
	PriorityList            []PriorityItem `yaml:"priorityList,omitempty"`
	HighlightColor          string         `yaml:"highlightColor,omitempty"`
	HighlightThickness      int            `yaml:"highlightThickness,omitempty"`
}

// PriorityItem defines a detection description that takes priority
// over other descriptions when deduplicating overlapping detections.
// Items earlier in the priority list outrank later ones.
type PriorityItem struct {
	Description             string `yaml:"description"`
	MinConfidencePercentage int    `yaml:"minConfidencePercentage"`
}

// NewConfig creates a new Config
func NewConfig(configPath string) *Config {
	c := &Config{
		MinPercentage: -1,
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
