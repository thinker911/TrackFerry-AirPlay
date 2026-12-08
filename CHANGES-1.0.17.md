# TrackFerry AirPlay 1.0.17（主程序 + 桥接）

| 仓库 | 标签 | 说明 |
| --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.17`、`latest` | 主程序：全局 HomePod 转码开关 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.17`、`latest` | 桥接：默认透传，按开关走 PCM 无损推流 |

## 一、HomePod 默认不转码

之前的 1.0.13 起，`.flac` 会被当成 RAOP 原生格式直接交给 pyatv 的 `InternetSource`
（HTTP 分块 + 实时解码，pyatv 自己的文档也把它标为实验性路径）。实测在真实 HomePod 上
放到 40 秒左右会卡住。

现在桥接默认**透传**：把 NAS 的音频地址直接交给 pyatv，由 HomePod 自己拉流解码。
不开开关、不加参数就是这条路。

## 二、播放页新增「HomePod 转码」全局开关

位置：More → TV and Cast → 切换输出，HomePod 区域。

- **全局一个开关**，不是每台音箱一个；打开对全部 HomePod 同时生效。
- 打开 = B 方案：桥接用 FFmpeg 解码成 PCM 无损推流

  ```
  ffmpeg -vn -ac 2 -ar 44100 -c:a pcm_s16le -f wav pipe:1
  ```

  - 不经过 MP3 编码，没有二次有损，也不需要 `data/mp3` 缓存。
  - 码率约 1411 kbps/路（44.1kHz × 2ch × 16bit），局域网完全够用；NAS 侧只是 PCM 转换，CPU 很低。
  - 暂停后继续带偏移：`-ss` 放在 `-i` 之前，从停下的位置接着推。
- 打开后立即生效：服务端会重启当前的 AirPlay 播放器，不用重启容器。
- 对应 API：`PUT /api/cast/settings`，body `{"transcode": true|false}`；状态落在设置表
  `cast.transcode`，`GET /api/tv/outputs` 的 `cast` 列表里带 `transcode` / `can_transcode` 两个字段。
- 无界面场景（只要默认开）：`airplay` 服务设 `AIRPLAY_TRANSCODE=1`；页面开关运行时会覆盖它。
- `/diag` 增加 `transcode` 字段，便于确认当前模式。

不开也能用，开了只是换一条更稳的推流路径——按需打开即可。

## 三、桥接日志

起播那一行现在带模式与偏移：

```
stream started: <id> (passthrough audio/flac 201.9s offset 0ms)
stream started: <id> (pcm audio/flac 201.9s offset 12000ms)
```

出现 `passthrough` 说明还在走 pyatv 自己的拉流；出现 `pcm` 说明转码开关已生效。

## 四、其它

- 修正 `internal/cast/airplay_test.go`：偏移加载那一步补齐 `Type: "audio/mpeg"`，
  `go test ./internal/cast/... ./internal/api/...` 全绿。
- 主程序镜像内嵌前端已重新构建，转码开关随镜像一起发布（`//go:embed all:dist`）。
- `compose.yaml` 已指向 `1.0.17` / `1.0.17`，并新增 `AIRPLAY_TRANSCODE: "0"` 说明。
- 文档：`docs/airplay.md` 新增“HomePod 转码开关（全局）”，`docs/configuration.md`
  补 `AIRPLAY_TRANSCODE`、`AIRPLAY_LATENCY_MS` 两行。

## 五、升级

```sh
docker compose pull
docker compose up -d
```

主程序与桥接都要换到 `1.0.17`：只换主程序，开关能点但桥接不认识 `transcode` 字段，
仍会按透传处理。
