// monitor package

package monitor

import (
	"sync"
	"time"

	"github.com/jonoton/go-notify"

	"github.com/jonoton/go-delaybuffer"
	"github.com/jonoton/go-pubsubmutex"
	"github.com/jonoton/go-videosource"
	"github.com/jonoton/scout/face"
	"github.com/jonoton/scout/motion"
	"github.com/jonoton/scout/tensor"
	log "github.com/sirupsen/logrus"
)

const topicMonitorImages = "topic-monitor-images"
const topicMonitorAudio = "topic-monitor-audio"
const topicGetMonitorFrameStats = "topic-get-monitor-frame-stats"
const topicCurrentMonitorFrameStats = "topic-current-monitor-frame-stats"

type delayedAudioChunk struct {
	chunk videosource.AudioChunk
}

func (d delayedAudioChunk) CreatedTime() time.Time {
	return d.chunk.CreatedTime
}

// Monitor contains the video source
type Monitor struct {
	Name                string
	bufferSize          int
	bufferSec           int
	delayBufferDuration time.Duration
	ConfigPaths         []string
	reader              *videosource.VideoReader
	record              *Record
	continuous          *Continuous
	notifier            *notify.Notify
	notifyRxConf        *notify.RxConfig
	staleTimeout        int
	StaleRetry          int
	StaleMaxRetry       int
	IsStale             bool
	frameStatsCombo     videosource.FrameStatsCombo
	motion              *motion.Motion
	tensor              *tensor.Tensor
	face                *face.Face
	alert               *Alert
	pubsub              pubsubmutex.PubSub
	done                chan bool
	cancel              chan struct{}
	stopOnce            sync.Once
	doneOnce            sync.Once
	startedMu           sync.Mutex
	started             bool
}

// Map is a map of names to Monitor
type Map map[string]*Monitor

// NewMonitor creates a new Monitor
func NewMonitor(name string, reader *videosource.VideoReader) *Monitor {
	m := &Monitor{
		Name:                name,
		bufferSize:          0,
		bufferSec:           0,
		delayBufferDuration: 0,
		reader:              reader,
		record:              nil,
		continuous:          nil,
		notifier:            nil,
		notifyRxConf:        nil,
		staleTimeout:        20,
		StaleRetry:          10,
		StaleMaxRetry:       10,
		IsStale:             false,
		frameStatsCombo:     videosource.FrameStatsCombo{},
		motion:              motion.NewMotion(name),
		tensor:              tensor.NewTensor(name),
		face:                face.NewFace(name),
		pubsub:              *pubsubmutex.NewPubSub(),
		alert:               nil,
		done:                make(chan bool),
		cancel:              make(chan struct{}),
	}
	pubsubmutex.RegisterTopic[*videosource.ProcessedImage](&m.pubsub, topicMonitorImages)
	pubsubmutex.RegisterTopic[videosource.AudioChunk](&m.pubsub, topicMonitorAudio, pubsubmutex.TopicConfig{AllowDropping: true})
	pubsubmutex.RegisterTopic[any](&m.pubsub, topicGetMonitorFrameStats)
	pubsubmutex.RegisterTopic[*videosource.FrameStatsCombo](&m.pubsub, topicCurrentMonitorFrameStats)

	return m
}

func (m *Monitor) SetBufferSeconds(sec int) {
	if sec > 0 {
		m.bufferSize = m.reader.MaxOutputFps * sec
		m.bufferSec = sec
	} else {
		m.bufferSize = 0
		m.bufferSec = 0
	}
}

func (m *Monitor) SetDelayBufferDuration(milliSecond int) {
	if milliSecond <= 0 {
		m.delayBufferDuration = 0
	} else {
		m.delayBufferDuration = time.Duration(milliSecond) * time.Millisecond
	}
}

// SetStaleConfig sets the stale configuration
func (m *Monitor) SetStaleConfig(timeout int, maxRetry int) {
	if timeout > 0 {
		m.staleTimeout = timeout
	}
	if maxRetry > 0 {
		m.StaleRetry = maxRetry
		m.StaleMaxRetry = maxRetry
	}
}

// SetRecord sets the recorder
func (m *Monitor) SetRecord(saveDirectory string, recordConf *RecordConfig) {
	m.record = NewRecord(m.Name, saveDirectory, recordConf, m.reader.MaxOutputFps)
}

// SetContinuous sets the continuous recording
func (m *Monitor) SetContinuous(saveDirectory string, continuousConf *ContinuousConfig) {
	m.continuous = NewContinuous(m.Name, saveDirectory, continuousConf, m.reader.MaxOutputFps)
}

// SetAlert sets the alert notification
func (m *Monitor) SetAlert(notifier *notify.Notify, notifyRxConf *notify.RxConfig, saveDirectory string, alertConf *AlertConfig) {
	m.alert = NewAlert(m.Name, notifier, notifyRxConf, saveDirectory, alertConf)
}

// SetMotion sets the Motion Config
func (m *Monitor) SetMotion(config *motion.Config) {
	m.motion.SetConfig(config)
}

// SetTensor sets the Tensor Config
func (m *Monitor) SetTensor(config *tensor.Config) {
	m.tensor.SetConfig(config)
}

// SetFace sets the Face Config
func (m *Monitor) SetFace(config *face.Config) {
	m.face.SetConfig(config)
}

// Start will run the processes
func (m *Monitor) Start() {
	m.startedMu.Lock()
	m.started = true
	m.startedMu.Unlock()
	go func() {
		motionInput := make(chan videosource.Image, m.bufferSize)
		motionOutput := m.motion.Run(motionInput)

		tensorInput := make(chan videosource.ProcessedImage, m.bufferSize)
		tensorOutput := m.tensor.Run(tensorInput)

		faceInput := make(chan videosource.ProcessedImage, m.bufferSize)
		faceOutput := m.face.Run(faceInput)

		wg := &sync.WaitGroup{}
		wg.Add(4)

		faceOutputPtrChan := make(chan *videosource.ProcessedImage, m.bufferSize)

		audioSub := m.reader.SubscribeAudio(256)
		audioRawChan := make(chan delayedAudioChunk, 256)
		go func() {
			defer close(audioRawChan)
			if audioSub == nil {
				return
			}
			defer audioSub.Unsubscribe()
			for {
				select {
				case <-m.cancel:
					return
				case msg, ok := <-audioSub.Ch:
					if !ok {
						return
					}
					item := delayedAudioChunk{chunk: msg.Data}
					select {
					case audioRawChan <- item:
					default:
						select {
						case <-audioRawChan:
						default:
						}
						select {
						case audioRawChan <- item:
						default:
						}
					}
				}
			}
		}()

		go convertToProcessImagePtrChan(m.cancel, faceOutput, faceOutputPtrChan, wg)
		go motionToTensor(m.cancel, motionOutput, tensorInput, wg)
		go tensorToFace(m.cancel, tensorOutput, faceInput, wg)
		var delayBuffer *delaybuffer.Buffer[*videosource.ProcessedImage]
		var audioDelayBuffer *delaybuffer.Buffer[delayedAudioChunk]
		if m.delayBufferDuration > 0 {
			tickMs := 5
			if m.reader.MaxOutputFps > 0 {
				tickMs = (1000 / m.reader.MaxOutputFps) / 2
			}
			delayBuffer = delaybuffer.NewBuffer(faceOutputPtrChan, m.delayBufferDuration, time.Duration(tickMs)*time.Millisecond)
			audioDelayBuffer = delaybuffer.NewBuffer(audioRawChan, m.delayBufferDuration, 20*time.Millisecond)
			go m.processResults(delayBuffer.Out, audioDelayBuffer.Out, wg)
		} else {
			go m.processResults(faceOutputPtrChan, audioRawChan, wg)
		}

		readerOutput := m.reader.Start()
		readerToMotion(m.cancel, readerOutput, motionInput)

		readerDone := make(chan struct{})
		go func() {
			m.reader.Wait()
			close(readerDone)
		}()
		select {
		case <-readerDone:
		case <-m.cancel:
			select {
			case <-readerDone:
			case <-time.After(2 * time.Second):
				log.Warnf("Timeout waiting for video reader %s", m.Name)
			}
		}

		wg.Wait()
		if delayBuffer != nil {
			drainDone := make(chan struct{})
			go func() {
				defer close(drainDone)
				for cur := range delayBuffer.Out {
					if cur != nil {
						cur.Cleanup()
					}
				}
			}()
			delayBuffer.Close()
			<-drainDone
		}
		if audioDelayBuffer != nil {
			drainDone := make(chan struct{})
			go func() {
				defer close(drainDone)
				for range audioDelayBuffer.Out {
				}
			}()
			audioDelayBuffer.Close()
			<-drainDone
		}
		m.IsStale = true
		log.Infoln("Done monitor", m.Name)
		m.pubsub.Close()
		m.doneOnce.Do(func() {
			close(m.done)
		})
	}()
}

func readerToMotion(cancel <-chan struct{}, inChan <-chan videosource.Image, outChan chan videosource.Image) {
	defer close(outChan)
	for {
		select {
		case <-cancel:
			go func() {
				for img := range inChan {
					img.Cleanup()
				}
			}()
			return
		case img, ok := <-inChan:
			if !ok {
				return
			}
			select {
			case <-cancel:
				img.Cleanup()
				go func() {
					for img := range inChan {
						img.Cleanup()
					}
				}()
				return
			case outChan <- img:
			}
		}
	}
}

func motionToTensor(cancel <-chan struct{}, inChan <-chan videosource.ProcessedImage, outChan chan videosource.ProcessedImage, wg *sync.WaitGroup) {
	defer wg.Done()
	defer close(outChan)
	for {
		select {
		case <-cancel:
			for img := range inChan {
				img.Cleanup()
			}
			return
		case img, ok := <-inChan:
			if !ok {
				return
			}
			select {
			case <-cancel:
				img.Cleanup()
				for img := range inChan {
					img.Cleanup()
				}
				return
			case outChan <- img:
			}
		}
	}
}

func tensorToFace(cancel <-chan struct{}, inChan <-chan videosource.ProcessedImage, outChan chan videosource.ProcessedImage, wg *sync.WaitGroup) {
	defer wg.Done()
	defer close(outChan)
	for {
		select {
		case <-cancel:
			for img := range inChan {
				img.Cleanup()
			}
			return
		case img, ok := <-inChan:
			if !ok {
				return
			}
			select {
			case <-cancel:
				img.Cleanup()
				for img := range inChan {
					img.Cleanup()
				}
				return
			case outChan <- img:
			}
		}
	}
}

func convertToProcessImagePtrChan(cancel <-chan struct{}, inChan <-chan videosource.ProcessedImage, outChan chan *videosource.ProcessedImage, wg *sync.WaitGroup) {
	defer wg.Done()
	defer close(outChan)
	for {
		select {
		case <-cancel:
			for img := range inChan {
				img.Cleanup()
			}
			return
		case img, ok := <-inChan:
			if !ok {
				return
			}
			select {
			case <-cancel:
				img.Cleanup()
				for img := range inChan {
					img.Cleanup()
				}
				return
			case outChan <- &img:
			}
		}
	}
}

func (m *Monitor) processResults(inChan <-chan *videosource.ProcessedImage, audioChan <-chan delayedAudioChunk, wg *sync.WaitGroup) {
	if m.continuous != nil {
		m.continuous.Start()
	}
	if m.record != nil {
		m.record.Start()
	}
	if m.alert != nil {
		m.alert.Start()
	}
	getMonFrameStatsSub, _ := pubsubmutex.Subscribe[any](&m.pubsub, topicGetMonitorFrameStats, m.pubsub.GetUniqueSubscriberID(), 10)
	sourceStatsSub := m.reader.GetSourceStatsSub()
	outputStatsSub := m.reader.GetOutputStatsSub()
	getMonFrameStatsCh := getMonFrameStatsSub.Ch
	sourceStatsCh := sourceStatsSub.Ch
	outputStatsCh := outputStatsSub.Ch
	staleTicker := time.NewTicker(time.Second)
	staleSec := 0
	lastTotal := 0
	audioFormatSynced := false
	syncAudioFormat := func(fmt videosource.AudioFormat) {
		if audioFormatSynced || !fmt.IsValid() {
			return
		}
		audioFormatSynced = true
		if m.record != nil {
			m.record.SetAudioFormat(fmt)
		}
		if m.continuous != nil {
			m.continuous.SetAudioFormat(fmt)
		}
	}
	const (
		liveAudioLead     = 100 * time.Millisecond
		maxLiveAudioQueue = 150
	)
	hasVideoPTS := false
	var lastVideoPTS time.Duration
	var lastVideoTime time.Time
	var liveAudioQueue []videosource.AudioChunk
	publishLiveAudio := func(chunk videosource.AudioChunk) {
		pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[videosource.AudioChunk]{Topic: topicMonitorAudio, Data: chunk})
	}
	flushLiveAudio := func(maxPTS time.Duration) {
		idx := 0
		for idx < len(liveAudioQueue) && liveAudioQueue[idx].PTS <= maxPTS {
			publishLiveAudio(liveAudioQueue[idx])
			idx++
		}
		if idx > 0 {
			rem := len(liveAudioQueue) - idx
			copy(liveAudioQueue, liveAudioQueue[idx:])
			liveAudioQueue = liveAudioQueue[:rem]
		}
	}
ProcessLoop:
	for {
		select {
		case _, ok := <-getMonFrameStatsCh:
			if !ok {
				getMonFrameStatsCh = nil
				continue
			}
			m.pubMonitorFrameStats()
		case msg, ok := <-sourceStatsCh:
			if !ok {
				sourceStatsCh = nil
				continue
			}
			if msg.Data == nil {
				continue
			}
			cur := msg.Data
			m.frameStatsCombo.In = *cur
		case msg, ok := <-outputStatsCh:
			if !ok {
				outputStatsCh = nil
				continue
			}
			if msg.Data == nil {
				continue
			}
			cur := msg.Data
			m.frameStatsCombo.Out = *cur
		case aud, ok := <-audioChan:
			if !ok {
				audioChan = nil
				continue
			}
			chunk := aud.chunk
			if len(chunk.Data) == 0 {
				continue
			}
			syncAudioFormat(chunk.Format())
			if m.record != nil {
				m.record.SendAudio(chunk)
			}
			if m.continuous != nil {
				m.continuous.SendAudio(chunk)
			}
			if !hasVideoPTS || time.Since(lastVideoTime) > time.Second {
				if len(liveAudioQueue) > 0 {
					for _, q := range liveAudioQueue {
						publishLiveAudio(q)
					}
					liveAudioQueue = liveAudioQueue[:0]
				}
				publishLiveAudio(chunk)
			} else {
				if len(liveAudioQueue) > 0 && chunk.PTS+2*time.Second < liveAudioQueue[len(liveAudioQueue)-1].PTS {
					liveAudioQueue = liveAudioQueue[:0]
				}
				if len(liveAudioQueue) == 0 && chunk.PTS <= lastVideoPTS+liveAudioLead {
					publishLiveAudio(chunk)
				} else {
					liveAudioQueue = append(liveAudioQueue, chunk)
					if len(liveAudioQueue) > maxLiveAudioQueue {
						drop := len(liveAudioQueue) - maxLiveAudioQueue
						copy(liveAudioQueue, liveAudioQueue[drop:])
						liveAudioQueue = liveAudioQueue[:maxLiveAudioQueue]
					}
				}
			}
		case cur, ok := <-inChan:
			if !ok {
				if cur != nil {
					cur.Cleanup()
				}
				inChan = nil
				if m.reader != nil && (m.reader.GetSourceType() == videosource.IPCamSourceType || m.frameStatsCombo.In.AcceptedTotal == 0) {
					if staleSec >= m.staleTimeout {
						m.IsStale = true
					}
					continue
				}
				break ProcessLoop
			}
			if cur == nil {
				continue
			}
			if !audioFormatSynced && m.reader != nil && m.reader.HasAudio() {
				syncAudioFormat(m.reader.AudioFormat())
			}
			if m.alert != nil {
				m.alert.Push(cur.Ref())
			}
			if m.record != nil {
				m.record.Send(cur.Ref())
			}
			if m.continuous != nil {
				m.continuous.Send(cur.Ref())
			}
			pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[*videosource.ProcessedImage]{Topic: topicMonitorImages, Data: cur.Ref()})
			if cur.Original.HasPTS() {
				vPTS := cur.Original.PTS()
				if hasVideoPTS && vPTS+2*time.Second < lastVideoPTS {
					liveAudioQueue = liveAudioQueue[:0]
				}
				hasVideoPTS = true
				lastVideoPTS = vPTS
				lastVideoTime = time.Now()
				flushLiveAudio(lastVideoPTS + liveAudioLead)
			}
			cur.Cleanup()
		case <-m.cancel:
			if inChan != nil {
				for cur := range inChan {
					if cur != nil {
						cur.Cleanup()
					}
				}
			}
			break ProcessLoop
		case <-staleTicker.C:
			if m.reader != nil && m.reader.GetSourceType() == videosource.IPCamSourceType && m.reader.GetConnectionStatus() == videosource.Connecting {
				// Ignoring stale check since still connecting monitor
				continue
			}
			curTotal := m.frameStatsCombo.In.AcceptedTotal
			if lastTotal == curTotal {
				staleSec++
			} else {
				staleSec = 0
				m.IsStale = false
				m.StaleRetry = m.StaleMaxRetry
			}
			lastTotal = curTotal
			if staleSec >= m.staleTimeout {
				if inChan != nil && m.reader != nil {
					m.reader.Stop()
				}
				m.IsStale = true
			}
		}
	}
	staleTicker.Stop()
	getMonFrameStatsSub.Unsubscribe()
	sourceStatsSub.Unsubscribe()
	outputStatsSub.Unsubscribe()
	if m.alert != nil {
		m.alert.Close()
	}
	if m.record != nil {
		m.record.Close()
	}
	if m.continuous != nil {
		m.continuous.Close()
	}
	if m.alert != nil {
		m.alert.Wait()
	}
	if m.record != nil {
		m.record.Wait()
	}
	if m.continuous != nil {
		m.continuous.Wait()
	}
	wg.Done()
}

// Stop will stop the processes
func (m *Monitor) Stop() {
	m.stopOnce.Do(func() {
		close(m.cancel)
		if m.reader != nil {
			m.reader.Stop()
		}
		if m.motion != nil {
			m.motion.Close()
		}
		if m.tensor != nil {
			m.tensor.Close()
		}
		if m.face != nil {
			m.face.Close()
		}
		m.startedMu.Lock()
		started := m.started
		m.startedMu.Unlock()
		if !started {
			m.doneOnce.Do(func() {
				close(m.done)
			})
		}
	})
}

// Wait until done
func (m *Monitor) Wait() {
	<-m.done
}

// Subscribe to video images
func (m *Monitor) Subscribe(bufferSize int) (result *pubsubmutex.Subscriber[*videosource.ProcessedImage]) {
	r, err := pubsubmutex.Subscribe[*videosource.ProcessedImage](&m.pubsub, topicMonitorImages, m.pubsub.GetUniqueSubscriberID(), bufferSize)
	if err == nil && r != nil {
		result = r
	}
	return
}

// SubscribeAudio subscribes to synchronized PCM audio chunks from this monitor
func (m *Monitor) SubscribeAudio(bufferSize int) (result *pubsubmutex.Subscriber[videosource.AudioChunk]) {
	if bufferSize <= 0 {
		bufferSize = 64
	}
	r, err := pubsubmutex.Subscribe[videosource.AudioChunk](&m.pubsub, topicMonitorAudio, m.pubsub.GetUniqueSubscriberID(), bufferSize)
	if err == nil && r != nil {
		result = r
	}
	return
}

// HasAudio reports whether this monitor's source provides an active audio stream
func (m *Monitor) HasAudio() bool {
	if m.reader == nil {
		return false
	}
	return m.reader.HasAudio()
}

// AudioFormat returns the normalized PCM audio format for this monitor
func (m *Monitor) AudioFormat() videosource.AudioFormat {
	if m.reader == nil {
		return videosource.AudioFormat{}
	}
	return m.reader.AudioFormat()
}

// GetMonitorFrameStats returns the monitor's frame stats
func (m *Monitor) GetMonitorFrameStats(timeoutMs int) (result *videosource.FrameStatsCombo) {
	r, ok := pubsubmutex.SendReceive[any, *videosource.FrameStatsCombo](&m.pubsub,
		topicGetMonitorFrameStats, topicCurrentMonitorFrameStats,
		nil, timeoutMs)
	if ok && r != nil {
		result = r
	}
	return
}

func (m *Monitor) pubMonitorFrameStats() {
	pubsubmutex.Publish(&m.pubsub,
		pubsubmutex.Message[*videosource.FrameStatsCombo]{Topic: topicCurrentMonitorFrameStats, Data: &m.frameStatsCombo})
}

// GetAlertTimes returns the alert times
func (m *Monitor) GetAlertTimes() (result AlertTimes) {
	if m.alert != nil {
		return m.alert.LastAlert
	}
	return
}
