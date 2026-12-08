# TrackFerry AirPlay 1.0.11

对应镜像（Docker Hub）：

| 仓库 | 标签 | 内容 | 架构 |
| --- | --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.11`、`latest` | 主程序（Go），带 HomePod 支持，自带 FFmpeg | linux/amd64、linux/arm64 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.11`、`latest` | HomePod 桥接（pyatv），自带 FFmpeg 转码 | linux/amd64、linux/arm64 |
| `thinker91130/trackferry-airplay` | `1.0.10` | 上一版主程序，可回滚 | linux/amd64、linux/arm64 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.09` / `1.0.08` | 上一版桥接，可回滚 | linux/amd64、linux/arm64 |

## 一、这一版解决的问题：「HomePod 能搜到，但一放就失败」

现象：设备列表里有「次卧」，选中也能下发，但立刻被判「设备放不了这首」，主程序疯狂换下一首；
手动点播放，界面弹「该 HomePod 当前协议不支持继续播放控制」。

原因是两条互不相干的链路同时出问题，这一版都改掉了：

### 1. 桥接连不上 HomePod 时，主程序只会说「设备放不了这首」

`airplay/service.py` 的 `get_session()` 在 `pyatv.connect` 失败时只抛原始异常，aiohttp 回的是**空 body 的 500**，
主程序 `call()` 读不到任何文字，只能显示笼统的「设备放不了这首」——真正的异常（鉴权、地址不可达、超时）全被吞了。

现在：
- 连接异常存进 `CONNECT_ERRORS`，冷却期内统一回 **503 + 中文原因**：
  `HomePod 连接失败：AuthenticationError: ...；12s 后重试`
- 日志里同时打出设备地址和异常类型：`connect to <id> (<address>) failed (3 in a row): ...`，并带完整 traceback。
- 主程序的 `bridgeError` 保留 HTTP 状态码，503 文本原样进「原因=」，飞牛日志和播放页都能直接看到根因。

### 2. 日志被 `/status` 轮询刷满，看不到报错

主程序每 100ms 轮询一次 `/devices/<id>/status`，aiohttp 的 access 日志把 INFO 行全占了，
真正的 `connect ... failed` 被顶掉，排查时完全看不见。

现在：`aiohttp.access` / `aiohttp.server` 降到 WARNING，桥上日志只剩连接、推流、停止这些关键事件。

### 3. 「该 HomePod 当前协议不支持继续播放控制」

HomePod 是纯 RAOP，不支持远程 `play`，桥接原来直接 `501`。同时主程序 `player.go` 的 `play` 分支里

```go
fresh := p.entry == "" || state == Finished || state == Stopped
```

漏了 `Failed`（`"error"`）。歌曲一旦失败过，再按播放会走「续播」分支 → 发 `play` → 501 → 用户只能重新切输出才恢复。

现在三层都兜住：
- 主程序：`fresh` 补上 `state == Failed`，失败过就从头重播。
- 主程序：桥接回 501 时自动回退成 `startAt(...)`（重新 load 起播），不再把 501 抛给用户。
- 桥接：`play` 命中不支持、且该设备有上一次 `load` 记录时，用原 URL 直接重新推流，返回 200。

## 二、升级方式

```bash
docker compose pull
docker compose up -d
```

`compose.yaml` 已改成 `trackferry-airplay:1.0.11` + `trackferry-airplay-bridge:1.0.11`。
如果镜像拉不动，先 `docker rmi thinker91130/trackferry-airplay:1.0.11 thinker91130/trackferry-airplay-bridge:1.0.11` 再 pull。

## 三、升级后怎么定位剩余问题

如果还是放不出来，这版日志会直接告诉你是哪种：

1. **鉴权**：`HomePod 连接失败：AuthenticationError...`
   → 家庭 App → 家庭设置 → 扬声器 →「次卧」→ AirPlay 访问权限改成「同一网络的所有人」；
   或在 compose 里给桥接加 `AIRPLAY_PASSWORD`。
2. **地址不可达**：`ConnectionError / OSError: [Errno 113] No route to host`，日志里会带 `<address>`
   → 多半是 IPv6 链路本地地址或跨网段/VLAN，把 NAS 和 HomePod 放同一个二层网络，或关掉 NAS 的 IPv6。
3. **超时**：`asyncio.TimeoutError`
   → 音箱在深度休眠，先在「家庭」里点一下播放/调音量唤醒，再试。
4. **配对凭据缺失**：`AuthenticationError: Pairing required` 或 `No credentials`
   → 用 `pyatv` 重新配对，或删掉挂载目录里的 `data/airplay/*.pyatv` 凭据后重扫。
