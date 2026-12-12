# HomePod / HomePod mini AirPlay

TrackFerry adds HomePod devices as server-driven outputs. The NAS initiates audio delivery; neither a phone nor Home Assistant is involved in playback.

## Architecture

- `airplay` is a small companion container running pyatv 0.18.0 and FFmpeg. By default the bridge passes the NAS audio URL straight to pyatv, so pyatv's own streaming path pulls and decodes it; FFmpeg is only used when the global HomePod transcode switch is on, or for formats outside RAOP's MP3/WAV/FLAC/OGG set. The NAS remains the source and sender.
- The Go cast manager discovers HomePod RAOP services through the companion HTTP endpoint.
- TrackFerry gives the companion its existing LAN stream URL. pyatv streams the HTTP(S) audio from the NAS to HomePod using RAOP.
- The companion binds only to `127.0.0.1:8765`; it is not exposed as a LAN control API. `AIRPLAY_PASSWORD` is optional and should be supplied through a private environment file if required.
- pyatv scans and connects with a persistent `FileStorage` at `/data/airplay/pyatv.conf`. Pairing credentials survive container recreation; the directory is created with owner-only permissions.
- HomePod is surfaced as `AirPlay / HomePod` in More → TV and Cast.

## Playback and controls

RAOP is the audio transport. pyatv explicitly documents that a RAOP-only connection cannot reliably execute normal remote-control commands such as Play/Pause; HomePod can expose metadata/control by combining AirPlay 2 and RAOP. The bridge therefore checks pyatv's combined feature state before issuing Play/Pause, rather than assuming every HomePod firmware exposes them. Stop cancels the NAS-owned RAOP stream task. Volume uses pyatv's audio interface. Seek is deliberately disabled in TrackFerry for this device type, and starting a track at a non-zero offset is rejected rather than silently restarting at zero. The bridge tracks its own stream lifecycle (buffering, active, finished, stopped, error), so stale receiver metadata cannot keep a finished track playing forever or undo an explicit NAS-side stop. pyatv documents an approximately two-second RAOP startup buffer; the bridge allows a short grace period before treating a stream without receiver state updates as playing.

## HomePod transcode switch (global)

Passthrough is the default: the bridge hands the TrackFerry media URL to pyatv, which streams it to the HomePod itself. That is the cheapest path and needs no local decoding, but pyatv's HTTP streaming is explicitly experimental; on some HomePod firmware FLAC playback through it stalls after roughly 40 seconds.

A single global switch fixes that without changing the default. In the cast panel (More → TV and Cast → 切换输出), HomePod entries expose **HomePod 转码**; it applies to every HomePod at once — there is no per-device toggle. It is stored server-side (`cast.transcode`) and applies immediately, restarting any active AirPlay player.

When on, the bridge decodes with FFmpeg and pushes PCM instead of a URL:

```
ffmpeg -vn -ac 2 -ar 44100 -c:a pcm_s16le -f wav pipe:1
```

- Lossless: no MP3 generation step, so no quality loss and no extra disk cache.
- Bandwidth is ~1411 kbps per stream, CPU cost on the NAS is low because it is a plain PCM conversion.
- Resuming from a pause keeps the offset (`-ss` before `-i`), so it continues where it stopped.
- For headless deployments the same default can be set at startup with `AIRPLAY_TRANSCODE=1` in the `airplay` service; the UI switch overrides it at runtime.

Leave it off unless playback actually stalls. Turning it on for every track costs LAN bandwidth for no audible gain on firmware that streams fine.

HTTP(S) streaming through pyatv RAOP is documented as basic/experimental. pyatv lists MP3, WAV, FLAC and OGG as supported file formats. The bridge passes those formats through; other formats (including AAC/M4A) are transcoded by the sidecar's FFmpeg process, without buffering the entire track to disk. This avoids depending on the main TrackFerry image's optional FFmpeg build. A LAN-reachable URL is required: the NAS-side bridge fetches the TrackFerry stream and pushes audio to HomePod, so `TRACKFERRY_URL` must not be `127.0.0.1` or `localhost`.

## Pairing and credentials

The bridge scans with persistent storage and passes the same storage to `pyatv.connect`. Saved credentials are reused. Most HomePod setups should be configured in the Home app to allow AirPlay from “Anyone on the Same Network” or the intended home members. An optional `AIRPLAY_PASSWORD` can be set if the HomePod's AirPlay access setting requires a password; it is passed only to pyatv's RAOP service and is never returned by the bridge. The bridge has low-level pairing endpoints for protocols that support PIN pairing, but HomePod has no screen for the Companion PIN flow; do not assume that generic Apple TV PIN pairing instructions apply to HomePod. If pyatv reports pairing is mandatory, confirm the exact HomePod firmware/protocol path before attempting manual pairing:

The diagnostic endpoints are `POST /devices/<device-id>/pair/<protocol>/begin` and `/finish` on `127.0.0.1:8765`. They are loopback-only and are not exposed in the TrackFerry UI. They are not a substitute for HomePod-specific pairing support. Do not publish port 8765 to the LAN or Internet.

## Compatibility status

pyatv identifies first-generation HomePod, HomePod mini and second-generation HomePod as device models, and its project documentation describes audio streaming to HomePod. Its currently published verified-device list explicitly names HomePod mini; it does not provide the same explicit hardware verification statement for every HomePod generation. Therefore this source integration includes model discovery for all three model identifiers, but first-generation and second-generation HomePod playback still require real-device verification. Control availability also varies by the protocols and firmware exposed by each speaker.

## Deployment

Both images are published and are pulled by the supplied Compose file, so the deployment directory only needs `compose.yaml`:

- `thinker91130/trackferry-airplay:1.1.14` — the main application, built from this source tree. It contains the Go-side AirPlay changes (`internal/cast/airplay.go`) and ships FFmpeg, so the "lossless to MP3" switch for speakers that cannot play FLAC is available. `linux/amd64` and `linux/arm64`.
- `thinker91130/trackferry-airplay-bridge:1.1.14` — the pyatv companion, in its own repository. FFmpeg included for format conversion. `linux/amd64` and `linux/arm64`.

Run `docker compose up -d`. The published upstream image `madrays/trackferry` does **not** contain the Go-side AirPlay changes, so pointing the service at it would silently hide HomePod from the output list. To build either image from source instead, use `build/Dockerfile.release` or `build/Dockerfile.ffmpeg` for the main application and `docker build -f build/Dockerfile.airplay -t thinker91130/trackferry-airplay-bridge:1.1.14 .` for the companion.

Both containers use host networking for Bonjour discovery; the companion's HTTP listener is loopback-only.

HomePod and NAS must be on the same LAN/VLAN, Bonjour/mDNS discovery must be allowed, and the HomePod AirPlay access setting must permit the NAS on the local network.

## 小爱音箱与 HomePod 联合播放

TrackFerry 的投放输出共用电视播放会话协议。服务端新增 `POST /api/tv/groups/commands`，可将同一条播放指令发送给 2–16 台在线输出。首次 `load` 指令由 NAS 生成统一的 `start_at_ms`（默认约 5 秒后），给各输出留出解析队列和准备媒体地址的时间。这个准备窗口只用于首次加载，不应套用到正在播放队列的下一首/上一首操作。

这是尽力而为的同步启动，不是 AirPlay 2 / 小米全屋音频那种设备时钟级同步。不同音箱的内部缓冲、解码延迟和时钟仍可能造成可听偏差。网页端已提供小爱音箱与 HomePod 的显式多选入口；设备状态仍分别上报，某一台失败不会自动停止其他设备。暂停、继续、停止等组操作可复用同一接口，但需要由前端显式提交设备 ID 列表。


## 小爱音箱与 HomePod 联合投放

播放页“切换输出”支持两种操作：点击小爱音箱或 HomePod 的设备名称，立即单独接力到该设备；点击设备右侧圆圈则加入同步组，至少选择两台后点击“确定同步投放”。网页本机和普通电视/DLNA/Chromecast 不显示圆圈，仍保留单设备切换。

同步组会读取一次当前播放队列和进度，并发起各目标的播放接力。纯 TV 输出组使用服务端统一未来启动时间；包含小爱音箱的混合组通过 NAS 同步时间戳协调小爱接力与 HomePod 投放，但设备内部缓冲仍会带来偏差，不能承诺声学级同步。只有全部目标确认接收后才暂停原播放源；部分失败时原播放源继续播放。设备音量独立，设备掉线或协议能力不足时会单独报告失败。

## 小爱音箱与 HomePod 同步投放

播放页“切换输出”中，小爱音箱和 HomePod 可通过设备行右侧的圆圈加入同步组；至少选择两台后点击“确定同步投放”。直接点击设备名称仍然是单设备投放。网页本机和普通电视不加入此设备组。

同步组由 NAS 生成统一的 `start_at_ms` 时间戳。HomePod/其他 TV 输出在完成媒体准备后等待该时间；小爱音箱在接力队列和音频流准备完成、完成必要的静音/停止步骤后等待同一时间，再请求 NAS 音频流。所有目标并行提交，只有全部目标确认接收后才暂停原播放源。TV 输出组的命令受理现在由 NAS 在同一把锁内先校验全部成员、再统一写入待执行命令；若任一设备离线或状态变化，本次组命令不会部分下发。

这属于基于 NAS 时钟的尽力同步，不是 AirPlay 2 与小爱之间的硬件时钟同步。设备缓冲、解码、网络抖动仍会造成听感偏差；当前实现不能承诺毫秒级同步。HomePod 首次接力时可通过 NAS 端 FFmpeg 按起播偏移定位音频，再以 MP3 流推送；这不代表 RAOP 播放中途支持任意 seek。若设备未能按预约时间准备完成，会尽快启动并在结果中报告失败/超时，不应把它视为严格同步成功。

## 连续播放与切歌等待

首次同步组加载的统一准备窗口已从固定 8 秒优化为 5 秒。队列已经建立后，电视/投放输出的自动曲目结束回调会直接启动下一首，不经过首次加载预约；同步组显式执行 `next` / `previous` 也不再附加 8 秒等待。小爱接管队列的 `advance` 路径同样不传入首次接力的 `StartAtUnixMS`。当前 `warm` 会在曲目播放期间预热下一首的 MP3 转码（仅适用于启用 MP3 转码的设备）；它不是所有设备都已完成的完整媒体预加载。

需要区分“没有 8 秒等待”和“多设备严格同一时刻切歌”：当前各输出仍各自根据本地播放结束状态推进队列，尚未建立跨协议的共同结束屏障。因此 A 歌结束后会立即尝试接力 B 歌，但设备之间仍可能有少量切换偏差；这不是已经完成的硬件级同步切歌。

## 跨协议连续播放的下一阶段边界

目前电视投放播放器（`internal/cast/player.go`）与小爱接管队列（`internal/takeover/queue.go`）是两套独立状态机：前者通过每台播放器的 `Finished` 状态推进，后者通过每台设备的 `Ended` 回调推进。HomePod 的 RAOP 流结束后由 AirPlay renderer 报告 `Finished`，并不会触发小爱队列的回调。因而当前的同步组只统一首次投放/显式组命令，不会自动把后续每首歌的队列状态合并成一个组会话。

要实现跨小爱与 HomePod 的协调切歌，不能简单地在每台设备的结束回调里加固定 sleep。正确的改造需要由 NAS 持有一个有生命周期的同步组会话，至少包含：

1. **唯一队列状态**：队列、当前曲目、下一首、播放模式和用户插队操作只在组会话中维护；成员设备不再各自独立决定下一首。
2. **分阶段准备**：当前曲目播放时提前解析下一首媒体，并为每个成员准备可访问的流地址；只有准备成功的成员进入本轮提交集合。临近切歌时才生成统一的未来起播时间，避免准备耗时吃掉预约窗口。
3. **统一提交与结果收敛**：同一轮切歌使用一个 generation/transition ID；各设备准备结果汇总后统一提交。迟到的旧回调必须因 generation 不匹配而丢弃，不能把队列倒退或重复推进。
4. **有限等待和掉线隔离**：组切歌设置短而有上限的准备截止时间；未就绪/掉线成员被标记为本轮失败并暂时移出活动成员，不阻塞其他设备。恢复上线后只能从组会话当前曲目重新加入，不能补播过期命令。
5. **协议适配器**：小爱、HomePod RAOP、其他 TV 输出分别负责“准备媒体、提交起播、报告状态/结束、停止本轮”的能力；不支持 seek 或可靠暂停的设备必须如实暴露能力，不用模拟成功状态。

实施顺序应先引入独立的组会话状态机和 generation 测试，再接入 HomePod/TV 输出，最后接入小爱队列。必须覆盖成员掉线、准备超时、用户手动下一首、队列插入/删除、单成员播放失败、旧结束回调迟到、组内只剩一台设备等场景。完成这些之前，不能宣称跨协议统一队列或严格同步切歌已经实现。
