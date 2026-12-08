# TrackFerry AirPlay 1.0.15（桥接）

| 仓库 | 标签 | 说明 |
| --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.11`、`latest` | 主程序，未改 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.15`、`latest` | 桥接：修暂停、修 40 秒卡顿 |

## 一、暂停：RAOP 没有这个动作

HomePod 的 `remote_control` 对 `pause` 是 unsupported，原来主程序点暂停 → 桥接 501 → 前端报错，声音还在放。

现在桥接自己实现暂停语义：

- `pause`：记下当前绝对位置（`load` 的 `start_ms` + 已推流时长），取消推流任务，释放音箱，返回 200。
  状态变为 `paused`，位置停在那一秒。
- `play`：拿上一次 `load` 的 URL，把 `start_ms` 换成暂停位置重新起播 —— 也就是「暂停 → 从原处继续」。
- `stop`：清掉暂停位置，回到曲首。

实测（假设备）：

```
play@42s   {"state":"playing","position_ms":42002,...}
pause      {"ok": true}
status     {"state":"paused","position_ms":42004,...}
resume     start_ms=42004
```

## 二、40 秒后卡顿：FLAC 走 RAOP 的 HTTP 解码

原来 `.flac` / `.ogg` 被当作「RAOP 原生格式」直接透传：桥接把 NAS 的 URL 交给 pyatv，
HomePod 侧用 pyatv 的 `InternetSource`（miniaudio + HTTP 分块）实时解码 FLAC。
这条路径在 pyatv 里是 incubating 状态，播到 30~40 秒就会因为缓冲/解码跟不上而断续。

现在**所有格式统一先转码**：ffmpeg 拉 NAS 的流 → MP3 320k → 管道喂给 pyatv 的 `StreamReader`。
RAOP 收到的是定长 MP3 帧流，解码由 pyatv 本地完成，音箱只管收 PCM。实测一段 6 秒 FLAC：

```
load 200
pipe bytes: 241416      ← ffmpeg 转码后的 MP3 管道数据
finished, position 5900ms
```

## 三、顺手削掉的干扰

- `/status` 不再每次轮询都去读 HomePod 的音量（HAP 请求每 0.5 秒一次会干扰音频缓冲），
  改为读一次缓存，只有 `volume` 指令才更新。
- `load` 时清空暂停位置，避免上一首的暂停点串到下一首。
- 播放期间每 15 秒打一行 `status <id>: playing 35.2s/201.9s`，卡顿时能直接在日志里看到停在第几秒。

## 四、升级

```bash
docker compose pull
docker compose up -d
```

## 五、还卡的话

桥接日志里找这几类：

- `stream failed: ... ffmpeg exited with status N` → 源文件/URL 取流失败
- `stream watchdog fired` → 推流没在预期时长内结束（源比标称长或被截断）
- `status ...: playing 12.0s/201.9s` 卡住不动 → 推流任务已停，看上一行有没有 `stream failed`

另外 40 秒这个时长也很像 Wi-Fi 侧的缓冲耗尽：HomePod 离路由器远、2.4G 拥挤时会这样。
如果换 MP3 之后仍然在固定时长卡，可以先用手机 AirPlay 播同一首做对照。
