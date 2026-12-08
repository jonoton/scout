package http

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	gorillaWebsocket "github.com/gorilla/websocket"
	pubsubmutex "github.com/jonoton/go-pubsubmutex"
	"github.com/jonoton/go-videosource"
)

func newTestHttpServer(conf *Config) *Http {
	h := &Http{
		httpConfig:          conf,
		fiber:               newFiberApp(),
		loginLogger:         &log.Logger{},
		accessLogger:        &log.Logger{},
		linkClients:         make([]*linkClient, 0),
		linkRetry:           2,
		loginNeeded:         false,
		loginSigningKey:     "test-key",
		twoFactorCheck:      make(map[string]twoFactorAttempt),
		twoFactorTimeoutSec: 60,
		secTick:             time.NewTicker(time.Second),
		done:                make(chan bool),
	}
	h.setup()
	return h
}

func startTestFiberListener(t *testing.T, app *fiber.App) (addr string, shutdown func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- app.Listener(ln)
	}()
	return ln.Addr().String(), func() {
		_ = app.Shutdown()
		<-errCh
	}
}

func TestGetHttpDirectory(t *testing.T) {
	dir := getHttpDirectory()
	if dir == "" {
		t.Fatalf("Expected non-empty http directory")
	}

	templatePath := filepath.Join(dir, "templates", "index.html")
	if _, err := os.Stat(templatePath); err != nil {
		t.Errorf("Expected template file to exist at %s: %v", templatePath, err)
	}

	publicPath := filepath.Join(dir, "public", "css", "scout.css")
	if _, err := os.Stat(publicPath); err != nil {
		t.Errorf("Expected scout.css to exist at %s: %v", publicPath, err)
	}
}

func TestIndexTemplateParse(t *testing.T) {
	dir := getHttpDirectory()
	templatePath := filepath.Join(dir, "templates", "index.html")

	tmpl, err := template.ParseFiles(templatePath)
	if err != nil {
		t.Fatalf("Failed to parse index.html template: %v", err)
	}

	if tmpl == nil {
		t.Fatalf("Parsed template is nil")
	}
}

func TestRequiredLocalAssetsExist(t *testing.T) {
	dir := getHttpDirectory()
	requiredFiles := []string{
		"public/css/bootstrap.min.css",
		"public/css/scout.css",
		"public/js/jquery-3.5.1.min.js",
		"public/js/bootstrap.bundle.min.js",
		"public/js/bootstrap.min.js",
		"public/js/pako.min.js",
		"public/js/crypto-js.min.js",
		"public/js/js.cookie.min.js",
		"public/js/index.js",
		"public/js/login.js",
		"public/images/hawk-wing.png",
		"templates/index.html",
	}

	for _, relPath := range requiredFiles {
		fullPath := filepath.Join(dir, relPath)
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("Required offline local asset missing: %s (%v)", fullPath, err)
		}
	}
}

func TestFiberImmutableConfig(t *testing.T) {
	app := newFiberApp()
	if !app.Config().Immutable {
		t.Fatalf("Expected Fiber Immutable config to be true")
	}
}

func TestAuthStatusEndpoints(t *testing.T) {
	// 1. Without users (loginNeeded = false)
	hNoAuth := newTestHttpServer(&Config{})
	defer func() {
		close(hNoAuth.done)
		hNoAuth.secTick.Stop()
	}()

	reqAuthStatus, _ := http.NewRequest("GET", "http://localhost/auth/status", nil)
	resp, err := hNoAuth.fiber.Test(reqAuthStatus)
	if err != nil {
		t.Fatalf("Failed /auth/status test request: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	var result map[string]bool
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("Failed to parse JSON response: %v", err)
	}
	if result["required"] != false {
		t.Errorf("Expected required=false, got %v", result["required"])
	}

	// Test GET /login endpoint
	reqLogin, _ := http.NewRequest("GET", "http://localhost/login", nil)
	respLogin, err := hNoAuth.fiber.Test(reqLogin)
	if err != nil {
		t.Fatalf("Failed GET /login test request: %v", err)
	}
	if respLogin.StatusCode != fiber.StatusOK {
		t.Errorf("Expected status 200, got %d", respLogin.StatusCode)
	}

	// 2. With users (loginNeeded = true)
	hWithAuth := newTestHttpServer(&Config{
		Users: []UserAuth{
			{User: "testuser", Password: "testpassword"},
		},
	})
	defer func() {
		close(hWithAuth.done)
		hWithAuth.secTick.Stop()
	}()

	respWithAuth, err := hWithAuth.fiber.Test(reqAuthStatus)
	if err != nil {
		t.Fatalf("Failed /auth/status with auth test request: %v", err)
	}
	if respWithAuth.StatusCode != fiber.StatusOK {
		t.Errorf("Expected status 200, got %d", respWithAuth.StatusCode)
	}

	bodyWithAuth, _ := io.ReadAll(respWithAuth.Body)
	var resultWithAuth map[string]bool
	if err := json.Unmarshal(bodyWithAuth, &resultWithAuth); err != nil {
		t.Fatalf("Failed to parse JSON response: %v", err)
	}
	if resultWithAuth["required"] != true {
		t.Errorf("Expected required=true, got %v", resultWithAuth["required"])
	}
}

func TestLiveMonitorConcurrentWebsocketSubscriptions(t *testing.T) {
	type liveSpec struct {
		name            string
		query           string
		expectedWidth   int
		expectedQuality int
	}

	specs := []liveSpec{
		{name: "cam5", query: "width=640&quality=55", expectedWidth: 640, expectedQuality: 55},
		{name: "cam7", query: "width=1280&quality=80", expectedWidth: 1280, expectedQuality: 80},
		{name: "cam1", query: "width=320&quality=40", expectedWidth: 320, expectedQuality: 40},
		{name: "cam2", query: "width=480&quality=45", expectedWidth: 480, expectedQuality: 45},
		{name: "cam3", query: "width=800&quality=60", expectedWidth: 800, expectedQuality: 60},
		{name: "cam4", query: "width=1024&quality=70", expectedWidth: 1024, expectedQuality: 70},
		{name: "cam6", query: "width=1920&quality=90", expectedWidth: 1920, expectedQuality: 90},
		{name: "cam8", query: "", expectedWidth: 640, expectedQuality: 50},
		{name: "front_door", query: "width=720&quality=65", expectedWidth: 720, expectedQuality: 65},
		{name: "back_yard", query: "width=960&quality=75", expectedWidth: 960, expectedQuality: 75},
	}

	monitorNames := make([]string, len(specs))
	for i, s := range specs {
		monitorNames[i] = s.name
	}

	type subKey struct {
		name    string
		width   int
		quality int
	}

	var mu sync.Mutex
	counts := make(map[subKey]int)
	var mutatedErr string

	h := newTestHttpServer(&Config{LimitPerSecond: 10000})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()
	h.getMonitorNamesFn = func(timeoutMs int) []string {
		return monitorNames
	}
	h.subscribeLiveFn = func(monitorName string, width int, jpegQuality int) *pubsubmutex.Subscriber[*videosource.ProcessedImage] {
		before := strings.Clone(monitorName)
		time.Sleep(3 * time.Millisecond)
		mu.Lock()
		if monitorName != before {
			mutatedErr = fmt.Sprintf("monitorName mutated during handler execution: %q -> %q", before, monitorName)
		}
		counts[subKey{name: monitorName, width: width, quality: jpegQuality}]++
		mu.Unlock()
		return nil
	}

	addr, shutdown := startTestFiberListener(t, h.fiber)
	defer shutdown()

	// Drive concurrent HTTP traffic alongside WebSocket upgrades to churn fasthttp RequestCtx pool.
	stopChurn := make(chan struct{})
	var churnWg sync.WaitGroup
	churnWg.Add(1)
	go func() {
		defer churnWg.Done()
		client := &http.Client{Timeout: time.Second}
		for {
			select {
			case <-stopChurn:
				return
			default:
				resp, err := client.Get("http://" + addr + "/heartbeat")
				if err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			}
		}
	}()

	const rounds = 5
	for r := 0; r < rounds; r++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, len(specs))

		for _, sp := range specs {
			wg.Add(1)
			go func(spec liveSpec) {
				defer wg.Done()
				<-start
				wsURL := "ws://" + addr + "/live/" + spec.name
				if spec.query != "" {
					wsURL += "?" + spec.query
				}
				conn, _, err := gorillaWebsocket.DefaultDialer.Dial(wsURL, nil)
				if err != nil {
					errCh <- fmt.Errorf("dial %s: %w", wsURL, err)
					return
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, _, _ = conn.ReadMessage()
			}(sp)
		}

		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent websocket open failed: %v", err)
		}
	}

	close(stopChurn)
	churnWg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if mutatedErr != "" {
		t.Fatal(mutatedErr)
	}

	total := 0
	for _, c := range counts {
		total += c
	}
	expectedTotal := rounds * len(specs)
	if total != expectedTotal {
		t.Fatalf("expected %d total subscriptions, got %d (%v)", expectedTotal, total, counts)
	}
	for _, sp := range specs {
		key := subKey{name: sp.name, width: sp.expectedWidth, quality: sp.expectedQuality}
		if counts[key] != rounds {
			t.Errorf("expected %d subscriptions for %+v, got %d (all counts: %v)", rounds, key, counts[key], counts)
		}
	}
}

func TestLiveMonitorDirectConnParamsWithoutImmutable(t *testing.T) {
	type subKey struct {
		name    string
		width   int
		quality int
	}

	var mu sync.Mutex
	counts := make(map[subKey]int)

	// Intentionally use Fiber's default Immutable: false and skip c.Locals middleware
	// to verify livemonitor.go safely reads params/queries directly from *websocket.Conn.
	app := fiber.New()
	h := &Http{
		fiber: app,
		subscribeLiveFn: func(monitorName string, width int, jpegQuality int) *pubsubmutex.Subscriber[*videosource.ProcessedImage] {
			time.Sleep(3 * time.Millisecond)
			mu.Lock()
			counts[subKey{name: monitorName, width: width, quality: jpegQuality}]++
			mu.Unlock()
			return nil
		},
	}
	app.Get("/live/:name", h.liveMonitor())

	addr, shutdown := startTestFiberListener(t, app)
	defer shutdown()

	cases := []struct {
		path            string
		expectedName    string
		expectedWidth   int
		expectedQuality int
	}{
		{path: "/live/cam5?width=640&quality=55", expectedName: "cam5", expectedWidth: 640, expectedQuality: 55},
		{path: "/live/cam7?width=1280&quality=80", expectedName: "cam7", expectedWidth: 1280, expectedQuality: 80},
		{path: "/live/cam9", expectedName: "cam9", expectedWidth: 640, expectedQuality: 50},
		{path: "/live/cam10?width=9999&quality=150", expectedName: "cam10", expectedWidth: 640, expectedQuality: 50},
	}

	const rounds = 4
	for r := 0; r < rounds; r++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, len(cases))

		for _, tc := range cases {
			wg.Add(1)
			go func(path string) {
				defer wg.Done()
				<-start
				conn, _, err := gorillaWebsocket.DefaultDialer.Dial("ws://"+addr+path, nil)
				if err != nil {
					errCh <- fmt.Errorf("dial %s: %w", path, err)
					return
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, _, _ = conn.ReadMessage()
			}(tc.path)
		}

		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent websocket open failed: %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	for _, tc := range cases {
		key := subKey{name: tc.expectedName, width: tc.expectedWidth, quality: tc.expectedQuality}
		if counts[key] != rounds {
			t.Errorf("expected %d subscriptions for %+v, got %d (all counts: %v)", rounds, key, counts[key], counts)
		}
	}
}

func TestLiveMonitorConcurrentLinkForwarding(t *testing.T) {
	upgrader := gorillaWebsocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(gorillaWebsocket.TextMessage, []byte(r.URL.RequestURI()))
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, _ = conn.ReadMessage()
	}))
	defer backend.Close()

	h := newTestHttpServer(&Config{LimitPerSecond: 10000})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()

	lc := newLinkClient("remote", backend.URL, "", "")
	lc.monitorNames = []string{"remote-cam5", "remote-cam7", "remote-cam8", "remote-cam9"}
	h.linkClients = []*linkClient{lc}

	addr, shutdown := startTestFiberListener(t, h.fiber)
	defer shutdown()

	cases := []struct {
		clientPath          string
		expectedBackendPath string
	}{
		{clientPath: "/live/remote-cam5?width=640&quality=55", expectedBackendPath: "/live/cam5?width=640&quality=55"},
		{clientPath: "/live/remote-cam7?width=1280&quality=80", expectedBackendPath: "/live/cam7?width=1280&quality=80"},
		{clientPath: "/live/remote-cam8?width=800&quality=60", expectedBackendPath: "/live/cam8?width=800&quality=60"},
		{clientPath: "/live/remote-cam9?width=1920&quality=90", expectedBackendPath: "/live/cam9?width=1920&quality=90"},
	}

	const rounds = 4
	for r := 0; r < rounds; r++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, len(cases))

		for _, tc := range cases {
			wg.Add(1)
			go func(clientPath, expectedBackendPath string) {
				defer wg.Done()
				<-start
				conn, _, err := gorillaWebsocket.DefaultDialer.Dial("ws://"+addr+clientPath, nil)
				if err != nil {
					errCh <- fmt.Errorf("dial %s: %w", clientPath, err)
					return
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, msg, err := conn.ReadMessage()
				if err != nil {
					errCh <- fmt.Errorf("read %s: %w", clientPath, err)
					return
				}
				if got := string(msg); got != expectedBackendPath {
					errCh <- fmt.Errorf("client %s received backend stream %q, want %q", clientPath, got, expectedBackendPath)
				}
			}(tc.clientPath, tc.expectedBackendPath)
		}

		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
	}
}

func TestIndexHandlerConcurrentRequests(t *testing.T) {
	h := newTestHttpServer(&Config{LimitPerSecond: 10000})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()

	addr, shutdown := startTestFiberListener(t, h.fiber)
	defer shutdown()

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			client := &http.Client{Timeout: 2 * time.Second}
			resp, err := client.Get("http://" + addr + "/")
			if err != nil {
				errCh <- err
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				errCh <- err
				return
			}
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("unexpected status %d", resp.StatusCode)
				return
			}
			if !strings.Contains(string(body), "<title>Scout</title>") {
				errCh <- fmt.Errorf("unexpected index response body")
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestInfoNameHandlerHasAudio(t *testing.T) {
	h := newTestHttpServer(&Config{LimitPerSecond: 10000})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()
	h.getMonitorFrameStatsFn = func(monitorName string, timeoutMs int) *videosource.FrameStatsCombo {
		return &videosource.FrameStatsCombo{
			In:  videosource.FrameStats{AcceptedPerSecond: 15},
			Out: videosource.FrameStats{AcceptedPerSecond: 5},
		}
	}
	h.getMonitorHasAudioFn = func(monitorName string, timeoutMs int) bool {
		return monitorName == "cam-with-audio"
	}

	check := func(name string, wantAudio bool) {
		t.Helper()
		req, _ := http.NewRequest("GET", "http://localhost/info/"+name, nil)
		resp, err := h.fiber.Test(req)
		if err != nil {
			t.Fatalf("GET /info/%s failed: %v", name, err)
		}
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("GET /info/%s status = %d, want 200", name, resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		var info monInfoResp
		if err := json.Unmarshal(body, &info); err != nil {
			t.Fatalf("unmarshal /info/%s: %v", name, err)
		}
		if info.Name != name || info.ReaderInFps != 15 || info.ReaderOutFps != 5 || info.HasAudio != wantAudio {
			t.Errorf("GET /info/%s got %+v, want HasAudio=%v", name, info, wantAudio)
		}
	}

	check("cam-with-audio", true)
	check("cam-no-audio", false)
}

func TestLiveMonitorAudioWebsocketFraming(t *testing.T) {
	ps := pubsubmutex.NewPubSub()
	defer ps.Close()
	pubsubmutex.RegisterTopic[videosource.AudioChunk](ps, "cam1-audio")

	h := newTestHttpServer(&Config{LimitPerSecond: 10000})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()
	h.getMonitorNamesFn = func(timeoutMs int) []string {
		return []string{"cam1"}
	}
	subReady := make(chan struct{}, 1)
	h.subscribeLiveAudioFn = func(monitorName string) *pubsubmutex.Subscriber[videosource.AudioChunk] {
		if monitorName != "cam1" {
			return nil
		}
		sub, err := pubsubmutex.Subscribe[videosource.AudioChunk](ps, "cam1-audio", ps.GetUniqueSubscriberID(), 16)
		if err != nil {
			return nil
		}
		select {
		case subReady <- struct{}{}:
		default:
		}
		return sub
	}

	addr, shutdown := startTestFiberListener(t, h.fiber)
	defer shutdown()

	conn, _, err := gorillaWebsocket.DefaultDialer.Dial("ws://"+addr+"/live/cam1/audio", nil)
	if err != nil {
		t.Fatalf("dial /live/cam1/audio failed: %v", err)
	}
	defer conn.Close()

	select {
	case <-subReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for audio subscription")
	}

	pcm := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	wantPTS := 123456 * time.Microsecond
	pubsubmutex.Publish(ps, pubsubmutex.Message[videosource.AudioChunk]{
		Topic: "cam1-audio",
		Data: videosource.AudioChunk{
			Data:       pcm,
			SampleRate: 16000,
			Channels:   1,
			PTS:        wantPTS,
		},
	})

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, frame, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read audio frame failed: %v", err)
	}
	if msgType != gorillaWebsocket.BinaryMessage {
		t.Fatalf("expected binary websocket message, got type %d", msgType)
	}
	if len(frame) != audioFrameHeaderSize+len(pcm) {
		t.Fatalf("frame length = %d, want %d", len(frame), audioFrameHeaderSize+len(pcm))
	}
	if string(frame[0:4]) != "SCAF" {
		t.Fatalf("magic = %q, want SCAF", string(frame[0:4]))
	}
	if gotRate := binary.LittleEndian.Uint32(frame[4:8]); gotRate != 16000 {
		t.Errorf("sampleRate = %d, want 16000", gotRate)
	}
	if gotCh := binary.LittleEndian.Uint16(frame[8:10]); gotCh != 1 {
		t.Errorf("channels = %d, want 1", gotCh)
	}
	if gotBits := binary.LittleEndian.Uint16(frame[10:12]); gotBits != 16 {
		t.Errorf("bitsPerSample = %d, want 16", gotBits)
	}
	if gotPTS := int64(binary.LittleEndian.Uint64(frame[12:20])); gotPTS != wantPTS.Microseconds() {
		t.Errorf("ptsUs = %d, want %d", gotPTS, wantPTS.Microseconds())
	}
	if !bytes.Equal(frame[audioFrameHeaderSize:], pcm) {
		t.Errorf("pcm payload mismatch: got %x, want %x", frame[audioFrameHeaderSize:], pcm)
	}
}

func TestLiveMonitorAudioLinkForwarding(t *testing.T) {
	upgrader := gorillaWebsocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(gorillaWebsocket.TextMessage, []byte(r.URL.RequestURI()))
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, _ = conn.ReadMessage()
	}))
	defer backend.Close()

	h := newTestHttpServer(&Config{LimitPerSecond: 10000})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()

	lc := newLinkClient("remote", backend.URL, "", "")
	lc.monitorNames = []string{"remote-cam5", "remote-audio"}
	h.linkClients = []*linkClient{lc}

	addr, shutdown := startTestFiberListener(t, h.fiber)
	defer shutdown()

	cases := []struct {
		clientPath          string
		expectedBackendPath string
	}{
		{clientPath: "/live/remote-cam5/audio", expectedBackendPath: "/live/cam5/audio"},
		{clientPath: "/live/remote-audio", expectedBackendPath: "/live/audio"},
		{clientPath: "/live/remote-audio/audio", expectedBackendPath: "/live/audio/audio"},
	}

	for _, tc := range cases {
		conn, _, err := gorillaWebsocket.DefaultDialer.Dial("ws://"+addr+tc.clientPath, nil)
		if err != nil {
			t.Fatalf("dial %s: %v", tc.clientPath, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, msg, err := conn.ReadMessage()
		conn.Close()
		if err != nil {
			t.Fatalf("read %s: %v", tc.clientPath, err)
		}
		if got := string(msg); got != tc.expectedBackendPath {
			t.Errorf("client %s forwarded to %q, want %q", tc.clientPath, got, tc.expectedBackendPath)
		}
	}
}

func TestInfoNameDetectionStats(t *testing.T) {
	h := newTestHttpServer(&Config{})
	defer func() {
		close(h.done)
		h.secTick.Stop()
	}()

	h.getMonitorFrameStatsFn = func(monitorName string, timeoutMs int) *videosource.FrameStatsCombo {
		return &videosource.FrameStatsCombo{
			In:  videosource.FrameStats{AcceptedPerSecond: 30},
			Out: videosource.FrameStats{AcceptedPerSecond: 30},
		}
	}
	h.getMonitorHasAudioFn = func(monitorName string, timeoutMs int) bool {
		return true
	}
	h.getMonitorDetectionStatsFn = func(monitorName string, timeoutMs int) *videosource.FrameStats {
		return &videosource.FrameStats{
			AcceptedPerSecond: 5,
			DroppedPerSecond:  2,
		}
	}

	req, _ := http.NewRequest("GET", "http://localhost/info/cam1", nil)
	resp, err := h.fiber.Test(req)
	if err != nil {
		t.Fatalf("GET /info/cam1 failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	var got monInfoResp
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("json unmarshal failed: %v\n%s", err, string(body))
	}
	if got.ReaderInFps != 30 || got.ReaderOutFps != 30 || !got.HasAudio || got.DetectionFps != 5 || got.DetectionDrops != 2 {
		t.Fatalf("unexpected /info/cam1 payload: %+v", got)
	}

	// Verify omitempty when detection stats are nil/zero (distinct path to bypass response cache)
	h.getMonitorDetectionStatsFn = func(monitorName string, timeoutMs int) *videosource.FrameStats {
		return nil
	}
	req2, _ := http.NewRequest("GET", "http://localhost/info/cam2", nil)
	resp2, err := h.fiber.Test(req2)
	if err != nil {
		t.Fatalf("second GET /info/cam1 failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	if strings.Contains(string(body2), "DetectionFps") || strings.Contains(string(body2), "DetectionDrops") {
		t.Fatalf("expected DetectionFps/DetectionDrops omitted when zero/nil, got %s", string(body2))
	}
}

