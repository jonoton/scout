package tensor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTensorDefaultsAndFractionalMinPercentage(t *testing.T) {
	ten := NewTensor("test-defaults")
	if ten.minPercentage != 1 {
		t.Errorf("expected default minPercentage 1, got %v", ten.minPercentage)
	}
	if ten.minOverlapPercentage != 60 {
		t.Errorf("expected default minOverlapPercentage 60, got %d", ten.minOverlapPercentage)
	}

	cfgPath := filepath.Join(t.TempDir(), "tensor.yaml")
	if err := os.WriteFile(cfgPath, []byte("minPercentage: 0.5\nminOverlapPercentage: 55\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfig(cfgPath)
	if cfg == nil {
		t.Fatal("expected non-nil tensor config")
	}
	ten.SetConfig(cfg)
	if ten.minPercentage != 0.5 {
		t.Errorf("expected minPercentage 0.5, got %v", ten.minPercentage)
	}
	if ten.minOverlapPercentage != 55 {
		t.Errorf("expected minOverlapPercentage 55, got %d", ten.minOverlapPercentage)
	}
}

func TestTensorCloseNotStarted(t *testing.T) {
	tensor := NewTensor("test-unstarted")

	done := make(chan bool)
	go func() {
		tensor.Close()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Tensor.Close() timed out when not started")
	}
}

func TestTensorCloseMultipleTimes(t *testing.T) {
	tensor := NewTensor("test-multi-close")

	done := make(chan bool)
	go func() {
		tensor.Close()
		tensor.Close()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Tensor.Close() timed out on multiple calls")
	}
}
