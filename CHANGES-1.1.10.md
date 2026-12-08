# 1.1.10：底栏跟随此刻（补上漏掉的一处）

1.1.9 只改了底栏的回落规则，但「这台在不在放」本身在 `useOutputs` 里也是这么写的：

```ts
playing: !!c.title && x.playback.phase === 'playing'
```

HomePod 走 AirPlay 不上报曲名，于是它在输出列表里既没有 `song` 也没有 `playing`，底栏两条规则都跳过了它，仍然退回本机。

现在：

```ts
playing: x.playback.phase === 'playing'
```

曲名只用来显示歌名，不参与「在不在放」的判断。影响：

- 底栏跟随此刻，显示「次卧 / 正在放」，暂停与下一首作用在这台；
- 「另外 N 台也在放」的提示也会正确包含这类设备；
- 后端无改动。

升级：镜像 `thinker91130/trackferry-airplay:1.1.10`、`thinker91130/trackferry-airplay-bridge:1.1.10`，amd64 / arm64，`latest` 同指。
