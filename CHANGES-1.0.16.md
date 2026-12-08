# TrackFerry AirPlay 1.0.16（桥接）

| 仓库 | 标签 | 说明 |
| --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.11`、`latest` | 主程序，未改 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.16`、`latest` | 桥接：进度按「听到的位置」上报 |

## 一、网页进度比声音快

`/status` 之前报的是**推送时钟**：`load` 之后过了多久就报多久。但推出去的音频要先在
HomePod 缓冲，几秒后才出声，所以网页进度永远领先实际声音。

现在扣掉这段缓冲：

```
position_ms = start_ms + max(推流时长 - AIRPLAY_LATENCY_MS, 0)
```

- `AIRPLAY_LATENCY_MS` 默认 `2000`（AirPlay 缓冲的常见值），compose 里已显式写出来。
- 网页仍偏快 → 调大；已经落后于声音 → 调小。给 `airplay` 服务加环境变量后 restart 即可。
- 起播状态也跟着延后：`AIRPLAY_LATENCY_MS + 0.5s` 之后才报 `playing`，之前是 `buffering`，
  避免「界面显示在播、耳朵里还没声」。
- 暂停位置用同一套时钟计算，所以「暂停 → 继续」是从听到的地方接上。

假设备实测（默认 2s）：

```
pushed   1.0s -> buffering      0ms
pushed   2.2s -> buffering    200ms
pushed  10.0s -> playing     8000ms
pushed  42.0s -> playing    40000ms
paused        -> paused     40000ms
```

## 二、`/diag` 多了 latency 字段

```bash
docker exec trackferry-airplay python -c "import urllib.request;print(urllib.request.urlopen('http://127.0.0.1:8765/diag',timeout=20).read().decode())"
```

返回里 `latency_ms` 就是当前生效的补偿值，改完可以确认有没有吃进去。

## 三、升级

```bash
docker compose pull
docker compose up -d
```
