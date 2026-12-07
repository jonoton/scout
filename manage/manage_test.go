package manage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jonoton/go-pubsubmutex"
	"github.com/jonoton/go-watcher"
	"github.com/jonoton/scout/monitor"
)

func TestDoCheckStaleMonitorsSetupFailedRemovesMonitor(t *testing.T) {
	m := &Manage{
		mons: make(monitor.Map),
		manageConf: Config{
			Monitors: []mon{
				{
					Name:       "offline-cam",
					ConfigPath: "/nonexistent-config.yaml",
				},
			},
		},
		wtr:    watcher.New(100 * time.Millisecond),
		pubsub: *pubsubmutex.NewPubSub(),
		cancel: make(chan bool),
		done:   make(chan bool),
	}

	mon := monitor.NewMonitor("offline-cam", nil)
	mon.IsStale = true
	mon.StaleMaxRetry = 3
	mon.StaleRetry = 3
	m.mons[mon.Name] = mon

	// Simulate stale check when config file does not exist (setupMonitor returns nil)
	m.doCheckStaleMonitors()

	// Since setupMonitor returns nil (config doesn't exist), monitor is removed
	if len(m.mons) != 0 {
		t.Errorf("Expected 0 active monitors after removal, got %d", len(m.mons))
	}
}

func TestDoCheckStaleMonitorsDecrementsRetryCount(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test_cam.yaml")
	yamlContent := `
filename: "/nonexistent/test_video.mp4"
maxSourceFps: 10
maxOutputFps: 10
quality: 80
captureTimeoutMilliSeconds: 500
staleMaxRetry: 3
staleTimeout: 10
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	m := &Manage{
		mons: make(monitor.Map),
		manageConf: Config{
			Monitors: []mon{
				{
					Name:       "test-cam",
					ConfigPath: configPath,
				},
			},
		},
		wtr:    watcher.New(100 * time.Millisecond),
		pubsub: *pubsubmutex.NewPubSub(),
		cancel: make(chan bool),
		done:   make(chan bool),
	}

	mon := monitor.NewMonitor("test-cam", nil)
	mon.IsStale = true
	mon.StaleMaxRetry = 3
	mon.StaleRetry = 3
	m.mons[mon.Name] = mon

	m.doCheckStaleMonitors()

	newMon, ok := m.mons["test-cam"]
	if !ok {
		t.Fatalf("Expected test-cam to be restarted")
	}
	defer func() {
		newMon.Stop()
		newMon.Wait()
	}()

	if newMon.StaleRetry != 2 {
		t.Errorf("Expected StaleRetry to be decremented from 3 to 2, got %d", newMon.StaleRetry)
	}
}

func TestStaleRetryExhaustion(t *testing.T) {
	m := &Manage{
		mons:       make(monitor.Map),
		manageConf: Config{},
		wtr:        watcher.New(100 * time.Millisecond),
		pubsub:     *pubsubmutex.NewPubSub(),
		cancel:     make(chan bool),
		done:       make(chan bool),
	}

	mon := monitor.NewMonitor("dead-cam", nil)
	mon.IsStale = true
	mon.StaleMaxRetry = 3
	mon.StaleRetry = 0 // Exhausted!
	m.mons[mon.Name] = mon

	m.doCheckStaleMonitors()

	// Verify the exhausted monitor was stopped and removed, and not replaced
	if len(m.mons) != 0 {
		t.Errorf("Expected 0 active monitors when retry is exhausted, got %d", len(m.mons))
	}
}

func TestGetMonitorHasAudioConcurrentNoCrossTalk(t *testing.T) {
	m := &Manage{
		mons:       make(monitor.Map),
		manageConf: Config{},
		wtr:        watcher.New(100 * time.Millisecond),
		pubsub:     *pubsubmutex.NewPubSub(),
		cancel:     make(chan bool),
		done:       make(chan bool),
	}
	pubsubmutex.RegisterTopic[monitorHasAudioReq](&m.pubsub, topicGetMonitorHasAudio)

	// Run a minimal dispatcher matching Manage.run's handleMonitorHasAudio
	sub, err := pubsubmutex.Subscribe[monitorHasAudioReq](&m.pubsub, topicGetMonitorHasAudio, m.pubsub.GetUniqueSubscriberID(), 64)
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}
	defer sub.Unsubscribe()

	stop := make(chan struct{})
	go func() {
		defer close(m.done)
		for {
			select {
			case <-stop:
				return
			case msg, ok := <-sub.Ch:
				if !ok {
					return
				}
				// Simulate cam-audio=true, cam-silent=false with slight staggered response
				req := msg.Data
				hasAud := req.monitorName == "cam-audio"
				select {
				case req.respCh <- hasAud:
				default:
				}
			}
		}
	}()
	defer close(stop)

	const workers = 20
	errCh := make(chan string, workers*2)
	doneCh := make(chan struct{}, workers*2)
	for i := 0; i < workers; i++ {
		go func() {
			defer func() { doneCh <- struct{}{} }()
			for j := 0; j < 10; j++ {
				if !m.GetMonitorHasAudio("cam-audio", 1000) {
					errCh <- "cam-audio returned false (cross-talk)"
					return
				}
			}
		}()
		go func() {
			defer func() { doneCh <- struct{}{} }()
			for j := 0; j < 10; j++ {
				if m.GetMonitorHasAudio("cam-silent", 1000) {
					errCh <- "cam-silent returned true (cross-talk)"
					return
				}
			}
		}()
	}
	for i := 0; i < workers*2; i++ {
		<-doneCh
	}
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}
}
