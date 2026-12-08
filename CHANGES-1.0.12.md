# TrackFerry AirPlay 1.0.12（桥接）

| 仓库 | 标签 | 说明 |
| --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.11`、`latest` | 主程序，本版未改动 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.12`、`latest` | 桥接，**双架构已修好**：linux/amd64 + linux/arm64 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.11` | 上一版桥接，**只有 amd64**，arm 机器会拉取失败，别再用 |

## 一、这一版修什么

### 1. 桥接 1.0.11 少了一个架构（会导致“直接搜不到”）

1.0.11 的桥接是拿 1.0.09 的 manifest 叠层时漏了 `--platform`，结果推上去的是**单架构 amd64**。
NAS 若是 arm64（很多飞牛机型），`docker compose pull` 直接：

```
no matching manifest for linux/arm64/v8 in the manifest list entries
```

容器起不来 → `/devices` 没人应答 → 主程序输出列表为空 → 表现就是“设备突然消失”。
1.0.12 已按 `--platform linux/amd64` / `linux/arm64` 分别叠层，再用 `crane index append` 组成 manifest list，
`crane manifest` 已确认两个平台都在。

### 2. mDNS 不通时能直接按 IP 找设备

`pyatv.scan` 依赖组播；宿主机多网卡、VLAN、avahi 冲突都会让广播收不到，但设备本身是好的。
新增环境变量：

```yaml
environment:
  AIRPLAY_HOSTS: "192.168.1.15"   # 多个用逗号分隔
```

填了之后走 `pyatv.scan(hosts=[...])` 直连探测，不再依赖广播；留空则和以前一样用 mDNS。
日志会标明走哪条路：`scan: 1 config(s), 1 HomePod(s), cache 1, hosts 192.168.1.15`。

### 3. 新增 `/diag`，一条命令看完整条发现链路

```bash
curl -s http://127.0.0.1:8765/diag
```

返回：`hosts`（静态地址）、`mdns`（是否走广播）、`scan`（本次扫描到的 config 数 / HomePod 数 / 错误）、
`storage`（凭据文件路径）、`devices`（当前识别的设备）、`connect_errors`（最近一次连接失败原因）。

判断口径很简单：

- `scan.configs: 0` → 广播/地址层面就没看见设备，问题在网络，不在播放。
- `scan.configs: 1` 但 `devices: []` → 扫到了但不是 HomePod，或没有 RAOP 服务。
- `devices` 有值、`connect_errors` 有内容 → 设备在，是鉴权/地址/休眠问题，按 1.0.11 文档里那四类对号入座。

## 二、升级

```bash
docker compose pull
docker compose up -d
```

如果之前拉过坏掉的 1.0.11 桥接，先删掉本地镜像避免缓存：

```bash
docker rmi thinker91130/trackferry-airplay-bridge:1.0.11 thinker91130/trackferry-airplay-bridge:latest
```

## 三、还是搜不到时的最短路径

```bash
docker ps -a --filter name=airplay
docker logs --tail 30 trackferry-airplay
docker exec trackferry-airplay python -c "import urllib.request;print(urllib.request.urlopen('http://127.0.0.1:8765/diag',timeout=20).read().decode())"
```

第三条把 JSON 发出来即可定位。若 `scan.configs` 为 0，先在 NAS 上确认能 ping 通 HomePod，
再把该 IP 填进 `AIRPLAY_HOSTS` 重启桥接。
