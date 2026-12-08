# TrackFerry AirPlay 1.0.14（桥接）

| 仓库 | 标签 | 说明 |
| --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.11`、`latest` | 主程序，未改 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.14`、`latest` | 桥接：进度与状态改为 NAS 侧时钟 |

## 一、现象与原因

升级 1.0.13 后能出声了，但：

- 进度一直在 0:01 / 0:02 之间来回
- 放一两秒就自动切下一首

原因是 `/status` 把「播放状态和进度」交给了 HomePod 的元数据接口：

```python
playing = await atv.metadata.playing()
state = ... playing.device_state ...
position_ms = int((playing.position or 0) * 1000)
```

RAOP 这条链路没有真实的元数据通道，HomePod 回的是它自己的**空闲状态**（`stopped`）和一个几乎不动的 `position`（1~2 秒）。
主程序按自己的规则理解：

- `sawPlaying` 之后又看到 `stopped` → 认为「这首放完了」，`observe()` 里 `over = true` → 自动下一首
- 进度用那个 1~2 秒的值 → UI 就一直在 1s/2s 之间跳

也就是说：**音频是 NAS 推的，进度和结束与否不应该问音箱**。

## 二、这一版怎么改

`/status` 改成以桥接自己的推流状态为准：

1. 桥接有活动推流（`buffering` / `active`）时，`state` 直接按本地时钟判定：起播 1.5 秒内是 `buffering`，之后就是 `playing`，**完全不看** `atv.metadata.playing()`。
2. `position_ms` = `load` 时的 `start_ms` + 已推流时长，并用总时长钳制；`duration_ms` 用主程序传的真实总时长（不是剩余时长）。
3. 只有推流任务真的结束，才报 `finished`（位置停在总时长）；`stop` 才报 `stopped`；推流出错才报 `error`。
4. 没有自己的推流时（比如别人用别的 App 占了音箱），才退回读设备状态。
5. 顺带把 `/status` 里的设备调用去掉后，轮询不再受 HomePod 响应慢的影响。

本地用假设备跑过 `/status`：

```
t≈2s      {"state":"playing","position_ms":2001,"duration_ms":201900,"volume":42}
t≈30s     {"state":"playing","position_ms":30000,"duration_ms":201900,...}
finished  {"state":"finished","position_ms":201900,"duration_ms":201900,...}
```

## 三、升级

```bash
docker compose pull
docker compose up -d
```

## 四、如果还有偏差

进度条现在应该匀速走、播完才跳下一首。若出现：

- 声音正常但进度不走 → 把 `docker exec trackferry-airplay python -c "import urllib.request;print(urllib.request.urlopen('http://127.0.0.1:8765/diag',timeout=20).read())"` 的输出发我
- 播到中途断 → 桥接日志会有 `stream failed: ...` 带 ffmpeg 退出码或 pyatv 异常原文
