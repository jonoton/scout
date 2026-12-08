// manage package

package manage

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	pubsubmutex "github.com/jonoton/go-pubsubmutex"
	"github.com/jonoton/scout/face"
	"github.com/jonoton/scout/motion"
	"github.com/jonoton/scout/tensor"

	"github.com/jonoton/go-watcher"
	log "github.com/sirupsen/logrus"

	"github.com/jonoton/go-notify"
	"github.com/jonoton/go-runtime"
	"github.com/jonoton/go-videosource"
	"github.com/jonoton/scout/monitor"
)

const topicAddMon = "topic-add-mon"
const topicRemoveMon = "topic-remove-mon"
const topicGetMonitorSubscribe = "topic-manage-get-monitor-subscribe"
const topicGetMonitorSubscribeAudio = "topic-manage-get-monitor-subscribe-audio"
const topicGetMonitorNames = "topic-get-monitor-names"
const topicCurrentMonitorNames = "topic-current-monitor-names"
const topicGetMonitorFrameStats = "topic-get-monitor-frame-stats"
const topicCurrentMonitorFrameStats = "topic-current-monitor-frame-stats"
const topicGetMonitorHasAudio = "topic-get-monitor-has-audio"
const topicGetMonitorDetectionStats = "topic-get-monitor-detection-stats"
const topicGetMonitorAlertTimes = "topic-get-monitor-alert-times"
const topicCurrentMonitorAlertTimes = "topic-current-monitor-alert-times"

type monitorHasAudioReq struct {
	monitorName string
	respCh      chan bool
}

type monitorDetectionStatsReq struct {
	monitorName string
	respCh      chan *videosource.FrameStats
}

type subscribeAudioReq struct {
	monitorName string
	bufferSize  int
	respCh      chan *pubsubmutex.Subscriber[videosource.AudioChunk]
}

// Manage contains all the monitors and manages them
type Manage struct {
	configDir        string
	mons             monitor.Map
	manageConf       Config
	notifySenderConf *notify.SenderConfig
	Notifier         *notify.Notify
	wtr              *watcher.Watcher
	pubsub           pubsubmutex.PubSub
	cancel           chan bool
	cancelOnce       sync.Once
	done             chan bool
}

func getConfigDirectory() string {
	d := runtime.GetRuntimeDirectory(".config")
	if d == "" {
		if _, err := os.Stat(".config"); err == nil {
			d = ".config/"
		} else if _, err := os.Stat("../.config"); err == nil {
			d = "../.config/"
		}
	}
	if d != "" && !strings.HasSuffix(d, "/") {
		d += "/"
	}
	return d
}

// NewManage creates a new Manage
func NewManage() *Manage {
	configDir := getConfigDirectory()
	cfgPath := configDir + ConfigFilename
	conf := NewConfig(cfgPath)
	if conf == nil {
		log.Fatalf("Required config file %s not found. Please ensure it exists and is valid.", cfgPath)
	}

	m := &Manage{
		configDir:        configDir,
		mons:             make(monitor.Map),
		manageConf:       *conf,
		notifySenderConf: notify.NewSenderConfig(configDir + notify.SenderConfigFilename),
		Notifier:         nil,
		wtr:              watcher.New(500 * time.Millisecond),
		pubsub:           *pubsubmutex.NewPubSub(),
		cancel:           make(chan bool),
		done:             make(chan bool),
	}
	if m.notifySenderConf != nil {
		m.Notifier = notify.NewNotify(m.notifySenderConf.Host,
			m.notifySenderConf.Port,
			m.notifySenderConf.User,
			m.notifySenderConf.Password)
	}
	pubsubmutex.RegisterTopic[*monitor.Monitor](&m.pubsub, topicAddMon)
	pubsubmutex.RegisterTopic[*monitor.Monitor](&m.pubsub, topicRemoveMon)
	pubsubmutex.RegisterTopic[subscribeMonitor](&m.pubsub, topicGetMonitorSubscribe)
	pubsubmutex.RegisterTopic[subscribeAudioReq](&m.pubsub, topicGetMonitorSubscribeAudio)
	pubsubmutex.RegisterTopic[any](&m.pubsub, topicGetMonitorNames)
	pubsubmutex.RegisterTopic[[]string](&m.pubsub, topicCurrentMonitorNames)
	pubsubmutex.RegisterTopic[string](&m.pubsub, topicGetMonitorFrameStats)
	pubsubmutex.RegisterTopic[*videosource.FrameStatsCombo](&m.pubsub, topicCurrentMonitorFrameStats)
	pubsubmutex.RegisterTopic[monitorHasAudioReq](&m.pubsub, topicGetMonitorHasAudio)
	pubsubmutex.RegisterTopic[monitorDetectionStatsReq](&m.pubsub, topicGetMonitorDetectionStats)
	pubsubmutex.RegisterTopic[any](&m.pubsub, topicGetMonitorAlertTimes)
	pubsubmutex.RegisterTopic[map[string]monitor.AlertTimes](&m.pubsub, topicCurrentMonitorAlertTimes)

	return m
}

// AddMonitor adds a new monitor to manage
func (m *Manage) AddMonitor(mon *monitor.Monitor) {
	pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[*monitor.Monitor]{Topic: topicAddMon, Data: mon})
}
func (m *Manage) addMonitor(mon *monitor.Monitor) {
	log.Infoln("Add monitor", mon.Name)
	m.mons[mon.Name] = mon
	for _, pathName := range mon.ConfigPaths {
		m.wtr.Watch(pathName)
	}
	mon.Start()
}

// GetMonitorNames returns a list of monitor names
func (m *Manage) GetMonitorNames(timeoutMs int) (result []string) {
	r, ok := pubsubmutex.SendReceive[any, []string](&m.pubsub,
		topicGetMonitorNames, topicCurrentMonitorNames,
		nil, timeoutMs)
	if ok && r != nil {
		result = r
	}
	return
}
func (m *Manage) pubMonitorNames() {
	result := make([]string, 0)
	for key := range m.mons {
		result = append(result, key)
	}
	sort.Strings(result)
	pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[[]string]{Topic: topicCurrentMonitorNames, Data: result})
}

// GetMonitorFrameStats returns the monitor's frame stats
func (m *Manage) GetMonitorFrameStats(monitorName string, timeoutMs int) (result *videosource.FrameStatsCombo) {
	r, ok := pubsubmutex.SendReceive[string, *videosource.FrameStatsCombo](&m.pubsub,
		topicGetMonitorFrameStats, topicCurrentMonitorFrameStats,
		monitorName, timeoutMs)
	if ok && r != nil {
		result = r
	}
	return
}

func (m *Manage) pubMonitorFrameStats(monitorName string) {
	if mon, found := m.mons[monitorName]; found {
		combo := mon.GetMonitorFrameStats(200)
		pubsubmutex.Publish(&m.pubsub,
			pubsubmutex.Message[*videosource.FrameStatsCombo]{Topic: topicCurrentMonitorFrameStats, Data: combo})
	} else {
		pubsubmutex.Publish(&m.pubsub,
			pubsubmutex.Message[*videosource.FrameStatsCombo]{Topic: topicCurrentMonitorFrameStats, Data: nil})
	}
}

// GetMonitorHasAudio reports whether the named monitor has an active audio stream
func (m *Manage) GetMonitorHasAudio(monitorName string, timeoutMs int) bool {
	if timeoutMs <= 0 {
		timeoutMs = 1000
	}
	req := monitorHasAudioReq{
		monitorName: monitorName,
		respCh:      make(chan bool, 1),
	}
	if err := pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[monitorHasAudioReq]{
		Topic: topicGetMonitorHasAudio,
		Data:  req,
	}); err != nil {
		return false
	}
	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case hasAudio := <-req.respCh:
		return hasAudio
	case <-timer.C:
		return false
	case <-m.done:
		return false
	}
}

func (m *Manage) handleMonitorHasAudio(req monitorHasAudioReq) {
	hasAudio := false
	if mon, found := m.mons[req.monitorName]; found {
		hasAudio = mon.HasAudio()
	}
	select {
	case req.respCh <- hasAudio:
	default:
	}
}

// GetMonitorDetectionStats returns the async detection lane stats for the named monitor
func (m *Manage) GetMonitorDetectionStats(monitorName string, timeoutMs int) *videosource.FrameStats {
	if timeoutMs <= 0 {
		timeoutMs = 1000
	}
	req := monitorDetectionStatsReq{
		monitorName: monitorName,
		respCh:      make(chan *videosource.FrameStats, 1),
	}
	if err := pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[monitorDetectionStatsReq]{
		Topic: topicGetMonitorDetectionStats,
		Data:  req,
	}); err != nil {
		return nil
	}
	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case stats := <-req.respCh:
		return stats
	case <-timer.C:
		return nil
	case <-m.done:
		return nil
	}
}

func (m *Manage) handleMonitorDetectionStats(req monitorDetectionStatsReq) {
	var stats *videosource.FrameStats
	if mon, found := m.mons[req.monitorName]; found {
		stats = mon.GetDetectionStats()
	}
	select {
	case req.respCh <- stats:
	default:
	}
}

// GetMonitorAlertTimes returns all monitor alert times
func (m *Manage) GetMonitorAlertTimes(timeoutMs int) (result map[string]monitor.AlertTimes) {
	r, ok := pubsubmutex.SendReceive[any, map[string]monitor.AlertTimes](&m.pubsub,
		topicGetMonitorAlertTimes, topicCurrentMonitorAlertTimes,
		nil, timeoutMs)
	if ok && r != nil {
		result = r
	}
	return
}
func (m *Manage) pubMonitorAlertTimes() {
	alertTimes := make(map[string]monitor.AlertTimes)
	for _, mon := range m.mons {
		alertTimes[mon.Name] = mon.GetAlertTimes()
	}
	pubsubmutex.Publish(&m.pubsub,
		pubsubmutex.Message[map[string]monitor.AlertTimes]{Topic: topicCurrentMonitorAlertTimes, Data: alertTimes})
}

// GetDataDirectory returns the save data directory
func (m *Manage) GetDataDirectory() string {
	return m.manageConf.Data
}

// Start runs the processes
func (m *Manage) Start() {
	m.run()
}

func (m *Manage) addAllMonitors() {
	for _, cur := range m.manageConf.Monitors {
		mon := m.setupMonitor(cur.Name, cur.ConfigPath)
		if mon != nil {
			m.addMonitor(mon)
		}
	}
}

func (m *Manage) setupMonitor(name string, configPath string) (mon *monitor.Monitor) {
	if configPath == "" {
		return
	}
	runtimeConfigDir := m.configDir
	if runtimeConfigDir == "" {
		runtimeConfigDir = getConfigDirectory()
	}
	resolvePath := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return path
		}
		return runtimeConfigDir + path
	}

	monConfigPath := resolvePath(configPath)
	monConf := monitor.NewConfig(monConfigPath)
	if monConf == nil {
		log.Errorf("Could not setup %s. monitor.NewConfig returned nil for %s", name, monConfigPath)
		return
	}
	var video videosource.VideoSource
	if monConf.Filename != "" {
		fileSource := videosource.NewFileSource(monConf.Filename, monConf.Filename)
		fileSource.SetAudioEnabled(monConf.AudioEnabled())
		video = fileSource
	} else if monConf.URL != "" {
		ipcamSource := videosource.NewIPCamSource(name, monConf.URL)
		captureTimeoutMs := monConf.CaptureTimeoutMilliSeconds
		if captureTimeoutMs <= 0 {
			captureTimeoutMs = 3000
		}
		ipcamSource.SetCaptureTimeoutMs(captureTimeoutMs)
		if monConf.CaptureOptions != "" {
			ipcamSource.SetCaptureOptions(monConf.CaptureOptions)
		}
		if monConf.CaptureMaxFailureTolerance > 0 {
			ipcamSource.SetMaxFailureTolerance(monConf.CaptureMaxFailureTolerance)
		}
		ipcamSource.SetAudioEnabled(monConf.AudioEnabled())
		video = ipcamSource
	} else {
		log.Errorln("No video source for", name)
		return
	}
	if video == nil {
		log.Errorln("Could not create video source for", name)
		return
	}
	videoReader := videosource.NewVideoReader(video, monConf.MaxSourceFps, monConf.MaxOutputFps)
	if videoReader == nil {
		log.Errorln("Could not create video reader for", name)
		return
	}
	videoReader.SetQuality(monConf.Quality)
	mon = monitor.NewMonitor(name, videoReader)
	mon.ConfigPaths = append(mon.ConfigPaths, monConfigPath)
	passthroughEnabled := monConf.PassthroughEnabled()
	if monConf.RecordFilename != "" {
		recordConfigPath := resolvePath(monConf.RecordFilename)
		recordConf := monitor.NewRecordConfig(recordConfigPath)
		if recordConf == nil {
			log.Warnf("Optional config file %s not found.", recordConfigPath)
		} else if recordConf.PassthroughEnabled() {
			passthroughEnabled = true
		}
		mon.SetRecord(m.manageConf.Data, recordConf)
		mon.ConfigPaths = append(mon.ConfigPaths, recordConfigPath)
	}
	if monConf.ContinuousFilename != "" {
		continuousConfigPath := resolvePath(monConf.ContinuousFilename)
		continuousConf := monitor.NewContinuousConfig(continuousConfigPath)
		if continuousConf == nil {
			log.Warnf("Optional config file %s not found.", continuousConfigPath)
		} else if continuousConf.PassthroughEnabled() {
			passthroughEnabled = true
		}
		mon.SetContinuous(m.manageConf.Data, continuousConf)
		mon.ConfigPaths = append(mon.ConfigPaths, continuousConfigPath)
	}
	if passthroughEnabled {
		videoReader.SetPacketPassthroughEnabled(true)
	}
	if monConf.MaxDecodeFps > 0 {
		videoReader.SetMaxDecodeFps(monConf.MaxDecodeFps)
	}
	if monConf.AlertFilename != "" {
		alertPath := resolvePath(monConf.AlertFilename)
		alertSettings := monitor.NewAlertConfig(alertPath)
		if alertSettings == nil {
			log.Warnf("Optional config file %s not found.", alertPath)
		}
		mon.ConfigPaths = append(mon.ConfigPaths, alertPath)
		if monConf.NotifyRxFilename != "" {
			notifyRxPath := resolvePath(monConf.NotifyRxFilename)
			notifyRxConf := notify.NewRxConfig(notifyRxPath)
			if notifyRxConf == nil {
				log.Warnf("Optional config file %s not found.", notifyRxPath)
			}
			mon.ConfigPaths = append(mon.ConfigPaths, notifyRxPath)
			mon.SetAlert(m.Notifier, notifyRxConf, m.manageConf.Data, alertSettings)
		} else {
			mon.SetAlert(m.Notifier, nil, m.manageConf.Data, alertSettings)
		}
	}
	if monConf.MotionFilename != "" {
		motionPath := resolvePath(monConf.MotionFilename)
		motionConf := motion.NewConfig(motionPath)
		if motionConf == nil {
			log.Warnf("Optional config file %s not found.", motionPath)
		}
		mon.SetMotion(motionConf)
		mon.ConfigPaths = append(mon.ConfigPaths, motionPath)
	}
	if monConf.TensorFilename != "" {
		tensorPath := resolvePath(monConf.TensorFilename)
		tensorConf := tensor.NewConfig(tensorPath)
		if tensorConf == nil {
			log.Warnf("Optional config file %s not found.", tensorPath)
		}
		mon.SetTensor(tensorConf)
		mon.ConfigPaths = append(mon.ConfigPaths, tensorPath)
	}
	if monConf.FaceFilename != "" {
		facePath := resolvePath(monConf.FaceFilename)
		faceConf := face.NewConfig(facePath)
		if faceConf == nil {
			log.Warnf("Optional config file %s not found.", facePath)
		}
		mon.SetFace(faceConf)
		mon.ConfigPaths = append(mon.ConfigPaths, facePath)
	}
	mon.SetStaleConfig(monConf.StaleTimeout, monConf.StaleMaxRetry)
	mon.SetBufferSeconds(monConf.BufferSeconds)
	mon.SetDelayBufferDuration(monConf.DelayBufferMilliSeconds)
	mon.SetMaxDetectionFps(monConf.MaxDetectionFps)
	mon.SetDetectionOverlayTimeoutMs(monConf.DetectionOverlayTimeout())
	return mon
}

// Stop the manage
func (m *Manage) Stop() {
	m.cancelOnce.Do(func() {
		close(m.cancel)
	})
}

// Wait until done
func (m *Manage) Wait() {
	<-m.done
}

type subscribeMonitor struct {
	monitorName       string
	responseTopicName string
	bufferSize        int
}

// Subscribe to a monitor's video images
func (m *Manage) Subscribe(monitorName string, timeoutMs int, bufferSize int) (result *pubsubmutex.Subscriber[*videosource.ProcessedImage]) {
	subMon := subscribeMonitor{
		monitorName:       monitorName,
		responseTopicName: monitorName + m.pubsub.GetUniqueSubscriberID(),
		bufferSize:        bufferSize,
	}
	pubsubmutex.RegisterTopic[*pubsubmutex.Subscriber[*videosource.ProcessedImage]](&m.pubsub, subMon.responseTopicName)
	r, ok := pubsubmutex.SendReceive[subscribeMonitor, *pubsubmutex.Subscriber[*videosource.ProcessedImage]](&m.pubsub,
		topicGetMonitorSubscribe, subMon.responseTopicName, subMon, timeoutMs)
	if ok && r != nil {
		result = r
	}
	return
}
func (m *Manage) subscribe(subMon subscribeMonitor) (result *pubsubmutex.Subscriber[*videosource.ProcessedImage]) {
	if mon, ok := m.mons[subMon.monitorName]; ok {
		result = mon.Subscribe(subMon.bufferSize)
	}
	return
}

// SubscribeAudio subscribes to a monitor's synchronized PCM audio chunks
func (m *Manage) SubscribeAudio(monitorName string, timeoutMs int, bufferSize int) (result *pubsubmutex.Subscriber[videosource.AudioChunk]) {
	if timeoutMs <= 0 {
		timeoutMs = 2000
	}
	req := subscribeAudioReq{
		monitorName: monitorName,
		bufferSize:  bufferSize,
		respCh:      make(chan *pubsubmutex.Subscriber[videosource.AudioChunk], 1),
	}
	if err := pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[subscribeAudioReq]{
		Topic: topicGetMonitorSubscribeAudio,
		Data:  req,
	}); err != nil {
		return nil
	}
	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case sub := <-req.respCh:
		return sub
	case <-timer.C:
		return nil
	case <-m.done:
		return nil
	}
}
func (m *Manage) subscribeAudio(req subscribeAudioReq) (result *pubsubmutex.Subscriber[videosource.AudioChunk]) {
	if mon, ok := m.mons[req.monitorName]; ok {
		result = mon.SubscribeAudio(req.bufferSize)
	}
	return
}

func (m *Manage) doCheckStaleMonitors() {
	staleList := make([]*monitor.Monitor, 0)
	for _, cur := range m.mons {
		if cur.IsStale {
			staleList = append(staleList, cur)
			log.Warningln("Stale monitor", cur.Name)
		}
	}
	for _, stale := range staleList {
		if !m.removeMonitor(stale, true) {
			log.Errorf("Stale monitor %s could not be stopped; will not start replacement", stale.Name)
			continue
		}
		if stale.StaleMaxRetry > 0 && stale.StaleRetry <= 0 {
			log.Errorln("Stale monitor DONE retrying for", stale.Name)
			continue
		}
		if found, conf := m.getMonitorConf(stale.Name); found {
			newMon := m.setupMonitor(conf.Name, conf.ConfigPath)
			if newMon == nil {
				log.Errorln("Stale setup monitor FAILED for", stale.Name)
				continue
			}
			if stale.StaleMaxRetry > 0 {
				newMon.StaleRetry = stale.StaleRetry - 1
				log.Warningln("Stale retry decremented monitor", newMon.Name, "remaining retries:", newMon.StaleRetry)
				if newMon.StaleRetry == 0 {
					log.Errorln("Stale last retry for", newMon.Name)
				}
			}
			m.addMonitor(newMon)
			log.Infoln("Stale restarted monitor", newMon.Name)
		}
	}
	return
}

func (m *Manage) run() {
	go func() {
		defer close(m.done)
		defer m.pubsub.Close()

		defer m.cleanupAllMonitors()

		m.addAllMonitors()

		addMonSub, _ := pubsubmutex.Subscribe[*monitor.Monitor](&m.pubsub, topicAddMon, m.pubsub.GetUniqueSubscriberID(), 10)
		defer addMonSub.Unsubscribe()
		removeMonSub, _ := pubsubmutex.Subscribe[*monitor.Monitor](&m.pubsub, topicRemoveMon, m.pubsub.GetUniqueSubscriberID(), 10)
		defer removeMonSub.Unsubscribe()
		getMonitorSubscribeSub, _ := pubsubmutex.Subscribe[subscribeMonitor](&m.pubsub, topicGetMonitorSubscribe, m.pubsub.GetUniqueSubscriberID(), 10)
		defer getMonitorSubscribeSub.Unsubscribe()
		getMonitorSubscribeAudioSub, _ := pubsubmutex.Subscribe[subscribeAudioReq](&m.pubsub, topicGetMonitorSubscribeAudio, m.pubsub.GetUniqueSubscriberID(), 10)
		defer getMonitorSubscribeAudioSub.Unsubscribe()
		getMonNamesSub, _ := pubsubmutex.Subscribe[any](&m.pubsub, topicGetMonitorNames, m.pubsub.GetUniqueSubscriberID(), 10)
		defer getMonNamesSub.Unsubscribe()
		getMonFrameStatsSub, _ := pubsubmutex.Subscribe[string](&m.pubsub, topicGetMonitorFrameStats, m.pubsub.GetUniqueSubscriberID(), 10)
		defer getMonFrameStatsSub.Unsubscribe()
		getMonHasAudioSub, _ := pubsubmutex.Subscribe[monitorHasAudioReq](&m.pubsub, topicGetMonitorHasAudio, m.pubsub.GetUniqueSubscriberID(), 32)
		defer getMonHasAudioSub.Unsubscribe()
		getMonDetStatsSub, _ := pubsubmutex.Subscribe[monitorDetectionStatsReq](&m.pubsub, topicGetMonitorDetectionStats, m.pubsub.GetUniqueSubscriberID(), 32)
		defer getMonDetStatsSub.Unsubscribe()
		getMonAlertTimesSub, _ := pubsubmutex.Subscribe[any](&m.pubsub, topicGetMonitorAlertTimes, m.pubsub.GetUniqueSubscriberID(), 10)
		defer getMonAlertTimesSub.Unsubscribe()

		staleTicker := time.NewTicker(time.Second)
		defer staleTicker.Stop()
		retryList := make([]mon, 0)
	Loop:
		for {
			select {
			case msg, ok := <-removeMonSub.Ch:
				if !ok {
					continue
				}
				mon := msg.Data
				m.removeMonitor(mon, true)
			case msg, ok := <-addMonSub.Ch:
				if !ok {
					continue
				}
				mon := msg.Data
				m.addMonitor(mon)
			case msg, ok := <-getMonitorSubscribeSub.Ch:
				if !ok {
					continue
				}
				subMon := msg.Data
				sub := m.subscribe(subMon)
				pubsubmutex.Publish(&m.pubsub,
					pubsubmutex.Message[*pubsubmutex.Subscriber[*videosource.ProcessedImage]]{
						Topic: subMon.responseTopicName, Data: sub},
				)
			case msg, ok := <-getMonitorSubscribeAudioSub.Ch:
				if !ok {
					continue
				}
				req := msg.Data
				sub := m.subscribeAudio(req)
				select {
				case req.respCh <- sub:
				default:
					if sub != nil {
						sub.Unsubscribe()
					}
				}
			case _, ok := <-getMonNamesSub.Ch:
				if !ok {
					continue
				}
				m.pubMonitorNames()
			case msg, ok := <-getMonFrameStatsSub.Ch:
				if !ok {
					continue
				}
				name := msg.Data
				m.pubMonitorFrameStats(name)
			case msg, ok := <-getMonHasAudioSub.Ch:
				if !ok {
					continue
				}
				m.handleMonitorHasAudio(msg.Data)
			case msg, ok := <-getMonDetStatsSub.Ch:
				if !ok {
					continue
				}
				m.handleMonitorDetectionStats(msg.Data)
			case _, ok := <-getMonAlertTimesSub.Ch:
				if !ok {
					continue
				}
				m.pubMonitorAlertTimes()
			case <-staleTicker.C:
				m.doCheckStaleMonitors()
			case event, ok := <-m.wtr.Events:
				if !ok {
					continue
				}
				retryList = m.doMonitorConfigChanges(event.Path, retryList)
			case <-m.cancel:
				break Loop
			}
		}
	}()
}

func (m *Manage) cleanupAllMonitors() {
	tmpMap := make(monitor.Map)
	for k, v := range m.mons {
		tmpMap[k] = v
	}
	for _, v := range tmpMap {
		m.removeMonitor(v, true)
	}
}

// RemoveMonitor will stop, wait, and remove from manage
func (m *Manage) RemoveMonitor(mon *monitor.Monitor) {
	pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[*monitor.Monitor]{Topic: topicRemoveMon, Data: mon})
}

func (m *Manage) stopMon(mon *monitor.Monitor) bool {
	stopTimeoutSec := 15
	done := make(chan bool)
	go func() {
		defer close(done)
		mon.Stop()
		mon.Wait()
	}()
	select {
	case <-done:
		log.Infoln("Stopped monitor", mon.Name)
		return true
	case <-time.After(time.Duration(stopTimeoutSec) * time.Second):
		log.Warningln("Timeout waiting to stop monitor", mon.Name)
		return false
	}
}

func (m *Manage) removeMonitor(mon *monitor.Monitor, removeWatchPaths bool) bool {
	log.Infoln("Remove monitor", mon.Name)
	stopped := m.stopMon(mon)
	if !stopped {
		log.Errorf("Failed to stop monitor %s within timeout; avoiding replacement", mon.Name)
		return false
	}
	if removeWatchPaths {
		m.removeMonitorWatchPaths(mon)
	}
	delete(m.mons, mon.Name)
	return true
}
func (m *Manage) removeMonitorWatchPaths(mon *monitor.Monitor) {
	uniquePaths := make(map[string]bool)
	for _, pathName := range mon.ConfigPaths {
		uniquePaths[pathName] = true
	}
	for _, cur := range m.mons {
		if cur == mon {
			continue
		}
		for _, pathName := range cur.ConfigPaths {
			if _, found := uniquePaths[pathName]; found {
				uniquePaths[pathName] = false
			}
		}
	}
	for pathName, unique := range uniquePaths {
		if unique {
			m.wtr.Remove(pathName)
		}
	}
}

func (m *Manage) doMonitorConfigChanges(modPath string, inList []mon) (retryList []mon) {
	log.Infoln("Config changed", modPath)
	aMons := m.associatedMonitors(modPath)
	tryList := inList
	for _, cur := range aMons {
		if !m.removeMonitor(cur, false) {
			log.Errorf("Config changed monitor %s could not be stopped; will not restart yet", cur.Name)
			continue
		}
		if found, conf := m.getMonitorConf(cur.Name); found {
			tryList = append(tryList, conf)
		}
	}
	for _, conf := range tryList {
		newMon := m.setupMonitor(conf.Name, conf.ConfigPath)
		if newMon == nil {
			log.Warningln("Config change setup monitor FAILED for", conf.Name)
			retryList = append(retryList, conf)
			continue
		}
		m.addMonitor(newMon)
		log.Infoln("Config restarted monitor", newMon.Name)
	}
	return
}

func (m *Manage) associatedMonitors(modPath string) (result []*monitor.Monitor) {
	result = make([]*monitor.Monitor, 0)
	for _, cur := range m.mons {
		for _, configPath := range cur.ConfigPaths {
			if configPath == modPath {
				result = append(result, cur)
				break
			}
		}
	}
	return
}

func (m *Manage) getMonitorConf(name string) (found bool, result mon) {
	for _, conf := range m.manageConf.Monitors {
		if conf.Name == name {
			found = true
			result = conf
			break
		}
	}
	return
}
