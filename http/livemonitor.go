package http

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	fiber "github.com/gofiber/fiber/v2"
	websocket "github.com/gofiber/websocket/v2"
	"github.com/jonoton/go-gzip"
	"github.com/jonoton/go-ringbuffer"
	"github.com/jonoton/go-videosource"
	"github.com/jonoton/go-websockets"
)

func parseLiveMonitorParams(c *websocket.Conn) (monitorName string, width int, jpegQuality int, ok bool) {
	monitorName = c.Params("name")
	if monitorName == "" {
		if localsMonName, valid := c.Locals("monitorName").(string); valid {
			monitorName = localsMonName
		}
	}
	monitorName = strings.Clone(monitorName)
	if monitorName == "" {
		return "", 0, 0, false
	}

	widthStr := c.Query("width")
	if widthStr == "" {
		if localsWidth, valid := c.Locals("width").(string); valid {
			widthStr = localsWidth
		}
	}
	width, err := strconv.Atoi(widthStr)
	if err != nil || width <= 0 || width > 3840 {
		width = 640
	}

	qualityStr := c.Query("quality")
	if qualityStr == "" {
		if localsJpegQuality, valid := c.Locals("jpegQuality").(string); valid {
			qualityStr = localsJpegQuality
		}
	}
	jpegQuality, err = strconv.Atoi(qualityStr)
	if err != nil || jpegQuality <= 0 || jpegQuality > 100 {
		jpegQuality = 50
	}

	return monitorName, width, jpegQuality, true
}

// liveMonitor handles real-time video streaming via websocket
// @Summary Live monitor websocket
// @Description Real-time video stream via websocket.
// @Tags Monitor
// @Security ApiKeyAuth
// @Param name path string true "Monitor Name"
// @Param width query int false "Width"
// @Param quality query int false "JPEG Quality"
// @Param token query string false "Auth Token"
// @Success 101 {string} string "Switching Protocols"
// @Router /live/{name} [get]
func (h *Http) liveMonitor() func(*fiber.Ctx) error {
	return websocket.New(func(c *websocket.Conn) {
		monitorName, width, jpegQuality, ok := parseLiveMonitorParams(c)
		if !ok {
			log.Errorln("No monitor name")
			return
		}

		imagesSub := h.subscribeLiveMonitor(monitorName, width, jpegQuality)
		if imagesSub == nil {
			log.Errorln("Failed to subscribe to monitor", monitorName)
			return
		}

		websocketName := monitorName + "-" + imagesSub.ID
		log.Infoln("Websocket opened", websocketName)
		socketCtx, socketCancel := context.WithCancel(context.Background())
		sourceCtx, sourceCancel := context.WithCancel(context.Background())

		ringBuffer := ringbuffer.New[*videosource.ProcessedImage](1)
		ringBufferChan := ringBuffer.GetChan()

		go func() {
			defer sourceCancel()
			timeoutTick := time.NewTicker(time.Second * 4)
			defer timeoutTick.Stop()
			rx := 0
			var unsubOnce sync.Once
			unsubFunc := func() {
				imagesSub.Unsubscribe()
			}
			defer unsubOnce.Do(unsubFunc)
		SourceLoop:
			for {
				select {
				case <-socketCtx.Done():
					unsubOnce.Do(unsubFunc)
					break SourceLoop
				case msg, ok := <-imagesSub.Ch:
					if !ok {
						if msg.Data != nil {
							img := msg.Data
							img.Cleanup()
						}
						break SourceLoop
					}
					if msg.Data == nil {
						continue
					}
					img := msg.Data
					if socketCtx.Err() != nil {
						img.Cleanup()
						unsubOnce.Do(unsubFunc)
						break SourceLoop
					}
					rx++
					ringBuffer.Add(img)
				case <-timeoutTick.C:
					if rx == 0 {
						unsubOnce.Do(unsubFunc)
						break SourceLoop
					}
					rx = 0
				}
			}
		}()

		receive := func(msgType int, data []byte) {
			// Nothing
		}
		send := func(ctx context.Context, c *websocket.Conn) {
		SendLoop:
			for {
				select {
				case <-ctx.Done():
					break SendLoop
				case <-sourceCtx.Done():
					remainingImgs := ringBuffer.GetAll()
					needCleanup := false
					for _, img := range remainingImgs {
						if needCleanup {
							img.Cleanup()
						} else if !writeOut(c, img, width, jpegQuality) {
							// bad write so cleanup the remaining
							needCleanup = true
						}
					}
					c.Close()
					break SendLoop
				case img, ok := <-ringBufferChan:
					if !ok || img == nil {
						break SendLoop
					}
					if !writeOut(c, img, width, jpegQuality) {
						break SendLoop
					}
				}
			}
		}
		cleanup := func() {
			<-sourceCtx.Done()
			ringBuffer.Stop()
			for img := range ringBufferChan {
				img.Cleanup()
			}

			log.Infoln("Websocket closed", websocketName)
		}

		websockets.Run(socketCtx, socketCancel, c, receive, send, cleanup)
	})
}

func writeOut(c *websocket.Conn, img *videosource.ProcessedImage, width int, jpegQuality int) (ok bool) {
	if !img.Original.IsFilled() {
		img.Cleanup()
		return true
	}
	highlighted := img.HighlightedAll()
	selectedImage := highlighted.ScaleToWidth(width)
	highlighted.Cleanup()
	imgArray := selectedImage.EncodedQuality(jpegQuality)
	selectedImage.Cleanup()
	img.Cleanup()
	zipped := gzip.Encode(imgArray, nil)
	err := c.WriteMessage(websocket.BinaryMessage, zipped)
	return err == nil
}
