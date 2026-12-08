# TrackFerry AirPlay 1.0.10

对应镜像（Docker Hub）：

| 仓库 | 标签 | 内容 | 架构 |
| --- | --- | --- | --- |
| `thinker91130/trackferry-airplay` | `1.0.10`、`latest` | 主程序（Go），带 HomePod / HomePod mini 支持，自带 FFmpeg | linux/amd64、linux/arm64 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.09`、`latest` | HomePod 桥接（pyatv），自带 FFmpeg 转码 | linux/amd64、linux/arm64 |
| `thinker91130/trackferry-airplay-bridge` | `1.0.08` | 桥接旧版，可回滚 | linux/amd64、linux/arm64 |

## 一、这一版做了什么

### 1. 主程序镜像终于能编译出来了

原包里 `internal/cast/airplay.go` 又写了一遍 `const AirPlay = "airplay"`，和 `internal/cast/cast.go` 常量块里的同名常量冲突：

```
internal/cast/cast.go:18:2: AirPlay redeclared in this block
	internal/cast/airplay.go:16:7: other declaration of AirPlay
```

`go build` 直接失败，主程序镜像根本构建不出来。已删掉 `airplay.go` 里那一行，常量统一由 `cast.go` 提供。改完 `go build ./...` 全包通过。

### 2. 主程序镜像带上了 FFmpeg（小爱转码）

`thinker91130/trackferry-airplay:1.0.10` 等价于 `build/Dockerfile.ffmpeg` 的产物：alpine 3.22 + ffmpeg 6.1.2 + ca-certificates + tzdata，再放入这个源码编出来的 `/trackferry`。

- 镜像里 `ffmpeg` 可用，所以音箱页可以打开“无损转 MP3”，L05B/L05C/LX05/LX06/L16A 这类放不了无损的型号能出声
- 镜像层把 `/trackferry` 换成带 AirPlay 支持的二进制，其余（env、healthcheck、`/run/trackferry` 属主 10001）保持发布镜像的做法
- `TRACKFERRY_IMAGE=ffmpeg`，位置在设置页里不能一键更新，升级靠 `docker compose pull`

### 3. compose 改成纯拉取

```yaml
trackferry:
  image: thinker91130/trackferry-airplay:1.0.10
airplay:
  image: thinker91130/trackferry-airplay-bridge:1.0.09
```

部署目录只需要一个 `compose.yaml`，不用源码、不用在 NAS 上编译。`compose.build.yaml` 仍然保留，改代码时用 `docker compose -f compose.yaml -f compose.build.yaml up -d --build` 从源码构建。

## 二、镜像实测

在本机把镜像导出后直接跑（这台机器没有 Docker，用 rootfs 直接执行验证内容）：

- `chroot <rootfs> /usr/bin/ffmpeg -version` → `ffmpeg version 6.1.2`，动态库齐全
- `chroot <rootfs> /trackferry version` → `trackferry 1.11.1 (airplay-1.0.10)`
- 二进制里能找到 `TRACKFERRY_AIRPLAY_URL`，说明 Go 侧 AirPlay 代码已经编进去
- 之前用同一份源码 + compose 的环境变量起过服务：`/healthz/live` 200，桥接日志收到 `Go-http-client/1.1` 的 `GET /devices`

## 三、桥接 1.0.09 的代码改动（原样保留）

`airplay/service.py`：

1. mDNS 扫描改「短超时（2 s）+ TTL 缓存（20 s）+ 单飞」，排队请求共用一次扫描；设备 120 s 闲置淘汰
2. `stop` 先于会话处理，断线也能停
3. 连接失败按 `2^n` 退避（上限 30 s），期间返回 503，并让设备缓存失效
4. 推流看门狗：超过「剩余时长 + 60 s」未结束判定 `error`
5. FFmpeg 用 `start_new_session` + `killpg` 收尾，新增 `-ac 2`
6. 标准 `logging`，`AIRPLAY_LOG_LEVEL` 控制
7. 凭据落盘防抖 `AIRPLAY_SAVE_INTERVAL=300`

新增环境变量：`AIRPLAY_SCAN_TIMEOUT`、`AIRPLAY_SCAN_TTL`、`AIRPLAY_DEVICE_TTL`、`AIRPLAY_SAVE_INTERVAL`、`AIRPLAY_LOG_LEVEL`。

## 四、部署

```sh
mkdir -p trackferry && cd trackferry
unzip /path/to/TrackFerry-AirPlay-1.0.10.zip
cp TrackFerry-AirPlay-1.0.10/compose.yaml .
# 改 compose.yaml 里的 TRACKFERRY_URL 为 NAS 的局域网地址
docker compose up -d
```

升级：

```sh
docker compose pull && docker compose up -d
```

`/data/airplay` 里的配对凭据继续有效；`/data` 的数据库和设置不受影响。

## 五、包内容

```
TrackFerry-AirPlay-1.0.10/
├── compose.yaml              主程序 1.0.10 + 桥接 1.0.09，纯拉取
├── compose.build.yaml        改代码时从源码构建的叠加文件
├── compose.bridge.yaml       备选：不能用 host 网络时的端口映射方案
├── internal/cast/airplay.go  删掉重复的 AirPlay 常量
├── airplay/service.py        桥接补丁主体
├── .dockerignore             白名单补 airplay/
├── docs/                     airplay / deployment / configuration 同步
├── README.md                 快速开始改为拉镜像
├── dist/amd64/trackferry     已编译好的主程序（linux/amd64）
├── dist/arm64/trackferry     已编译好的主程序（linux/arm64）
├── dist/ca-certificates.crt  发布镜像用的证书
├── CHANGES.md                本文件
└── changes.patch             相对最初上传包的 unified diff
```
