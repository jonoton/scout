package monitor

import (
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/jonoton/go-dir"
	pubsubmutex "github.com/jonoton/go-pubsubmutex"
	"github.com/jonoton/go-videosource"
)

const topicRecordImages = "topic-record-images"

// Record buffers ProcessedImages and writes to disk
type Record struct {
	name          string
	saveDirectory string
	RecordConf    *RecordConfig
	writer        *videosource.VideoWriter
	pubsub        pubsubmutex.PubSub
	bufferSize    int
	done          chan bool
	cancel        chan bool
	cancelOnce    sync.Once
	hourTick      *time.Ticker
}

// NewRecord creates a new Record
func NewRecord(name string, saveDirectory string, recordConf *RecordConfig, outFps int) *Record {
	if saveDirectory == "" || recordConf == nil {
		return nil
	}
	recordDir := filepath.Clean(saveDirectory+"/recordings") + string(filepath.Separator)
	os.MkdirAll(recordDir, os.ModePerm)
	codec := "mp4v"
	if len(recordConf.Codec) == 4 {
		codec = recordConf.Codec
	}
	fileType := "mp4"
	if len(recordConf.FileType) >= 3 {
		fileType = recordConf.FileType
	}
	saveFull := !recordConf.PortableOnly
	bufferSize := recordConf.BufferSeconds * outFps
	if minBuf := outFps * 2; bufferSize < minBuf {
		bufferSize = minBuf
	}
	if bufferSize < 32 {
		bufferSize = 32
	}
	writer := videosource.NewVideoWriter(name, recordDir, codec, fileType, recordConf.BufferSeconds, recordConf.MaxPreSec,
		recordConf.TimeoutSec, recordConf.MaxSec, outFps, true, true, saveFull, videosource.ActivityObject)
	if writer != nil {
		writer.SetPassthrough(recordConf.PassthroughEnabled())
		writer.SetHardwareEncode(recordConf.HardwareEncodeEnabled())
		writer.SetAsyncPortable(recordConf.AsyncPortableEnabled())
	}
	r := &Record{
		name:          name,
		saveDirectory: recordDir,
		RecordConf:    recordConf,
		writer:        writer,
		pubsub:        *pubsubmutex.NewPubSub(),
		bufferSize:    bufferSize,
		done:          make(chan bool),
		cancel:        make(chan bool),
		hourTick:      time.NewTicker(time.Hour),
	}
	pubsubmutex.RegisterTopic[*videosource.ProcessedImage](&r.pubsub, topicRecordImages, pubsubmutex.TopicConfig{AllowDropping: true})

	return r
}

// Wait until done
func (r *Record) Wait() {
	<-r.done
}

// Start the processes
func (r *Record) Start() {
	r.writer.Start()
	imageSub, _ := pubsubmutex.Subscribe[*videosource.ProcessedImage](&r.pubsub,
		topicRecordImages, r.pubsub.GetUniqueSubscriberID(), r.bufferSize)
	go func() {
		processed := false
	Loop:
		for {
			select {
			case <-r.hourTick.C:
				r.prune()
			case msg, ok := <-imageSub.Ch:
				if !ok {
					if msg.Data != nil {
						img := msg.Data
						img.Cleanup()
					}
					break Loop
				}
				if msg.Data == nil {
					continue
				}
				img := msg.Data
				processed = true
				r.process(*img)
			case <-r.cancel:
				for {
					select {
					case msg, ok := <-imageSub.Ch:
						if !ok {
							if msg.Data != nil {
								msg.Data.Cleanup()
							}
							break Loop
						}
						if msg.Data != nil {
							processed = true
							r.process(*msg.Data)
						}
					default:
						break Loop
					}
				}
			}
		}
		imageSub.Unsubscribe()
		r.hourTick.Stop()
		if processed {
			r.prune()
		}
		r.writer.Close()
		r.writer.Wait()
		r.pubsub.Close()
		close(r.done)
	}()
}

func (r *Record) process(img videosource.ProcessedImage) {
	if r.RecordConf.RecordObjects && img.HasObject() {
		r.writer.Trigger()
	}
	r.writer.Send(img)
}

func (r *Record) prune() {
	r.deleteOldRecordings()
	r.deleteWhenFull()
}

func (r *Record) deleteOldRecordings() {
	expiredFiles, _ := dir.Expired(r.saveDirectory, dir.RegexBeginsWith(r.name),
		time.Now(), time.Duration(r.RecordConf.DeleteAfterHours)*time.Hour)
	for _, fileInfo := range expiredFiles {
		fullPath := filepath.Clean(r.saveDirectory + string(filepath.Separator) + fileInfo.Name())
		err := os.Remove(fullPath)
		if err != nil {
			log.Errorln(err)
		}
	}
}

func (r *Record) deleteWhenFull() {
	dirSize, _ := dir.Size(r.saveDirectory, dir.RegexBeginsWith(r.name))
	if int(math.Ceil(dir.BytesToGigaBytes(dirSize))) > r.RecordConf.DeleteAfterGB {
		files, _ := dir.List(r.saveDirectory, dir.RegexBeginsWith(r.name))
		sort.Sort(dir.AscendingTime(files))
		for _, fileInfo := range files {
			if int(math.Ceil(dir.BytesToGigaBytes(dirSize))) <= r.RecordConf.DeleteAfterGB {
				break
			}
			dirSize -= uint64(fileInfo.Size())
			fullPath := filepath.Clean(r.saveDirectory + string(filepath.Separator) + fileInfo.Name())
			err := os.Remove(fullPath)
			if err != nil {
				log.Errorln(err)
			}
		}
	}
}

// Trigger initiates or extends event recording (non-blocking)
func (r *Record) Trigger() {
	if r == nil || r.writer == nil {
		return
	}
	r.writer.Trigger()
}

// PassthroughEnabled reports whether compressed video packet passthrough is enabled on this recorder
func (r *Record) PassthroughEnabled() bool {
	return r != nil && r.RecordConf != nil && r.RecordConf.PassthroughEnabled()
}

// SetVideoStreamParams supplies compressed video stream parameters when passthrough is enabled
func (r *Record) SetVideoStreamParams(params videosource.VideoStreamParams) {
	if r == nil || r.writer == nil || !r.RecordConf.PassthroughEnabled() {
		return
	}
	r.writer.SetVideoStreamParams(params)
}

// SendVideoPacket forwards a compressed video packet to the VideoWriter when passthrough is enabled
func (r *Record) SendVideoPacket(pkt videosource.VideoPacket) {
	if r == nil || r.writer == nil || !r.RecordConf.PassthroughEnabled() {
		return
	}
	r.writer.SendVideoPacket(pkt)
}

// SetAudioFormat sets the audio format on the underlying VideoWriter when audio recording is enabled
func (r *Record) SetAudioFormat(format videosource.AudioFormat) {
	if r == nil || r.writer == nil || !r.RecordConf.AudioEnabled() {
		return
	}
	r.writer.SetAudioFormat(format)
}

// SendAudio forwards a normalized PCM audio chunk to the VideoWriter when audio recording is enabled
func (r *Record) SendAudio(chunk videosource.AudioChunk) {
	if r == nil || r.writer == nil || !r.RecordConf.AudioEnabled() {
		return
	}
	r.writer.SendAudio(chunk)
}

// Send a processed image to buffer
func (r *Record) Send(img *videosource.ProcessedImage) {
	if err := pubsubmutex.Publish(&r.pubsub,
		pubsubmutex.Message[*videosource.ProcessedImage]{Topic: topicRecordImages, Data: img}); err != nil && img != nil {
		img.Cleanup()
	}
}

// CancelPortableTranscodes aborts any active async portable transcode and skips queued jobs
func (r *Record) CancelPortableTranscodes() {
	if r == nil || r.writer == nil {
		return
	}
	r.writer.CancelPortableTranscodes()
}

// Close notified by caller that input stream is done/closed
func (r *Record) Close() {
	r.cancelOnce.Do(func() {
		close(r.cancel)
	})
}
