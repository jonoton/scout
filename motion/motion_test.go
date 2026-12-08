package motion

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jonoton/go-videosource"
	"gocv.io/x/gocv"
)

func TestMergeRectangles(t *testing.T) {
	tests := []struct {
		name              string
		rects             []image.Rectangle
		minOverlapPercent int
		mergeDistance     int
		expected          []image.Rectangle
	}{
		{
			name: "no merge when overlap is 0 and distance is 0",
			rects: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(5, 5, 15, 15),
			},
			minOverlapPercent: 0,
			mergeDistance:     0,
			expected: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(5, 5, 15, 15),
			},
		},
		{
			name: "merge overlapping rectangles",
			rects: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(5, 5, 15, 15),
			},
			minOverlapPercent: 10,
			mergeDistance:     0,
			expected: []image.Rectangle{
				image.Rect(0, 0, 15, 15),
			},
		},
		{
			name: "no merge when overlap is below threshold and distance is 0",
			rects: []image.Rectangle{
				image.Rect(0, 0, 10, 10), // Area 100
				image.Rect(9, 9, 19, 19), // Area 100, Overlap Area 1 (1%)
			},
			minOverlapPercent: 10,
			mergeDistance:     0,
			expected: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(9, 9, 19, 19),
			},
		},
		{
			name: "chained merges",
			rects: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(8, 0, 18, 10),  // overlaps with first
				image.Rect(16, 0, 26, 10), // overlaps with second
			},
			minOverlapPercent: 10,
			mergeDistance:     0,
			expected: []image.Rectangle{
				image.Rect(0, 0, 26, 10),
			},
		},
		{
			name: "merge nearby rectangles (within distance)",
			rects: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(15, 0, 25, 10), // Gap of 5 pixels
			},
			minOverlapPercent: 0,
			mergeDistance:     5,
			expected: []image.Rectangle{
				image.Rect(0, 0, 25, 10),
			},
		},
		{
			name: "no merge nearby rectangles (outside distance)",
			rects: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(16, 0, 26, 10), // Gap of 6 pixels
			},
			minOverlapPercent: 0,
			mergeDistance:     5,
			expected: []image.Rectangle{
				image.Rect(0, 0, 10, 10),
				image.Rect(16, 0, 26, 10),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual := mergeRectangles(tt.rects, tt.minOverlapPercent, tt.mergeDistance)
			if len(actual) != len(tt.expected) {
				t.Errorf("expected %d rects, got %d", len(tt.expected), len(actual))
				return
			}
			for i, r := range actual {
				if r != tt.expected[i] {
					t.Errorf("rect %d: expected %v, got %v", i, tt.expected[i], r)
				}
			}
		})
	}
}

func TestSetConfigDefaults(t *testing.T) {
	m := NewMotion("test")
	if m.minimumPercentage != 1 {
		t.Errorf("expected default minimumPercentage to be 1, got %v", m.minimumPercentage)
	}
	if m.thresholdPercent != 55 {
		t.Errorf("expected default thresholdPercent to be 55, got %d", m.thresholdPercent)
	}
	if m.noiseReduction != 5 || m.noiseReduction%2 == 0 {
		t.Errorf("expected default noiseReduction to be 5 (odd), got %d", m.noiseReduction)
	}
	if m.mergeOverlapPercent != 20 {
		t.Errorf("expected default mergeOverlapPercent to be 20, got %d", m.mergeOverlapPercent)
	}
	if m.mergeDistance != 10 {
		t.Errorf("expected default mergeDistance to be 10, got %d", m.mergeDistance)
	}

	detectShadows := false
	config := &Config{
		MinimumPercentage:   0.5,
		NoiseReduction:      6, // even, should become 7
		DetectShadows:       &detectShadows,
		MinMotionFrames:     3,
		GridSize:            32,
		MergeOverlapPercent: -1, // unset/default
		MergeDistance:       -1, // unset/default
		BackgroundHistory:   200,
		BackgroundThreshold: 10,
		ClosingSize:         5,
	}

	m.SetConfig(config)

	if m.minimumPercentage != 0.5 {
		t.Errorf("expected minimumPercentage to be 0.5, got %v", m.minimumPercentage)
	}
	if m.noiseReduction != 7 {
		t.Errorf("expected noise reduction to be corrected to 7, got %d", m.noiseReduction)
	}
	if m.detectShadows != false {
		t.Errorf("expected detectShadows to be false, got %t", m.detectShadows)
	}
	if m.minMotionFrames != 3 {
		t.Errorf("expected minMotionFrames to be 3, got %d", m.minMotionFrames)
	}
	if m.gridSize != 32 {
		t.Errorf("expected gridSize to be 32, got %d", m.gridSize)
	}
	if m.mergeOverlapPercent != 20 {
		t.Errorf("expected mergeOverlapPercent to remain 20, got %d", m.mergeOverlapPercent)
	}
	if m.mergeDistance != 10 {
		t.Errorf("expected mergeDistance to remain 10, got %d", m.mergeDistance)
	}
	if m.backgroundHistory != 200 {
		t.Errorf("expected backgroundHistory to be 200, got %d", m.backgroundHistory)
	}
	if m.backgroundThreshold != 10 {
		t.Errorf("expected backgroundThreshold to be 10, got %d", m.backgroundThreshold)
	}
	if m.closingSize != 5 {
		t.Errorf("expected closingSize to be 5, got %d", m.closingSize)
	}

	// Now override to 15
	configOverride := &Config{
		MinimumPercentage: -1,
		MergeDistance:     15,
	}
	m.SetConfig(configOverride)
	if m.minimumPercentage != 0.5 {
		t.Errorf("expected minimumPercentage to remain 0.5, got %v", m.minimumPercentage)
	}
	if m.mergeDistance != 15 {
		t.Errorf("expected mergeDistance to be overridden to 15, got %d", m.mergeDistance)
	}

	// Now explicitly set to 0 (disabled)
	config2 := &Config{
		MinimumPercentage:   0,
		MergeOverlapPercent: 0,
		MergeDistance:       0,
	}
	m.SetConfig(config2)
	if m.minimumPercentage != 0 {
		t.Errorf("expected minimumPercentage to be overridden to 0, got %v", m.minimumPercentage)
	}
	if m.mergeOverlapPercent != 0 {
		t.Errorf("expected mergeOverlapPercent to be overridden to 0, got %d", m.mergeOverlapPercent)
	}
	if m.mergeDistance != 0 {
		t.Errorf("expected mergeDistance to be overridden to 0, got %d", m.mergeDistance)
	}
}

func TestNewConfigFractionalMinPercentage(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "motion.yaml")
	if err := os.WriteFile(cfgPath, []byte("minPercentage: 0.5\nmaxPercentage: 25\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfig(cfgPath)
	if cfg == nil {
		t.Fatal("expected non-nil motion config")
	}
	if cfg.MinimumPercentage != 0.5 {
		t.Fatalf("expected MinimumPercentage 0.5, got %v", cfg.MinimumPercentage)
	}
	m := NewMotion("frac-test")
	m.SetConfig(cfg)
	if m.minimumPercentage != 0.5 || m.maximumPercentage != 25 {
		t.Fatalf("expected min=0.5 max=25, got min=%v max=%d", m.minimumPercentage, m.maximumPercentage)
	}
}

// TestMotionAreaFilterAllowsTallStandingPerson verifies that maxPercentage filters by area
// rather than linearly clamping height/width (e.g. a person 45% tall x 10% wide = 4.5% area
// must pass with minPercentage=1 and maxPercentage=25).
func TestMotionAreaFilterAllowsTallStandingPerson(t *testing.T) {
	m := NewMotion("tall-person-test")
	m.SetConfig(&Config{
		ScaleWidth:          320,
		MinimumPercentage:   1,
		MaximumPercentage:   25,
		ThresholdPercent:    40, // also verifies shadow clamping doesn't suppress real foreground
		NoiseReduction:      5,
		MergeOverlapPercent: -1,
		MergeDistance:       -1,
	})

	in := make(chan videosource.Image, 1)
	out := m.Run(in)
	defer func() {
		close(in)
		m.Close()
	}()

	// Prime MOG2 background with a uniform gray 320x180 frame
	for i := 0; i < 5; i++ {
		mat := gocv.NewMatWithSizeFromScalar(gocv.NewScalar(128, 128, 128, 0), 180, 320, gocv.MatTypeCV8UC3)
		in <- *videosource.NewImage(mat)
		res := <-out
		res.Cleanup()
	}

	// Draw a tall narrow person-shaped rectangle: 32px wide (10%) x 90px tall (50% of height) = 2880 px² = 5% of frame area.
	// Previously rejected by maximumHeight = 180 * 25 / 100 = 45px!
	mat := gocv.NewMatWithSizeFromScalar(gocv.NewScalar(128, 128, 128, 0), 180, 320, gocv.MatTypeCV8UC3)
	gocv.Rectangle(&mat, image.Rect(140, 40, 172, 130), color.RGBA{R: 255, G: 0, B: 0, A: 255}, -1)
	in <- *videosource.NewImage(mat)
	res := <-out
	defer res.Cleanup()

	if !res.HasMotion() {
		t.Fatal("expected tall narrow moving person (50% height, 5% area) to be detected with maxPercentage=25")
	}
}

// TestMotionDetectShadowsIgnoresMildShadow verifies that detectShadows=true ignores MOG2 shadow pixels (127)
// even when thresholdPercent is set below 50 (e.g., 40).
func TestMotionDetectShadowsIgnoresMildShadow(t *testing.T) {
	detectShadows := true
	m := NewMotion("shadow-test")
	m.SetConfig(&Config{
		ScaleWidth:          320,
		MinimumPercentage:   1,
		MaximumPercentage:   75,
		ThresholdPercent:    40,
		NoiseReduction:      5,
		DetectShadows:       &detectShadows,
		MergeOverlapPercent: -1,
		MergeDistance:       -1,
	})

	in := make(chan videosource.Image, 1)
	out := m.Run(in)
	defer func() {
		close(in)
		m.Close()
	}()

	// Build stable bright-gray background (200, 200, 200)
	for i := 0; i < 15; i++ {
		mat := gocv.NewMatWithSizeFromScalar(gocv.NewScalar(200, 200, 200, 0), 180, 320, gocv.MatTypeCV8UC3)
		in <- *videosource.NewImage(mat)
		res := <-out
		res.Cleanup()
	}

	// Cast a uniform darkening shadow patch (same chromaticity, 0.7x luminance = 140,140,140)
	// MOG2 classifies this as shadow (pixel value 127), which must NOT pass when detectShadows=true.
	mat := gocv.NewMatWithSizeFromScalar(gocv.NewScalar(200, 200, 200, 0), 180, 320, gocv.MatTypeCV8UC3)
	gocv.Rectangle(&mat, image.Rect(80, 40, 200, 140), color.RGBA{R: 140, G: 140, B: 140, A: 255}, -1)
	in <- *videosource.NewImage(mat)
	res := <-out
	defer res.Cleanup()

	if res.HasMotion() {
		t.Fatalf("expected detectShadows=true to ignore shadow patch even with thresholdPercent=40, got %d motions", len(res.Motions))
	}
}

func TestMotionCloseNotStarted(t *testing.T) {
	m := NewMotion("test-unstarted")

	done := make(chan bool)
	go func() {
		m.Close()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Motion.Close() timed out when not started")
	}
}

func TestMotionCloseMultipleTimes(t *testing.T) {
	m := NewMotion("test-multi-close")

	done := make(chan bool)
	go func() {
		m.Close()
		m.Close()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Motion.Close() timed out on multiple calls")
	}
}
