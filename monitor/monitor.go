// monitor package

package monitor

import (
	"sync"
	"time"

	"github.com/jonoton/go-notify"

	"github.com/jonoton/go-delaybuffer"
	"github.com/jonoton/go-pubsubmutex"
	"github.com/jonoton/go-sharedmat"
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

// pendingDetection carries the exact detection result for a single frame from the
// async detection lane back to live view without ever stamping one frame's boxes onto another.
type pendingDetection struct {
	done    chan struct{}
	once    sync.Once
	motions []videosource.MotionInfo
	objects []videosource.ObjectInfo
	faces   []videosource.FaceInfo
}

func newPendingDetection() *pendingDetection {
	return &pendingDetection{
		done: make(chan struct{}),
	}
}

func (p *pendingDetection) complete(cur *videosource.ProcessedImage) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		if cur != nil {
			if len(cur.Motions) > 0 {
				p.motions = make([]videosource.MotionInfo, len(cur.Motions))
				copy(p.motions, cur.Motions)
			}
			if len(cur.Objects) > 0 {
				p.objects = make([]videosource.ObjectInfo, len(cur.Objects))
				copy(p.objects, cur.Objects)
			}
			if len(cur.Faces) > 0 {
				p.faces = make([]videosource.FaceInfo, len(cur.Faces))
				copy(p.faces, cur.Faces)
			}
		}
		close(p.done)
	})
}

func (p *pendingDetection) applyTo(dst *videosource.ProcessedImage) {
	if p == nil || dst == nil {
		return
	}
	if len(p.motions) > 0 {
		dst.Motions = make([]videosource.MotionInfo, len(p.motions))
		copy(dst.Motions, p.motions)
	}
	if len(p.objects) > 0 {
		dst.Objects = make([]videosource.ObjectInfo, len(p.objects))
		copy(dst.Objects, p.objects)
	}
	if len(p.faces) > 0 {
		dst.Faces = make([]videosource.FaceInfo, len(p.faces))
		copy(dst.Faces, p.faces)
	}
}

type fastFrame struct {
	img *videosource.ProcessedImage
	det *pendingDetection
}

func (f fastFrame) CreatedTime() time.Time {
	if f.img == nil {
		return time.Time{}
	}
	return f.img.CreatedTime()
}

type inFlightDetection struct {
	mat *sharedmat.SharedMat
	det *pendingDetection
}

// detectionSlot is a non-blocking, drop-oldest single-frame handoff slot.
// Offering a new frame overwrites and cleans up any unconsumed older frame so the fast path never stalls.
type detectionSlot struct {
	mu     sync.Mutex
	cond   *sync.Cond
	img    *videosource.Image
	det    *pendingDetection
	closed bool
}

func newDetectionSlot() *detectionSlot {
	s := &detectionSlot{}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *detectionSlot) Offer(img *videosource.Image, det *pendingDetection) (dropped bool) {
	if img == nil {
		det.complete(nil)
		return false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		img.Cleanup()
		det.complete(nil)
		return false
	}
	if s.img != nil {
		s.img.Cleanup()
		s.det.complete(nil)
		dropped = true
	}
	s.img = img
	s.det = det
	s.cond.Signal()
	s.mu.Unlock()
	return dropped
}

func (s *detectionSlot) Take() (*videosource.Image, *pendingDetection, bool) {
	s.mu.Lock()
	for s.img == nil && !s.closed {
		s.cond.Wait()
	}
	if s.img != nil {
		img := s.img
		det := s.det
		s.img = nil
		s.det = nil
		s.mu.Unlock()
		return img, det, true
	}
	s.mu.Unlock()
	return nil, nil, false
}

// Close marks the slot closed after natural EOF while allowing Take() to consume any final queued frame.
func (s *detectionSlot) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cond.Broadcast()
	}
	s.mu.Unlock()
}

// Cancel marks the slot closed and discards any unconsumed queued frame immediately (used on Monitor.Stop).
func (s *detectionSlot) Cancel() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
	}
	if s.img != nil {
		s.img.Cleanup()
		s.det.complete(nil)
		s.img = nil
		s.det = nil
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Monitor contains the video source
type Monitor struct {
	Name                    string
	bufferSize              int
	bufferSec               int
	delayBufferDuration     time.Duration
	maxDetectionFps         int
	detectionOverlayTimeout time.Duration
	ConfigPaths             []string
	reader                  *videosource.VideoReader
	record                  *Record
	continuous              *Continuous
	notifier                *notify.Notify
	notifyRxConf            *notify.RxConfig
	staleTimeout            int
	StaleRetry              int
	StaleMaxRetry           int
	IsStale                 bool
	frameStatsCombo         videosource.FrameStatsCombo
	detectionStats          *videosource.VideoStats
	inFlightMu              sync.Mutex
	inFlightDet             []inFlightDetection
	motion                  *motion.Motion
	tensor                  *tensor.Tensor
	face                    *face.Face
	alert                   *Alert
	pubsub                  pubsubmutex.PubSub
	done                    chan bool
	cancel                  chan struct{}
	stopOnce                sync.Once
	doneOnce                sync.Once
	startedMu               sync.Mutex
	started                 bool
}

// Map is a map of names to Monitor
type Map map[string]*Monitor

// NewMonitor creates a new Monitor
func NewMonitor(name string, reader *videosource.VideoReader) *Monitor {
	m := &Monitor{
		Name:                    name,
		bufferSize:              0,
		bufferSec:               0,
		delayBufferDuration:     0,
		maxDetectionFps:         0,
		detectionOverlayTimeout: time.Second,
		reader:                  reader,
		record:                  nil,
		continuous:              nil,
		notifier:                nil,
		notifyRxConf:            nil,
		staleTimeout:            20,
		StaleRetry:              10,
		StaleMaxRetry:           10,
		IsStale:                 false,
		frameStatsCombo:         videosource.FrameStatsCombo{},
		detectionStats:          videosource.NewVideoStats(),
		motion:                  motion.NewMotion(name),
		tensor:                  tensor.NewTensor(name),
		face:                    face.NewFace(name),
		pubsub:                  *pubsubmutex.NewPubSub(),
		alert:                   nil,
		done:                    make(chan bool),
		cancel:                  make(chan struct{}),
	}
	pubsubmutex.RegisterTopic[*videosource.ProcessedImage](&m.pubsub, topicMonitorImages, pubsubmutex.TopicConfig{AllowDropping: true})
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

// SetMaxDetectionFps rate-limits how often decoded frames enter the async detection pipeline (0 = unlimited).
func (m *Monitor) SetMaxDetectionFps(fps int) {
	if fps < 0 {
		fps = 0
	}
	m.maxDetectionFps = fps
}

// SetDetectionOverlayTimeoutMs configures the maximum time live view waits for a frame's own detection result before publishing it unmarked (0 disables waiting).
func (m *Monitor) SetDetectionOverlayTimeoutMs(ms int) {
	if ms <= 0 {
		m.detectionOverlayTimeout = 0
	} else {
		m.detectionOverlayTimeout = time.Duration(ms) * time.Millisecond
	}
}

// GetDetectionStats returns the current async detection lane FPS and drop counters.
func (m *Monitor) GetDetectionStats() *videosource.FrameStats {
	if m == nil || m.detectionStats == nil {
		return nil
	}
	return m.detectionStats.GetFrameStats()
}

func (m *Monitor) enqueueInFlightDetection(mat *sharedmat.SharedMat, det *pendingDetection) {
	if det == nil {
		return
	}
	m.inFlightMu.Lock()
	m.inFlightDet = append(m.inFlightDet, inFlightDetection{mat: mat, det: det})
	m.inFlightMu.Unlock()
}

func (m *Monitor) completeInFlightDetection(cur *videosource.ProcessedImage) {
	if cur == nil {
		return
	}
	var matched *pendingDetection
	var skipped []*pendingDetection
	mat := cur.Original.SharedMat

	m.inFlightMu.Lock()
	for i, entry := range m.inFlightDet {
		if entry.mat == mat {
			if i > 0 {
				skipped = make([]*pendingDetection, i)
				for j := 0; j < i; j++ {
					skipped[j] = m.inFlightDet[j].det
				}
			}
			matched = entry.det
			rem := len(m.inFlightDet) - (i + 1)
			copy(m.inFlightDet, m.inFlightDet[i+1:])
			m.inFlightDet = m.inFlightDet[:rem]
			break
		}
	}
	m.inFlightMu.Unlock()

	for _, s := range skipped {
		s.complete(nil)
	}
	if matched != nil {
		matched.complete(cur)
	}
}

func (m *Monitor) clearInFlightDetections() {
	m.inFlightMu.Lock()
	pending := m.inFlightDet
	m.inFlightDet = nil
	m.inFlightMu.Unlock()
	for _, entry := range pending {
		entry.det.complete(nil)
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
		m.detectionStats.Start()
		defer m.detectionStats.Close()

		// Start sinks before launching producers so all lanes (fast path, detection, packets) can safely send immediately.
		if m.continuous != nil {
			m.continuous.Start()
		}
		if m.record != nil {
			m.record.Start()
		}
		if m.alert != nil {
			m.alert.Start()
		}

		wg := &sync.WaitGroup{}

		// Optional decoupled detection lane (non-blocking drop-oldest handoff so detection never stalls recording/live view).
		detectionEnabled := m.motion != nil && !m.motion.Skip
		var detSlot *detectionSlot
		detFeederDone := make(chan struct{})
		if detectionEnabled {
			detSlot = newDetectionSlot()
			motionInput := make(chan videosource.Image, 1)
			motionOutput := m.motion.Run(motionInput)

			tensorInput := make(chan videosource.ProcessedImage, 1)
			tensorOutput := m.tensor.Run(tensorInput)

			faceInput := make(chan videosource.ProcessedImage, 1)
			faceOutput := m.face.Run(faceInput)

			// Ensure detSlot unblocks promptly if Stop() is called while reader is blocked
			go func() {
				select {
				case <-m.cancel:
					detSlot.Cancel()
				case <-detFeederDone:
				}
			}()

			wg.Add(4)
			go func() {
				defer wg.Done()
				defer close(detFeederDone)
				defer close(motionInput)
				for {
					img, det, ok := detSlot.Take()
					if !ok {
						return
					}
					m.enqueueInFlightDetection(img.SharedMat, det)
					select {
					case <-m.cancel:
						det.complete(nil)
						img.Cleanup()
						return
					case motionInput <- *img:
					}
				}
			}()
			go motionToTensor(m.cancel, motionOutput, tensorInput, wg)
			go tensorToFace(m.cancel, tensorOutput, faceInput, wg)
			go m.processDetectionResults(faceOutput, wg)
		} else {
			close(detFeederDone)
		}

		// Audio stream forwarding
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

		// Compressed video packet fast path (when passthrough is enabled on Record or Continuous)
		needPackets := (m.record != nil && m.record.PassthroughEnabled()) ||
			(m.continuous != nil && m.continuous.PassthroughEnabled())
		if needPackets && m.reader != nil {
			pktSub := m.reader.SubscribeVideoPackets(512)
			wg.Add(1)
			go func() {
				defer wg.Done()
				if pktSub == nil {
					return
				}
				defer pktSub.Unsubscribe()
				paramsSynced := false
				audioSynced := false
				syncStreamMeta := func() {
					if !paramsSynced {
						params := m.reader.VideoStreamParams()
						if params.IsValid() {
							paramsSynced = true
							if m.record != nil {
								m.record.SetVideoStreamParams(params)
							}
							if m.continuous != nil {
								m.continuous.SetVideoStreamParams(params)
							}
						}
					}
					if !audioSynced && m.reader.HasAudio() {
						af := m.reader.AudioFormat()
						if af.IsValid() {
							audioSynced = true
							if m.record != nil {
								m.record.SetAudioFormat(af)
							}
							if m.continuous != nil {
								m.continuous.SetAudioFormat(af)
							}
						}
					}
				}
				for {
					select {
					case <-m.cancel:
						return
					case msg, ok := <-pktSub.Ch:
						if !ok {
							return
						}
						syncStreamMeta()
						if m.record != nil {
							m.record.SendVideoPacket(msg.Data)
						}
						if m.continuous != nil {
							m.continuous.SendVideoPacket(msg.Data)
						}
					}
				}
			}()
		}

		// Fast path: decoded frames go straight to delayBuffer/processResults (recording + live view)
		fastBufSize := m.bufferSize
		if fastBufSize < 16 {
			fastBufSize = 16
		}
		fastChan := make(chan fastFrame, fastBufSize)
		liveViewChan := make(chan fastFrame, 16)

		wg.Add(2)
		go m.publishLiveView(liveViewChan, wg)
		var delayBuffer *delaybuffer.Buffer[fastFrame]
		var audioDelayBuffer *delaybuffer.Buffer[delayedAudioChunk]
		if m.delayBufferDuration > 0 {
			tickMs := 5
			if m.reader.MaxOutputFps > 0 {
				tickMs = (1000 / m.reader.MaxOutputFps) / 2
				if tickMs <= 0 {
					tickMs = 1
				}
			}
			delayBuffer = delaybuffer.NewBuffer(fastChan, m.delayBufferDuration, time.Duration(tickMs)*time.Millisecond)
			audioDelayBuffer = delaybuffer.NewBuffer(audioRawChan, m.delayBufferDuration, 20*time.Millisecond)
			go m.processResults(delayBuffer.Out, audioDelayBuffer.Out, liveViewChan, wg)
		} else {
			go m.processResults(fastChan, audioRawChan, liveViewChan, wg)
		}

		readerOutput := m.reader.Start()
		m.fanOutReader(readerOutput, fastChan, detSlot)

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
				for frame := range delayBuffer.Out {
					if frame.img != nil {
						frame.img.Cleanup()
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
		m.IsStale = true
		log.Infoln("Done monitor", m.Name)
		m.pubsub.Close()
		m.doneOnce.Do(func() {
			close(m.done)
		})
	}()
}

func (m *Monitor) fanOutReader(inChan <-chan videosource.Image, fastOut chan fastFrame, detSlot *detectionSlot) {
	defer close(fastOut)
	if detSlot != nil {
		defer detSlot.Close()
	}
	var minDetInterval time.Duration
	var detTol time.Duration
	if m.maxDetectionFps > 0 {
		minDetInterval = time.Second / time.Duration(m.maxDetectionFps)
		detTol = minDetInterval / 4
		if detTol > 5*time.Millisecond {
			detTol = 5 * time.Millisecond
		}
	}
	var nextDetTime time.Time

	for {
		select {
		case <-m.cancel:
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
			var det *pendingDetection
			if detSlot != nil {
				due := minDetInterval <= 0
				if !due {
					now := time.Now()
					if nextDetTime.IsZero() {
						due = true
						nextDetTime = now.Add(minDetInterval)
					} else if !now.Add(detTol).Before(nextDetTime) {
						due = true
						nextDetTime = nextDetTime.Add(minDetInterval)
						if !nextDetTime.After(now) {
							nextDetTime = now.Add(minDetInterval)
						}
					}
				}
				if due {
					det = newPendingDetection()
					if detSlot.Offer(img.Ref(), det) {
						m.detectionStats.AddDropped()
					}
				}
			}
			proc := videosource.NewProcessedImage(img)
			select {
			case <-m.cancel:
				det.complete(nil)
				proc.Cleanup()
				go func() {
					for img := range inChan {
						img.Cleanup()
					}
				}()
				return
			case fastOut <- fastFrame{img: proc, det: det}:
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

func (m *Monitor) processDetectionResults(inChan <-chan videosource.ProcessedImage, wg *sync.WaitGroup) {
	defer wg.Done()
	defer m.clearInFlightDetections()
	for {
		select {
		case <-m.cancel:
			for img := range inChan {
				img.Cleanup()
			}
			return
		case cur, ok := <-inChan:
			if !ok {
				return
			}
			m.detectionStats.AddAccepted()
			m.completeInFlightDetection(&cur)
			if m.alert != nil {
				m.alert.Push(cur.Ref())
			}
			if m.record != nil && m.record.RecordConf != nil && m.record.RecordConf.RecordObjects && cur.HasObject() {
				m.record.Trigger()
			}
			cur.Cleanup()
		}
	}
}

func (m *Monitor) publishLiveView(liveChan <-chan fastFrame, wg *sync.WaitGroup) {
	defer wg.Done()
	timeout := m.detectionOverlayTimeout
	for {
		select {
		case <-m.cancel:
			for lf := range liveChan {
				if lf.img != nil {
					lf.img.Cleanup()
				}
			}
			return
		case lf, ok := <-liveChan:
			if !ok {
				return
			}
			if lf.img == nil {
				continue
			}
			if lf.det != nil {
				select {
				case <-lf.det.done:
					lf.det.applyTo(lf.img)
				default:
					if timeout > 0 {
						timer := time.NewTimer(timeout)
						select {
						case <-lf.det.done:
							lf.det.applyTo(lf.img)
						case <-timer.C:
						case <-m.cancel:
							timer.Stop()
							lf.img.Cleanup()
							for rem := range liveChan {
								if rem.img != nil {
									rem.img.Cleanup()
								}
							}
							return
						}
						timer.Stop()
					}
				}
			}
			if err := pubsubmutex.Publish(&m.pubsub, pubsubmutex.Message[*videosource.ProcessedImage]{Topic: topicMonitorImages, Data: lf.img}); err != nil {
				lf.img.Cleanup()
			}
		}
	}
}

func (m *Monitor) processResults(inChan <-chan fastFrame, audioChan <-chan delayedAudioChunk, liveViewChan chan fastFrame, wg *sync.WaitGroup) {
	defer close(liveViewChan)
	getMonFrameStatsSub, _ := pubsubmutex.Subscribe[any](&m.pubsub, topicGetMonitorFrameStats, m.pubsub.GetUniqueSubscriberID(), 10)
	sourceStatsSub := m.reader.GetSourceStatsSub()
	outputStatsSub := m.reader.GetOutputStatsSub()
	getMonFrameStatsCh := getMonFrameStatsSub.Ch
	sourceStatsCh := sourceStatsSub.Ch
	outputStatsCh := outputStatsSub.Ch
	staleTicker := time.NewTicker(time.Second)
	staleSec := 0
	lastTotal := 0
	processedFrames := 0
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
		case frame, ok := <-inChan:
			if !ok {
				if frame.img != nil {
					frame.img.Cleanup()
				}
				inChan = nil
				if m.reader != nil && (m.reader.GetSourceType() == videosource.IPCamSourceType || (m.frameStatsCombo.In.AcceptedTotal == 0 && processedFrames == 0)) {
					if staleSec >= m.staleTimeout {
						m.IsStale = true
					}
					continue
				}
				break ProcessLoop
			}
			cur := frame.img
			if cur == nil {
				continue
			}
			processedFrames++
			if !audioFormatSynced && m.reader != nil && m.reader.HasAudio() {
				syncAudioFormat(m.reader.AudioFormat())
			}
			if m.record != nil {
				m.record.Send(cur.Ref())
			}
			if m.continuous != nil {
				m.continuous.Send(cur.Ref())
			}
			liveFrame := fastFrame{img: cur.Ref(), det: frame.det}
			select {
			case liveViewChan <- liveFrame:
			default:
				select {
				case dropped := <-liveViewChan:
					if dropped.img != nil {
						dropped.img.Cleanup()
					}
				default:
				}
				select {
				case liveViewChan <- liveFrame:
				default:
					liveFrame.img.Cleanup()
				}
			}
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
				for frame := range inChan {
					if frame.img != nil {
						frame.img.Cleanup()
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
		if m.record != nil {
			m.record.CancelPortableTranscodes()
		}
		if m.continuous != nil {
			m.continuous.CancelPortableTranscodes()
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
