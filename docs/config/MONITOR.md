---
layout: default
title: Monitor
parent: Configuration
nav_order: 3
description: "Camera config: video source, frame rates, and which tuning files to use."
---

# Monitor (camera config)

Each camera has its own YAML file, named anything you like (for example `front-door.yaml`) and listed in [`manage.yaml`]({{ site.baseurl }}{% link config/MANAGE.md %}). It sets the video source and points to the optional files that tune detection, recording, and alerts.

{: .important }
Every camera needs a source (`url` or `filename`) and both `maxSourceFps` and `maxOutputFps` set above 0. Without them the camera doesn't start, and the log shows `No video source` or `Could not create video reader`.

## Source

| Field | Type | Required | Default | Description |
| :--- | :--- | :--- | :--- | :--- |
| `url` | string | One of `url` / `filename` | none | RTSP or HTTP stream URL, for example `rtsp://user:pass@192.168.1.20:554/stream1`. |
| `filename` | string | One of `url` / `filename` | none | Path to a video file, useful for testing. Used instead of `url` when both are set. |
| `maxSourceFps` | int | **Yes** | none | Frames per second to read from the camera. |
| `maxOutputFps` | int | **Yes** | none | Frames per second sent to recording and live view (decoupled from detection so high frame rates like `15`–`30` or `60` do not get slowed down by AI/motion processing; live view waits up to `detectionOverlayTimeoutMs` on analyzed frames unless set to `0`). |
| `maxDetectionFps` | int | No | `0` | Optional cap on frames per second sent to async motion/object/face detection (`0` = run as fast as detection can keep up without blocking recording; set `detectionOverlayTimeoutMs: 0` for zero live-view wait). Typical values are `2` to `5` when `maxOutputFps` is `15`–`60`. |
| `maxDecodeFps` | int | No | `0` | Optional cap on decoded BGR frames per second when `passthrough: true` (or `audio: true`) is active (`0` = decode every frame). Lets compressed packets record at full camera FPS (30/60 FPS) while decoding at a lower rate for detection and live view. |
| `detectionOverlayTimeoutMs` | int | No | `1000` | Maximum time (in milliseconds) live view waits for an analyzed frame's own detection result before publishing it unmarked (`0` disables waiting so live view is completely unthrottled). Bounding boxes are matched strictly to the exact frame they were detected on and are never stamped onto other frames. |
| `quality` | int | No | `100` | JPEG quality (1 to 99) for frames Scout produces. Values outside that range keep `100`. |
| `audio` | bool | No | `false` | Set to `true` to capture audio when the camera stream includes an audio track (opt-in). |
| `passthrough` | bool | No | `false` | Set to `true` to capture raw compressed video packets from the source for zero-reencode stream-copy recording (automatically enabled if set in `record.yaml` or `continuous.yaml`). |

{: .note }
When `audio: true` is enabled and the camera stream includes an audio track (for example AAC, G.711 μ-law/A-law, or Opus), Scout demuxes it over the same stream connection for live view and (when `audio: true` is also set in `record.yaml` / `continuous.yaml`) AAC audio in MP4 recordings. Cameras without an audio track continue working as video-only.

## How the FPS settings work together

Scout separates raw packet capture, YUV→BGR frame conversion, fast-path output, and async AI/motion detection so you can record at high frame rates (30–60 FPS) without wasting CPU on detection or color conversion:

```text
Camera (e.g. 30 FPS 4K H.264)
  ├─ 1. Raw compressed packets ──▶ Passthrough Record / Continuous (full camera FPS)
  ├─ 2. FFmpeg H.264/HEVC decode (keeps P/B reference frames valid)
  └─ 3. YUV→BGR24 conversion  ──▶ [maxDecodeFps] ──▶ [maxOutputFps]
                                                       ├─▶ Live View & non-passthrough recorders
                                                       └─▶ [maxDetectionFps] ──▶ Motion / Object / Face & Alerts
```

| Setting | Where it acts | Affects Passthrough Recording? | Affects Non-Passthrough Recording? | Affects Live View? | Affects Detection? |
| :--- | :--- | :---: | :---: | :---: | :---: |
| `maxSourceFps` | Source read loop pacing | Yes (file sources pace at `min(maxSourceFps, maxDecodeFps)` when `audio`/`passthrough` is on); RTSP demuxes live | Yes | Yes | Yes |
| `maxDecodeFps` | YUV→BGR24 conversion gate in FFmpeg reader | **No** (stays full camera FPS) | **Yes** (capped) | **Yes** (capped) | **Yes** (capped) |
| `maxOutputFps` | Decoded frame output rate | **No** (stays full camera FPS) | Yes | Yes | Yes |
| `maxDetectionFps` | Async non-blocking detection lane | **No** | **No** | **Overlays only** (exact-frame wait up to `detectionOverlayTimeoutMs`) | **Yes** |

### Understanding `maxDecodeFps`

When `passthrough: true` (or `audio: true`) is enabled, Scout demuxes the stream through its FFmpeg reader. Setting `maxDecodeFps` above `0` skips the expensive YUV→BGR24 color conversion (`sws_scale`), raw BGR frame copy (~6 MB per 1080p frame / ~24 MB per 4K frame), and downstream image allocation whenever frames arrive faster than `1s / maxDecodeFps`, while:

- **100% of compressed video packets and audio** still flow untouched at full camera FPS to any recorder with `passthrough: true`.
- **H.264/HEVC reference frames** are still tracked inside FFmpeg so decoded frames remain artifact-free.

{: .tip }
When setting `maxDecodeFps` above `0`, **match `maxOutputFps` to `maxDecodeFps`** (and keep `maxSourceFps >= maxDecodeFps`, e.g. slightly higher to avoid tick jitter). Setting `maxOutputFps` higher than `maxDecodeFps` gives no benefit to passthrough recording—instead, the output frame buffer repeats decoded frames to fill `maxOutputFps` (wasting live-view JPEG encoding and bandwidth) and allocates larger in-memory buffers.

{: .warning }
Only enable `maxDecodeFps` when every recorder on that camera uses `passthrough: true`. Any recorder with `passthrough: false` encodes from decoded BGR frames, so `maxDecodeFps` will also cap that recording's frame rate. In addition, `maxDecodeFps` only takes effect when `passthrough: true` or `audio: true` is active (when both are `false`, Scout uses OpenCV's `VideoCapture` and `maxDecodeFps` is ignored).

### Common setups & efficiency tips

- **Smooth 30 FPS recording + 30 FPS live view + low-CPU detection**: Set `maxSourceFps: 30`, `maxOutputFps: 30`, `maxDetectionFps: 4`–`5`, leave `maxDecodeFps: 0` (omitted), and enable `passthrough: true` in `record.yaml` / `continuous.yaml`.
- **Memory-, CPU-, and disk-efficient high-FPS NVR**: Set `maxSourceFps: 8` (or `12`), `maxDecodeFps: 4` (or `10`), `maxOutputFps: 4` (matching `maxDecodeFps`), `maxDetectionFps: 2`–`4`, `bufferSeconds: 0` (or `1`), `delayBufferMilliSeconds: 0`, and `quality: 100`. In `record.yaml` and `continuous.yaml`, set `passthrough: true` and `portableOnly: true`.
  - **RAM**: Passthrough recorders buffer compact compressed packets (KB/s) instead of raw BGR frames (tens of MB/s). Matching `maxOutputFps` to `maxDecodeFps` and keeping `bufferSeconds` at `0`–`1` and `delayBufferMilliSeconds: 0` avoids holding extra uncompressed BGR frames in memory, and keeping `quality: 100` avoids per-frame JPEG re-encoding.
  - **Disk**: `passthrough: true` + `portableOnly: true` writes a single stream-copied `_Portable` file with zero encode CPU and half the disk of saving both `_Full` and `_Portable`. Disk use then matches your camera's own bitrate and codec (H.265 or VBR H.264 with a 1–2 s keyframe interval gives small files and tight pre-roll/segment cuts).

## Stream connection (URL sources only)

| Field | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `captureTimeoutMilliSeconds` | int | `3000` | How long to wait for a frame before treating the read as failed. |
| `captureOptions` | string | none | FFmpeg capture options for OpenCV, as `key;value` pairs separated by `\|`. For example, `rtsp_transport;tcp\|err_detect;explode` forces RTSP over TCP. |
| `captureMaxFailureTolerance` | int | `10` | Consecutive failed reads before the stream is treated as disconnected. |

## Health and buffering

| Field | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `staleTimeout` | int | `20` | Seconds without new frames before the camera is considered stale and restarted. |
| `staleMaxRetry` | int | `10` | How many times to restart a stale camera before giving up. |
| `bufferSeconds` | int | `0` | Seconds of frames to buffer between processing stages, to absorb short CPU spikes. `0` turns buffering off. |
| `delayBufferMilliSeconds` | int | `0` | Hold fast-path frames and audio this many milliseconds before they reach recording and live view. |

## Tuning files

All of these are optional. Paths are relative to `.config` or absolute, and several cameras can share one file.

| Field | Points to | If omitted |
| :--- | :--- | :--- |
| `motion` | [Motion detection settings]({{ site.baseurl }}{% link config/DETECTION.md %}#motion-detection) | Motion detection runs with built-in defaults. |
| `tensor` | [Object detection settings]({{ site.baseurl }}{% link config/DETECTION.md %}#object-detection) | Object detection runs with built-in defaults. |
| `face` | [Face detection settings]({{ site.baseurl }}{% link config/DETECTION.md %}#face-detection) | Face detection runs with built-in defaults. |
| `record` | [Event recording]({{ site.baseurl }}{% link config/RECORDING_ALERTS.md %}#event-recording) | No clips are recorded. |
| `continuous` | [Continuous recording]({{ site.baseurl }}{% link config/RECORDING_ALERTS.md %}#continuous-recording) | No continuous recording. |
| `alert` | [Alerts]({{ site.baseurl }}{% link config/RECORDING_ALERTS.md %}#alerts) | No alert images or notifications. |
| `notifyRx` | [Alert recipients]({{ site.baseurl }}{% link config/NOTIFICATIONS.md %}#recipients-notify-rxyaml) | Alerts are saved but not emailed or texted. |

## Examples

### Standard (low-FPS)

```yaml
url: "rtsp://user:pass@192.168.1.20:554/stream1"
maxSourceFps: 8
maxOutputFps: 2
captureOptions: "rtsp_transport;tcp"
staleTimeout: 20
staleMaxRetry: 10
bufferSeconds: 4
tensor: tensor.yaml
record: record.yaml
alert: alert.yaml
notifyRx: notify-rx.yaml
```

### High-FPS passthrough (full camera FPS recording, 10 FPS live view, 4 FPS detection)

```yaml
url: "rtsp://user:pass@192.168.1.20:554/stream1"
maxSourceFps: 12             # >= maxDecodeFps so decoded frames are picked up promptly
maxDecodeFps: 10             # decode only 10 BGR frames/sec; passthrough records full camera FPS
maxOutputFps: 10             # match maxDecodeFps (no duplicate frames or oversized buffers)
maxDetectionFps: 4
detectionOverlayTimeoutMs: 1000
quality: 100
audio: true
passthrough: true
captureOptions: "rtsp_transport;tcp"
staleTimeout: 20
staleMaxRetry: 10
bufferSeconds: 1             # 0 or 1 keeps uncompressed BGR RAM minimal
delayBufferMilliSeconds: 0
tensor: tensor.yaml
record: record.yaml          # set passthrough: true and portableOnly: true for lowest CPU/disk
continuous: continuous.yaml
alert: alert.yaml
notifyRx: notify-rx.yaml
```

Saving this file (or any file it points to) restarts the camera with the new settings.
