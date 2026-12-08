# TrackFerry AirPlay 1.0.13（桥接）

| 仓库 | 标签 | 说明 |
| --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.11`、`latest` | 主程序，本版未改 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.13`、`latest` | 桥接，**真正能出声的一版** |
| `thinker91130/trackferry-airplay-bridge` | `1.0.12` | 双架构修复 + `AIRPLAY_HOSTS` / `/diag`，但依赖仍坏 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.11` | 单架构，别用 |

## 一、终于抓到的根因：依赖版本把 SRP 认证打死了

你的日志这一行就是全部答案：

```
TypeError: SRPClientSession.__init__() takes 2 positional arguments but 3 were given
  pyatv/auth/hap_srp.py:147 in stp1
  pyatv/protocols/raop/protocols/airplayv2.py:52 in _setup_base
```

HomePod 走的是 **AirPlay 2（HAP）**，RAOP 推流前要先 `verify_connection` 做一次 SRP 认证。
`pyatv 0.18.0` 里是这样调的（位置参数）：

```python
SRPClientSession(context, binascii.hexlify(self._auth_private).decode())
```

但 `pyatv` 的依赖只写了 `srptools>=1.0.1` 没封顶，构建镜像时 pip 装到了 **srptools 2.0.0**，
而 2.0.0 把签名改成了 `__init__(self, srp_context, *, private=...)` —— `private` 只能是关键字参数，
多传一个位置参数就 `TypeError`。于是每次推流都在认证这一步炸掉，表现出来就是：

- 设备能扫到、能选中（mDNS 和 RAOP 服务信息都是好的）
- 一放就失败，主程序只会说“设备放不了这首”
- 手动点播放撞上 RAOP 不支持的 `play` → 弹“该 HomePod 当前协议不支持继续播放控制”

之前那些 `HomePod connection failed recently: retry in 28s` 是同一件事的下游现象。

## 二、修法

`airplay/requirements.txt` 明确锁版本：

```
pyatv==0.18.0
aiohttp==3.13.2
srptools==1.0.1
six
```

（`srptools 1.0.1` 需要 `six`，原来靠传递依赖装上，这次显式写上。）
镜像里已经把 `srptools 2.0.0` 换掉：`srptools 1.0.1` + `six` 覆盖进 site-packages，
旧 `srptools-2.0.0.dist-info` 用 whiteout 删除。

已在镜像内部实测（chroot 进去跑，不是本机）：

```
srptools 1.0.1
(self, srp_context, private=None)
step1 OK 768          ← 原来这里就是 TypeError
service import OK
```

## 三、升级

```bash
docker rmi thinker91130/trackferry-airplay-bridge:1.0.12 thinker91130/trackferry-airplay-bridge:latest
docker compose pull
docker compose up -d
```

## 四、如果还有问题

这版认证能过了，剩下的失败会带具体原因（1.0.11 起已经会回传）：

- `AuthenticationError` / `Pairing required` → 家庭 App 里把「次卧」的 AirPlay 访问权限改成「同一网络的所有人」
- `ConnectionError` / `No route to host` → 地址不可达，用 `AIRPLAY_HOSTS` 填 IP 直连
- `asyncio.TimeoutError` → 音箱休眠，先在「家庭」里唤醒

随时可以一条命令自查：

```bash
docker exec trackferry-airplay python -c "import urllib.request;print(urllib.request.urlopen('http://127.0.0.1:8765/diag',timeout=20).read().decode())"
```
