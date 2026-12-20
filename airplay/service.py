"""NAS-side AirPlay bridge. Audio is pushed from this host to HomePod via RAOP."""
from __future__ import annotations

import asyncio
import contextlib
import logging
import os
import secrets
import signal
import time
from pathlib import Path
from urllib.parse import urlparse

from aiohttp import web
import pyatv
from pyatv.const import FeatureName, FeatureState, PairingRequirement, Protocol
from pyatv.exceptions import NotSupportedError
from pyatv.interface import MediaMetadata
from pyatv.storage.file_storage import FileStorage

HOST = os.getenv("AIRPLAY_HOST", "127.0.0.1")
PORT = int(os.getenv("AIRPLAY_PORT", "8765"))
# A pyatv scan always waits for the whole timeout; keep it short and cache the result.
SCAN_TIMEOUT = float(os.getenv("AIRPLAY_SCAN_TIMEOUT", "2"))
SCAN_TTL = float(os.getenv("AIRPLAY_SCAN_TTL", "20"))
DEVICE_TTL = float(os.getenv("AIRPLAY_DEVICE_TTL", "120"))
SAVE_INTERVAL = float(os.getenv("AIRPLAY_SAVE_INTERVAL", "300"))
STREAM_GRACE = 60.0
RAOP_PASSWORD = os.getenv("AIRPLAY_PASSWORD", "")
# Audio we already pushed is not audible yet: HomePod buffers before it starts, so the
# wall clock runs ahead of what the listener hears. Report the heard position instead.
LATENCY_MS = int(float(os.getenv("AIRPLAY_LATENCY_MS", "0")))
# Fallback for whether the bridge decodes before pushing. The app's global HomePod
# switch is sent with every load and wins; this only matters when it is missing.
TRANSCODE = os.getenv("AIRPLAY_TRANSCODE", "0").lower() in ("1", "true", "yes", "on")
STORAGE_PATH = Path(os.getenv("AIRPLAY_STORAGE", "/data/airplay/pyatv.conf"))
# Optional fixed addresses: mDNS/multicast is the first thing to break on NAS
# networks (VLAN, multiple NICs, avahi conflict). With AIRPLAY_HOSTS=ip1,ip2 the
# bridge probes those addresses directly and skips discovery entirely.
STATIC_HOSTS = [h.strip() for h in os.getenv("AIRPLAY_HOSTS", "").split(",") if h.strip()]

LOG = logging.getLogger("airplay")

LOOP: asyncio.AbstractEventLoop | None = None
STORAGE: FileStorage | None = None
DEVICES: dict[str, object] = {}
DEVICE_SEEN: dict[str, float] = {}
SESSIONS: dict[str, object] = {}
STREAMS: dict[str, asyncio.Task] = {}
STREAM_ERRORS: dict[str, str] = {}
# Explicit stream lifecycle is more reliable than stale RAOP metadata after stop/end.
STREAM_STATES: dict[str, str] = {}
STREAM_STARTED_AT: dict[str, float] = {}
# The NAS owns the stream, so it also owns the clock: RAOP publishes no reliable
# position, and the receiver's own metadata (idle/stopped) is unrelated to what we push.
STREAM_OFFSET_MS: dict[str, int] = {}
# RAOP has no pause: pausing means dropping the stream and remembering where we were.
PAUSED_MS: dict[str, int] = {}
# Cached volume. Polling HAP every 500 ms interferes with the audio buffer, so the cache
# is only refreshed when it can be trusted: when we set the volume ourselves, once when a
# stream starts, every VOLUME_EVERY seconds while that stream plays, and when the page asks
# for a fresh read (opening the volume panel). An idle speaker is never polled.
VOLUME: dict[str, int] = {}
# Setting the volume bumps this. A read that started before the change must not write its
# (already obsolete) answer back, or the slider jumps away from the value the user just set.
VOLUME_EPOCH: dict[str, int] = {}
# When the speaker was last asked, so reads can be spaced out even while they fail.
VOLUME_READ_AT: dict[str, float] = {}
VOLUME_READ_LOCKS: dict[str, asyncio.Lock] = {}
VOLUME_FOLLOW: dict[str, asyncio.Task] = {}
VOLUME_EVERY = 30.0  # seconds between reads while a stream is playing
VOLUME_GAP = 1.0  # a fresh read this soon after the last one reuses the cache
LAST_STATUS_LOG: dict[str, float] = {}
STREAM_DURATION_MS: dict[str, int] = {}
PAIRINGS: dict[tuple[str, str], object] = {}
PAIRING_PINS: dict[tuple[str, str], int] = {}
SCAN_LOCK = asyncio.Lock()
SCAN_STATS: dict[str, object] = {"configs": 0, "homepods": 0, "error": "", "at": 0.0}
SESSION_LOCKS: dict[str, asyncio.Lock] = {}
SCAN_AT = 0.0
SAVE_AT = 0.0
CONNECT_FAILS: dict[str, int] = {}
CONNECT_AFTER: dict[str, float] = {}
# 最近一次连接失败的异常原文，回给主程序，界面上能直接看到原因。
CONNECT_ERRORS: dict[str, str] = {}
# 每个设备最后一次 load 的请求体，play 在 RAOP 不支持时用它重新推流。
LAST_LOAD: dict[str, dict] = {}


def remember_volume(ident: str, value: int, epoch: int | None = None) -> int:
    """Store a volume we know is true; a read taken before a newer setting is dropped."""
    value = max(0, min(100, int(value)))
    if epoch is not None and VOLUME_EPOCH.get(ident, 0) != epoch:
        # The user changed the volume while we were asking: their value stands.
        return VOLUME.get(ident, value)
    VOLUME[ident] = value
    VOLUME_READ_AT[ident] = time.monotonic()
    return value


def volume_lock(ident: str) -> asyncio.Lock:
    return VOLUME_READ_LOCKS.setdefault(ident, asyncio.Lock())


async def read_volume(ident: str, atv, gap: float = VOLUME_GAP) -> int:
    """Ask the speaker what its volume actually is, at most once per `gap` seconds."""
    cached = VOLUME.get(ident)
    if cached is not None and time.monotonic() - VOLUME_READ_AT.get(ident, 0.0) < gap:
        return cached
    async with volume_lock(ident):
        cached = VOLUME.get(ident)
        if cached is not None and time.monotonic() - VOLUME_READ_AT.get(ident, 0.0) < gap:
            return cached
        epoch = VOLUME_EPOCH.get(ident, 0)
        try:
            value = int(atv.audio.volume)
        except (AttributeError, TypeError, ValueError) as exc:
            VOLUME_READ_AT[ident] = time.monotonic()  # do not retry on every status read
            if cached is None:
                raise RuntimeError(f"读不到这台 HomePod 的音量：{exc}") from exc
            LOG.warning("volume read failed, keeping %d: %s: %s", cached, ident, exc)
            return cached
        return remember_volume(ident, value, epoch)


async def follow_volume(ident: str) -> None:
    """Keep the cached volume honest while this device plays: now, then every 30 s.

    Cancelled with the stream, so a speaker that is not being pushed to is never asked.
    A failure is logged and skipped: reading the volume must never disturb playback.
    """
    while ident in STREAMS:
        atv = SESSIONS.get(ident)
        if atv is not None:
            try:
                await read_volume(ident, atv, gap=0)
            except Exception as exc:
                LOG.debug("volume follow failed: %s: %s", ident, exc)
        await asyncio.sleep(VOLUME_EVERY)
    if VOLUME_FOLLOW.get(ident) is asyncio.current_task():
        VOLUME_FOLLOW.pop(ident, None)


def stop_volume_follow(ident: str) -> None:
    task = VOLUME_FOLLOW.pop(ident, None)
    if task is not None and not task.done():
        task.cancel()


def identify(config) -> str:
    return str(config.identifier or config.address).lower()


def hardware(config) -> set[str]:
    """The ids the speaker's own services carry; empty when this scan only saw an address."""
    return {str(getattr(service, "identifier", "") or "").lower() for service in config.services} - {""}


def is_same_device(a, b) -> bool:
    """One speaker, however mDNS named it this time.

    mDNS sometimes reports the identifier and sometimes only the address, which made `identify` hand out
    two keys for one HomePod: it then showed up twice until the device TTL ran out.
    """
    ids_a, ids_b = hardware(a), hardware(b)
    if ids_a and ids_b:
        return bool(ids_a & ids_b)
    if str(getattr(a, "address", "")) == str(getattr(b, "address", "")):
        return True
    _, model_a = is_homepod(a)
    _, model_b = is_homepod(b)
    return model_a == model_b and str(getattr(a, "name", "")).strip().lower() == str(getattr(b, "name", "")).strip().lower()


def protocol_name(service) -> str:
    protocol = getattr(service, "protocol", None)
    return str(getattr(protocol, "name", protocol)).lower()


def is_homepod(config) -> tuple[bool, str]:
    info = getattr(config, "device_info", None)
    model = str(getattr(info, "model_str", "") or getattr(info, "raw_model", "") or "")
    name = str(getattr(config, "name", "") or "")
    # model_str normalizes HomePod, HomePod mini and HomePod (2nd generation).
    return "homepod" in (model + " " + name).lower(), model or "HomePod"


def device_payload(ident: str) -> dict:
    config = DEVICES[ident]
    _, model = is_homepod(config)
    protocols = {protocol_name(service) for service in config.services}
    return {
        "id": ident,
        "name": config.name or "HomePod",
        "model": model,
        "location": ident,
        "paired": any(bool(getattr(service, "credentials", None)) for service in config.services),
        "protocols": sorted(protocols),
    }


def known_devices() -> list[dict]:
    """Cached devices, dropping ones that have not been seen for a while."""
    now = time.monotonic()
    for ident in [i for i, seen in DEVICE_SEEN.items() if now - seen > DEVICE_TTL]:
        # A device with an open session or stream stays listed until that ends.
        if ident in SESSIONS or ident in STREAMS:
            DEVICE_SEEN[ident] = now
            continue
        DEVICES.pop(ident, None)
        DEVICE_SEEN.pop(ident, None)
    return [device_payload(ident) for ident in DEVICES]


async def save_storage(force: bool = False) -> None:
    """pyatv settings only change on pairing; do not rewrite them on every scan."""
    global SAVE_AT
    now = time.monotonic()
    if not force and now - SAVE_AT < SAVE_INTERVAL:
        return
    assert STORAGE is not None
    with contextlib.suppress(Exception):
        await STORAGE.save()
        SAVE_AT = now


async def scan_devices(force: bool = False) -> list[dict]:
    global SCAN_AT
    # Serve the cache while it is fresh; the caller polls this every few seconds.
    if not force and time.monotonic() - SCAN_AT < SCAN_TTL:
        return known_devices()
    async with SCAN_LOCK:
        # Requests that queued behind a scan share its result instead of scanning again.
        if not force and time.monotonic() - SCAN_AT < SCAN_TTL:
            return known_devices()
        assert LOOP is not None and STORAGE is not None
        try:
            if STATIC_HOSTS:
                configs = await pyatv.scan(LOOP, timeout=SCAN_TIMEOUT, storage=STORAGE, hosts=STATIC_HOSTS)
            else:
                configs = await pyatv.scan(LOOP, timeout=SCAN_TIMEOUT, storage=STORAGE)
        finally:
            # Even a failed scan counts: never hammer mDNS on a network without speakers.
            SCAN_AT = time.monotonic()
        found = 0
        for config in configs:
            homepod, _ = is_homepod(config)
            protocols = {protocol_name(service) for service in config.services}
            if not homepod or not any("raop" in name for name in protocols):
                continue
            ident = identify(config)
            # The same speaker under a new key: keep the row it already has — and the session or stream
            # hanging off that key — instead of listing one HomePod twice.
            old = next((i for i, seen in DEVICES.items() if i != ident and is_same_device(seen, config)), "")
            if old:
                # Same speaker, new address: the session still points at the old one.
                if getattr(DEVICES.get(old), "address", None) not in (None, getattr(config, "address", None)):
                    drop_session(old, "address moved")
                DEVICES[old] = config
                DEVICE_SEEN[old] = time.monotonic()
                DEVICES.pop(ident, None)
                DEVICE_SEEN.pop(ident, None)
                found += 1
                continue
            if getattr(DEVICES.get(ident), "address", None) not in (None, getattr(config, "address", None)):
                drop_session(ident, "address moved")
            DEVICES[ident] = config
            DEVICE_SEEN[ident] = time.monotonic()
            found += 1
        SCAN_STATS.update({"configs": len(configs), "homepods": found, "error": "", "at": time.time()})
        LOG.info("scan: %d config(s), %d HomePod(s), cache %d, hosts %s",
                 len(configs), found, len(DEVICES), ",".join(STATIC_HOSTS) or "mdns")
        await save_storage()
        return known_devices()


def bridge_version() -> str:
    """The version this layer was built as: ../VERSION is copied in beside the code."""
    try:
        return (Path(__file__).with_name("VERSION")).read_text(encoding="utf-8").strip() or "unknown"
    except OSError:
        return "unknown"


BRIDGE_VERSION = bridge_version()


async def diag(_request):
    """Everything needed to tell "bridge is down" from "speaker is invisible"."""
    await scan_devices(force=True)
    return web.json_response({
        "version": BRIDGE_VERSION,
        "streams": {ident: STREAM_STATES.get(ident, "") for ident in STREAMS},
        "hosts": STATIC_HOSTS,
        "mdns": not STATIC_HOSTS,
        "scan": SCAN_STATS,
        "storage": str(STORAGE_PATH),
        "devices": known_devices(),
        "connect_errors": CONNECT_ERRORS,
        "password": bool(RAOP_PASSWORD),
        "latency_ms": LATENCY_MS,
        "transcode": TRANSCODE,
    })


async def devices(_request):
    try:
        return web.json_response({"devices": await scan_devices()})
    except Exception as exc:
        LOG.exception("device scan failed")
        return web.json_response({"error": str(exc)}, status=503)


async def get_config(ident):
    cached = DEVICES.get(ident)
    # Cached configs are reused for a short while; a new HomePod or a changed
    # address forces one fresh scan instead of scanning on every request.
    await scan_devices()
    config = DEVICES.get(ident)
    if config is None:
        await scan_devices(force=True)
        config = DEVICES.get(ident) or cached
    if config is None:
        raise web.HTTPNotFound(text="HomePod not found; rescan the local network")
    return config


async def get_session(ident):
    global SCAN_AT
    lock = SESSION_LOCKS.setdefault(ident, asyncio.Lock())
    async with lock:
        atv = SESSIONS.get(ident)
        if atv is not None:
            return atv
        cooling = CONNECT_AFTER.get(ident, 0.0) - time.monotonic()
        if cooling > 0:
            reason = CONNECT_ERRORS.get(ident, "上一次连接没有成功")
            raise web.HTTPServiceUnavailable(
                text=f"HomePod 连接失败：{reason}；{int(cooling) + 1}s 后重试"
            )
        assert LOOP is not None and STORAGE is not None
        config = await get_config(ident)
        # Optional AirPlay speaker password (Home app / AirPlay access setting).
        # pyatv supports passwords on RAOP; do not log or return this value.
        if RAOP_PASSWORD:
            raop_service = config.get_service(Protocol.RAOP)
            if raop_service is not None:
                raop_service.password = RAOP_PASSWORD
        try:
            atv = await pyatv.connect(config, LOOP, storage=STORAGE)
        except Exception as exc:
            fails = CONNECT_FAILS.get(ident, 0) + 1
            CONNECT_FAILS[ident] = fails
            CONNECT_AFTER[ident] = time.monotonic() + min(2 ** fails, 30)
            detail = f"{type(exc).__name__}: {exc}"
            CONNECT_ERRORS[ident] = detail
            # The advertised address/port may have moved while sleeping; drop the cache.
            SCAN_AT = 0.0
            LOG.warning("connect to %s (%s) failed (%d in a row): %s",
                        ident, getattr(config, "address", "?"), fails, detail, exc_info=True)
            # A readable 503 beats a bare 500: the main app shows this text in its log/UI.
            raise web.HTTPServiceUnavailable(text=f"HomePod 连接失败：{detail}")
        CONNECT_FAILS.pop(ident, None)
        CONNECT_AFTER.pop(ident, None)
        CONNECT_ERRORS.pop(ident, None)
        SESSIONS[ident] = atv
        # A fresh session may be a different state entirely: drop the cached volume and
        # ask again on the next status, so a rebooted speaker cannot keep an old number.
        VOLUME.pop(ident, None)
        VOLUME_READ_AT.pop(ident, None)
        return atv


def feature_supported(atv, name: FeatureName) -> bool:
    """Do not infer controls from RAOP: use pyatv's combined protocol facade."""
    info = atv.features.get_feature(name)
    return info.state not in (FeatureState.Unsupported, FeatureState.Unavailable)


async def stream_audio(atv, url: str, content_type: str, metadata: MediaMetadata, start_ms: int = 0, transcode: bool = False):
    """Play the NAS stream either as it is or decoded to PCM first.

    Passthrough is the default: the URL goes straight to pyatv, which decodes on the
    NAS anyway (RAOP only ever carries PCM), so nothing is lost and no CPU is spent.
    Decoding through ffmpeg exists for sources pyatv's HTTP reader stalls on, and is
    forced when starting at an offset because a pass-through stream cannot seek.
    """
    if not transcode and start_ms <= 0:
        await atv.stream.stream_file(url, metadata=metadata)
        return

    seek_args = ["-ss", f"{start_ms / 1000:.3f}"] if start_ms > 0 else []
    process = await asyncio.create_subprocess_exec(
        "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", *seek_args, "-i", url,
        # -ac 2 keeps multichannel sources playable over RAOP, which is stereo only.
        # Decode only: PCM 44.1k/16/2 is what RAOP sends anyway, so this stays lossless.
        "-vn", "-ac", "2", "-ar", "44100", "-c:a", "pcm_s16le", "-f", "wav", "pipe:1",
        stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.DEVNULL,
        start_new_session=True,
    )
    try:
        if process.stdout is None:
            raise RuntimeError("ffmpeg did not expose an audio stream")
        # pyatv supports an asyncio StreamReader; MP3 is suitable for non-seekable pipes.
        await atv.stream.stream_file(process.stdout, metadata=metadata)
        code = await process.wait()
        if code != 0:
            raise RuntimeError(f"ffmpeg exited with status {code}")
    finally:
        if process.returncode is None:
            # ffmpeg owns its own session, so kill the whole group (decoder + filters).
            with contextlib.suppress(ProcessLookupError):
                os.killpg(process.pid, signal.SIGTERM)
            try:
                await asyncio.wait_for(process.wait(), timeout=3)
            except asyncio.TimeoutError:
                with contextlib.suppress(ProcessLookupError):
                    os.killpg(process.pid, signal.SIGKILL)
                await process.wait()


def drop_session(ident: str, why: str) -> None:
    """Forget a dead pyatv connection so the next load dials again.

    pyatv keeps its sockets inside the session object; once the speaker sleeps,
    changes address or reboots, every stream on that object fails. Reusing it turned
    one bad connection into "every song fails until the container restarts".
    """
    atv = SESSIONS.pop(ident, None)
    if atv is None:
        return
    LOG.info("drop session %s: %s", ident, why)
    with contextlib.suppress(Exception):
        atv.close()


async def stop_stream(ident: str):
    stop_volume_follow(ident)
    task = STREAMS.pop(ident, None)
    if task is not None:
        task.cancel()
        with contextlib.suppress(asyncio.CancelledError, Exception):
            await task
    STREAM_STATES[ident] = "stopped"
    STREAM_STARTED_AT.pop(ident, None)
    STREAM_OFFSET_MS.pop(ident, None)
    PAUSED_MS.pop(ident, None)


def stream_error_text(ident: str) -> str:
    """One readable line for the page: the exception's first line, not a traceback."""
    raw = (STREAM_ERRORS.get(ident) or "").strip()
    if not raw:
        return ""
    line = raw.splitlines()[0].strip()
    return line if len(line) <= 160 else line[:157] + "..."


def position_ms(ident: str) -> int:
    """Absolute position of the NAS-owned stream, clamped to the track length."""
    duration = STREAM_DURATION_MS.get(ident, 0)
    if ident in PAUSED_MS:
        pos = PAUSED_MS[ident]
    elif STREAM_STARTED_AT.get(ident) is not None:
        pushed = int((time.monotonic() - STREAM_STARTED_AT[ident]) * 1000) - LATENCY_MS
        pos = STREAM_OFFSET_MS.get(ident, 0) + max(pushed, 0)
    else:
        pos = STREAM_OFFSET_MS.get(ident, 0)
    if duration > 0:
        pos = min(pos, duration)
    return max(pos, 0)


async def pause_stream(ident: str) -> int:
    """RAOP cannot pause remotely: remember the position and release the speaker."""
    pos = position_ms(ident)
    PAUSED_MS[ident] = pos
    stop_volume_follow(ident)
    task = STREAMS.pop(ident, None)
    if task is not None:
        task.cancel()
        with contextlib.suppress(asyncio.CancelledError, Exception):
            await task
    STREAM_STATES[ident] = "paused"
    STREAM_STARTED_AT.pop(ident, None)
    return pos


async def begin_stream(ident, atv, body):
    """Start one NAS-owned RAOP stream. Shared by `load` and the `play` fallback."""
    url = str(body.get("url", ""))
    if not url.startswith(("http://", "https://")):
        raise web.HTTPBadRequest(text="NAS must provide a LAN-reachable HTTP(S) stream URL")
    await stop_stream(ident)
    STREAM_ERRORS.pop(ident, None)
    PAUSED_MS.pop(ident, None)
    STREAM_STATES[ident] = "buffering"
    STREAM_STARTED_AT[ident] = time.monotonic()
    duration_ms = int(body.get("duration_ms", 0) or 0)
    start_ms = int(body.get("start_ms", 0) or 0)
    if start_ms < 0 or start_ms > 24 * 60 * 60 * 1000:
        raise web.HTTPBadRequest(text="Invalid stream start offset")
    remaining_ms = max(0, duration_ms - start_ms) if duration_ms > 0 else 0
    STREAM_OFFSET_MS[ident] = start_ms
    STREAM_DURATION_MS[ident] = duration_ms
    transcode = bool(body.get("transcode", TRANSCODE))
    content_type = str(body.get("type", ""))
    metadata = MediaMetadata(
        title=str(body.get("title", "")) or None,
        artist=str(body.get("artist", "")) or None,
        album=str(body.get("album", "")) or None,
        duration=remaining_ms / 1000 if remaining_ms > 0 else None,
    )

    async def stream_file():
        task = asyncio.current_task()
        try:
            coro = stream_audio(atv, url, content_type, metadata, start_ms, transcode)
            if remaining_ms > 0:
                # Watchdog: a stream that never ends keeps /status on "playing" forever.
                await asyncio.wait_for(coro, timeout=remaining_ms / 1000 + STREAM_GRACE)
            else:
                await coro
            # stream_file returns only after the NAS-owned stream has ended.
            if STREAMS.get(ident) is task:
                STREAM_STATES[ident] = "finished"
                STREAM_STARTED_AT.pop(ident, None)
                LOG.info("stream finished: %s", ident)
        except asyncio.CancelledError:
            raise
        except asyncio.TimeoutError:
            STREAM_ERRORS[ident] = "stream did not end before its expected duration"
            STREAM_STATES[ident] = "error"
            STREAM_STARTED_AT.pop(ident, None)
            drop_session(ident, "stream watchdog fired")
            LOG.warning("stream watchdog fired: %s", ident)
        except Exception as exc:
            STREAM_ERRORS[ident] = str(exc)
            STREAM_STATES[ident] = "error"
            STREAM_STARTED_AT.pop(ident, None)
            drop_session(ident, f"stream failed: {exc}")
            LOG.warning("stream failed: %s: %s", ident, exc, exc_info=True)
            raise
        finally:
            if STREAMS.get(ident) is task:
                STREAMS.pop(ident, None)

    task = asyncio.create_task(stream_file(), name=f"homepod-stream-{ident}")
    STREAM_STATES[ident] = "active"
    task.add_done_callback(lambda done: done.exception() if not done.cancelled() else None)
    STREAMS[ident] = task
    # The speaker's own volume follows Siri and its touch controls; keep the cache honest
    # while we are pushing to it, and stop the moment this stream ends.
    stop_volume_follow(ident)
    VOLUME_FOLLOW[ident] = asyncio.create_task(follow_volume(ident), name=f"homepod-volume-{ident}")
    mode = "pcm" if transcode or start_ms > 0 else "passthrough"
    LOG.info("stream started: %s (%s %s, %.1fs, %s)", ident, mode,
             content_type or Path(urlparse(url).path).suffix or "?", remaining_ms / 1000,
             f"from {start_ms / 1000:.1f}s" if start_ms > 0 else "from start")
    LAST_LOAD[ident] = dict(body)
    return web.json_response({"ok": True})


async def command(request):
    ident, action = request.match_info["ident"], request.match_info["action"]
    body = await request.json() if request.can_read_body else {}
    # Stop cancels a NAS-owned task, so it must work even when the speaker session is broken.
    if action == "stop":
        await stop_stream(ident)
        STREAM_ERRORS.pop(ident, None)
        LOG.info("stream stopped by request: %s", ident)
        return web.json_response({"ok": True})
    try:
        atv = await get_session(ident)
        if action == "load":
            return await begin_stream(ident, atv, body)
        elif action in ("play", "pause"):
            if action == "pause":
                # RAOP has no pause verb; dropping the stream and keeping the position is
                # the only thing the speaker understands. `play` then resumes from there.
                pos = await pause_stream(ident)
                LOG.info("stream paused at %.1fs: %s", pos / 1000, ident)
                return web.json_response({"ok": True})
            if ident not in STREAMS:
                # Resume: same URL, start where we paused (or replay from the top).
                resume = PAUSED_MS.get(ident)
                base = LAST_LOAD.get(ident)
                if base and base.get("url"):
                    body = dict(base)
                    body["start_ms"] = int(resume or 0)
                    LOG.info("stream resumes at %.1fs: %s", body["start_ms"] / 1000, ident)
                    return await begin_stream(ident, atv, body)
            feature = FeatureName.Play if action == "play" else FeatureName.Pause
            if not feature_supported(atv, feature):
                raise web.HTTPNotImplemented(text=f"该 HomePod 当前协议不支持{'继续播放' if action == 'play' else '暂停'}控制")
            await getattr(atv.remote_control, action)()
        elif action == "volume":
            value = max(0, min(100, int(body.get("value", 0))))
            await atv.audio.set_volume(value)
            # Our own set is the truth until something newer is read. Bump the epoch first
            # so a read that is already in flight cannot write the old number back.
            VOLUME_EPOCH[ident] = VOLUME_EPOCH.get(ident, 0) + 1
            remember_volume(ident, value)
        elif action == "volume_read":
            # The page just opened its volume panel: answer with what the speaker says now.
            try:
                volume = await read_volume(ident, atv)
            except RuntimeError as exc:
                return web.json_response({"error": str(exc)}, status=502)
            return web.json_response({"volume": volume})
        elif action == "seek":
            raise web.HTTPNotImplemented(text="HomePod RAOP 推流不支持可靠的进度跳转")
        elif action == "status":
            stream_state = STREAM_STATES.get(ident, "")
            duration_ms = STREAM_DURATION_MS.get(ident, 0)
            if stream_state == "error":
                state = "error"
            elif stream_state == "finished":
                state = "finished"
            elif stream_state == "stopped":
                state = "stopped"
            elif stream_state == "paused":
                state = "paused"
            elif stream_state in ("buffering", "active"):
                # The NAS owns the stream, so it owns the clock. Both the position and the
                # "is it still playing" answer come from here, never from the speaker: over
                # RAOP the device reports idle metadata, which used to make the client skip
                # to the next song after a second or two.
                started = STREAM_STARTED_AT.get(ident)
                elapsed_ms = int((time.monotonic() - started) * 1000) if started is not None else 0
                # Do not claim playback before the buffer is actually audible.
                state = "playing" if elapsed_ms >= LATENCY_MS + 500 else "buffering"
            else:
                # Nothing of ours is playing: fall back to what the device reports.
                try:
                    playing = await atv.metadata.playing()
                    raw_state = str(playing.device_state).lower()
                except Exception:
                    raw_state = ""
                if "paused" in raw_state:
                    state = "paused"
                elif "playing" in raw_state:
                    state = "playing"
                else:
                    state = "stopped"
            if stream_state in ("buffering", "active", "paused", "finished"):
                pos = position_ms(ident)
                if stream_state == "finished" and duration_ms > 0:
                    pos = duration_ms
            else:
                pos = 0
            volume = VOLUME.get(ident)
            if volume is None:
                # One look so the page has a number at all. After a failure wait again
                # before retrying: an idle speaker must not be polled every 500 ms.
                if time.monotonic() - VOLUME_READ_AT.get(ident, 0.0) >= VOLUME_EVERY:
                    try:
                        volume = remember_volume(ident, int(atv.audio.volume))
                    except (AttributeError, TypeError, ValueError) as exc:
                        VOLUME_READ_AT[ident] = time.monotonic()
                        LOG.debug("volume unknown: %s: %s", ident, exc)
                        volume = -1
                else:
                    volume = -1
            if state in ("playing", "buffering"):
                # One line per 15 s: enough to see a stall in the bridge log without spam.
                last = LAST_STATUS_LOG.get(ident, 0.0)
                if time.monotonic() - last >= 15:
                    LAST_STATUS_LOG[ident] = time.monotonic()
                    LOG.info("status %s: %s %.1fs/%.1fs", ident, state, pos / 1000, duration_ms / 1000)
            payload = {
                "state": state,
                "position_ms": pos,
                "duration_ms": duration_ms,
                "volume": volume,
            }
            if state == "error":
                payload["error"] = stream_error_text(ident)
            return web.json_response(payload)
        else:
            raise web.HTTPNotFound(text="Unknown action")
        return web.json_response({"ok": True})
    except web.HTTPException:
        raise
    except NotSupportedError as exc:
        return web.json_response({"error": str(exc)}, status=501)
    except Exception as exc:
        broken = SESSIONS.pop(ident, None)
        if broken is not None:
            broken.close()
        LOG.warning("command %s/%s failed: %s", ident, action, exc, exc_info=True)
        return web.json_response({"error": str(exc)}, status=502)


async def pair_begin(request):
    """Begin optional protocol pairing; PIN entry is completed via /pair/{protocol}/finish."""
    ident, protocol_text = request.match_info["ident"], request.match_info["protocol"].lower()
    protocol = next((item for item in Protocol if item.name.lower() == protocol_text), None)
    if protocol is None:
        raise web.HTTPBadRequest(text="Unsupported protocol")
    try:
        assert LOOP is not None and STORAGE is not None
        config = await get_config(ident)
        service = config.get_service(protocol)
        if service is None:
            raise web.HTTPBadRequest(text=f"HomePod does not advertise {protocol_text}")
        if getattr(service, "credentials", None):
            return web.json_response({"paired": True, "pairing": "credentials-present"})
        if service.pairing == PairingRequirement.NotNeeded:
            return web.json_response({"paired": True, "pairing": "not-required"})
        if service.pairing == PairingRequirement.Disabled:
            raise web.HTTPConflict(text=f"{protocol_text} pairing is {service.pairing.name.lower()}")
        key = (ident, protocol_text)
        old = PAIRINGS.pop(key, None)
        if old is not None:
            await old.close()
        pairing = await pyatv.pair(config, protocol, LOOP, storage=STORAGE)
        await pairing.begin()
        PAIRINGS[key] = pairing
        if pairing.device_provides_pin:
            return web.json_response({"paired": False, "device_provides_pin": True, "pin_required": True})
        # The client-generated PIN must be entered on the HomePod before finish().
        pin = secrets.randbelow(9000) + 1000
        pairing.pin(pin)
        PAIRING_PINS[key] = pin
        return web.json_response({"paired": False, "device_provides_pin": False,
                                  "pin_required": False, "pin": pin})
    except web.HTTPException:
        raise
    except Exception as exc:
        LOG.warning("pairing begin failed for %s/%s", ident, protocol_text, exc_info=True)
        return web.json_response({"error": str(exc)}, status=502)


async def pair_finish(request):
    ident, protocol_text = request.match_info["ident"], request.match_info["protocol"].lower()
    key = (ident, protocol_text)
    pairing = PAIRINGS.get(key)
    if pairing is None:
        raise web.HTTPConflict(text="No pairing session; call /pair/begin first")
    try:
        body = await request.json() if request.can_read_body else {}
        device_provides_pin = pairing.device_provides_pin
        if device_provides_pin:
            try:
                pin = int(body["pin"])
            except (KeyError, TypeError, ValueError):
                raise web.HTTPBadRequest(text="A numeric PIN displayed by the HomePod is required")
            pairing.pin(pin)
        else:
            pin = PAIRING_PINS.get(key)
        await pairing.finish()
        success = bool(pairing.has_paired)
        await pairing.close()
        PAIRINGS.pop(key, None)
        PAIRING_PINS.pop(key, None)
        if success:
            await save_storage(force=True)
            old_session = SESSIONS.pop(ident, None)
            if old_session is not None:
                old_session.close()
        return web.json_response({"paired": success, "pin": None if device_provides_pin else pin})
    except web.HTTPException:
        raise
    except Exception as exc:
        LOG.warning("pairing finish failed for %s/%s", ident, protocol_text, exc_info=True)
        return web.json_response({"error": str(exc)}, status=502)


async def close(_app):
    for pairing in list(PAIRINGS.values()):
        with contextlib.suppress(Exception):
            await pairing.close()
    PAIRINGS.clear()
    PAIRING_PINS.clear()
    for ident in list(STREAMS):
        await stop_stream(ident)
    for atv in list(SESSIONS.values()):
        atv.close()
    SESSIONS.clear()
    SESSION_LOCKS.clear()
    if STORAGE is not None:
        with contextlib.suppress(Exception):
            await STORAGE.save()


def main():
    async def startup(_app):
        global LOOP, STORAGE
        LOOP = asyncio.get_running_loop()
        os.umask(0o077)
        STORAGE_PATH.parent.mkdir(parents=True, exist_ok=True)
        with contextlib.suppress(OSError):
            STORAGE_PATH.parent.chmod(0o700)
        STORAGE = FileStorage(str(STORAGE_PATH), LOOP)
        await STORAGE.load()
        LOG.info("airplay bridge %s listening on %s:%s (scan %.1fs, cache %.0fs)", BRIDGE_VERSION,
                 HOST, PORT, SCAN_TIMEOUT, SCAN_TTL)

    app = web.Application(client_max_size=16 * 1024)
    app.router.add_get("/devices", devices)
    app.router.add_get("/diag", diag)
    app.router.add_post("/devices/{ident}/{action}", command)
    app.router.add_post("/devices/{ident}/pair/{protocol}/begin", pair_begin)
    app.router.add_post("/devices/{ident}/pair/{protocol}/finish", pair_finish)
    app.on_startup.append(startup)
    app.on_cleanup.append(close)
    web.run_app(app, host=HOST, port=PORT)


if __name__ == "__main__":
    logging.basicConfig(
        level=os.getenv("AIRPLAY_LOG_LEVEL", "INFO").upper(),
        format="%(asctime)s %(levelname)s %(message)s",
    )
    # The main app polls /status every few hundred ms; keep those lines out of the log
    # so the real error (connect failure traceback, stream stop reason) stays visible.
    logging.getLogger("aiohttp.access").setLevel(logging.WARNING)
    logging.getLogger("aiohttp.server").setLevel(logging.WARNING)
    main()
