import { api, type PlayMode, type TVRef, type TVTrack } from './api';
import { HERE } from './ear';
import { correctHere, hereSong, hereNow, hereTransfer, receiveHere } from './here';
import { onSpeaker, type Flow } from './live';
import { commandTV, submitTVGroup, tvID, tvPosition } from './tv';
import { setTook } from './took';
import { lastGroup, rememberGroup } from './group';

export function checkedSpeaker(flows: Flow[], id: string) {
  const f = onSpeaker(flows, id);
  return (f?.run?.song?.track_id || f?.run?.song?.online) && (f.player?.phase === 'paused' || f.player?.phase === 'playing' && f.player.ours) ? f : null;
}

export async function sendToSpeaker(speaker: string, items: TVRef[], index: number, at: number, _mode: PlayMode, signal?: AbortSignal, startAtMS = 0) {
  if (items.some((item) => !item.id && !item.online)) throw new Error('队列里有一首歌说不清是哪首');
  setTook((await api.speakerReceive(speaker, items, index, Math.round(at), startAtMS || undefined, signal)).took);
}

/** What one output plays, ready to be moved; release pauses it once the target plays. */
export interface Taken { source: string; refs: TVRef[]; tracks?: TVTrack[]; index: number; at: number; mode: PlayMode; playing: boolean; read: number; release: (signal?: AbortSignal) => Promise<void> }

const refOf = (t: TVTrack): TVRef => (t.online ? { online: t.online, title: t.title, artist: t.artist } : { id: t.id });

/** Reads what source plays: HERE, a speaker, or a television (tv:…). */
export async function take(source: string, signal?: AbortSignal): Promise<Taken> {
  const read = Date.now();
  if (source === HERE) {
    const t = hereTransfer();
    if (!t) throw new Error('等本机开始播放后再切换');
    return { source, refs: t.items, index: t.index, at: t.position_ms, mode: t.mode, playing: true, read, release: async () => { if (!t.pauseIfCurrent()) throw new Error('本机已经换了歌，两边可能都在放'); } };
  }
  const tv = tvID(source);
  if (tv) {
    const { playback: p, items } = await api.tvSnapshot(tv, signal);
    if (!items[p.index] || p.phase === 'buffering') throw new Error('电视还没有可接续的播放');
    // tvPosition counts up to this moment, so the time the answer took is not counted twice.
    return { source, refs: items.map(refOf), tracks: items, index: p.index, at: tvPosition(p), mode: p.mode, playing: p.phase === 'playing', read: Date.now(), release: (s) => commandTV(tv, { action: 'pause', revision: p.revision, entry: p.entry }, s) };
  }
  const asked = Date.now();
  const s = await api.speakerHandoff(source, signal);
  // The server reads the position while answering: halfway between asking and the answer.
  return { source, refs: s.items, tracks: s.tracks, index: s.index, at: s.position_ms, mode: s.mode, playing: true, read: asked + (Date.now() - asked) / 2, release: (sig) => api.speakerHandoffPause(source, s.run_id, sig) };
}

const sameSong = (a?: TVRef, b?: TVRef) => !!a && !!b && (a.id ? a.id === b.id : !!a.online && a.online === b.online);

/**
 * Moves what was taken to target; the source pauses only once the target plays.
 * To HERE it must be called inside the tap that asked for it, so taken has to be read before.
 */
/** Sends the same captured queue to several Xiaomi speakers and cast/TV outputs.
 * Each destination is started independently; the source is released only after every
 * destination confirms receipt, so a partial failure never silently loses the source.
 * The source may be one of the targets — it is then reloaded with the rest, not released,
 * since pausing it would stop the very member the group just started.
 */
export async function giveToGroup(taken: Taken, targets: string[], signal: AbortSignal) {
  const unique = [...new Set(targets)].filter(Boolean);
  if (unique.length < 2) throw new Error('同步投放至少需要选择两台设备');
  const keepsSource = unique.includes(taken.source);
  const { refs, index, mode } = taken;
  if (!refs[index]) throw new Error('当前播放内容已经变化，请重新选择设备');
  const tvs = unique.map((target) => ({ target, id: tvID(target) })).filter((x) => x.id);
  const speakers = unique.filter((target) => !tvID(target));

  // Obtain one NAS-authoritative start time, then submit every protocol against it.
  // A TV/HomePod group submission returns its timestamp immediately; Xiaomi-only
  // groups obtain the same kind of timestamp from the NAS clock endpoint.
  const startAt = (await api.syncStart(signal)).start_at_ms;
  // A group starts the song from its beginning: two devices that each carry on from where the
  // source happened to be only stay together if both got that number right, and a whole second
  // of difference is audible. From 0 nobody has to agree, and the next song follows by itself.
  const at = 0;
  const scheduled = tvs.length
    ? await submitTVGroup(tvs.map((x) => x.id), { action: 'load', items: refs, index, position_ms: Math.round(at), mode, start_at_ms: startAt }, signal)
    : { startAt, done: Promise.resolve() };
  const jobs: Promise<unknown>[] = [scheduled.done];
  for (const speaker of speakers) jobs.push(sendToSpeaker(speaker, refs, index, at, mode, signal, startAt));

  const results = await Promise.allSettled(jobs);
  const failed = results.filter((result): result is PromiseRejectedResult => result.status === 'rejected');
  if (failed.length) {
    const reason = failed[0].reason;
    const message = reason instanceof Error ? reason.message : '部分设备没有成功接收播放';
    throw new Error(`${failed.length} 项设备投放未完成：${message}。原播放设备保持播放，请检查设备后重试`);
  }
  rememberGroup({ targets: unique, refs, index, mode, at: Date.now() });
  if (!keepsSource) await taken.release(signal);
}

/** Sends the group that is already playing out again with the delays as they are now, so a
 * change is heard straight away instead of from the next song. The song restarts from its
 * beginning: two renderers each told to jump to the same second land in different places. */
export async function regroup(signal?: AbortSignal) {
  const g = lastGroup();
  if (!g || !g.refs[g.index]) throw new Error('还不知道正在同步的是哪一组，新的延时从下一首起生效');
  const startAt = (await api.syncStart(signal, 1600)).start_at_ms;
  const tvs = g.targets.map((target) => tvID(target)).filter((id): id is string => !!id);
  const speakers = g.targets.filter((target) => !tvID(target));
  const jobs: Promise<unknown>[] = [];
  if (tvs.length) jobs.push(submitTVGroup(tvs, { action: 'load', items: g.refs, index: g.index, position_ms: 0, mode: g.mode, start_at_ms: startAt }, signal).then((sent) => sent.done));
  for (const speaker of speakers) jobs.push(sendToSpeaker(speaker, g.refs, g.index, 0, g.mode, signal, startAt));
  const results = await Promise.allSettled(jobs);
  const failed = results.filter((result): result is PromiseRejectedResult => result.status === 'rejected');
  if (failed.length) throw new Error(`${failed.length} 项没有重新对齐，新的延时从下一首起生效`);
  g.at = Date.now();
}

export async function give(taken: Taken, target: string, signal: AbortSignal) {
  const { refs, tracks, index, mode } = taken;
  const at = Math.max(0, taken.at + (taken.playing ? Date.now() - taken.read : 0));
  if (target === HERE) {
    if (!tracks) throw new Error('本机已经在放了');
    await receiveHere(tracks, index, at, mode, signal, () => taken.release(signal));
    const released = Date.now(), key = hereSong(hereNow())?.key;
    // Self-healing: the source now stands where it stopped; this device follows if it is far off.
    // The pause takes a moment to show there, so it is looked at a few times before giving up.
    // Only a television says whether it has stopped; a speaker is taken to have stopped where asked.
    if (key && tvID(taken.source)) void (async () => {
      for (let n = 0; n < 6 && !signal.aborted; n++) {
        const again = await take(taken.source, signal).catch(() => null);
        if (again && !again.playing) {
          if (again.index === index && sameSong(again.refs[index], refs[index])) correctHere(index, again.at + (Date.now() - released), key);
          break;
        }
        await new Promise((r) => setTimeout(r, 500));
      }
    })();
    return;
  }
  const tv = tvID(target);
  if (tv) await commandTV(tv, { action: 'load', items: refs, index, position_ms: Math.round(at), mode }, signal);
  else await sendToSpeaker(target, refs, index, at, mode, signal);
  if (!signal.aborted) await taken.release(signal);
}

/**
 * Plays another copy of the song a speaker or television is on: the rest of its list stays,
 * and it goes on from the moment it is at. The queue and position are read fresh, not kept.
 */
export async function swapOn(target: string, ref: TVRef, signal?: AbortSignal) {
  const t = await take(target, signal);
  if (!t.refs[t.index]) throw new Error('那边已经不在放这首了');
  const at = Math.round(Math.max(0, t.at + (t.playing ? Date.now() - t.read : 0)));
  const refs = t.refs.map((r, i) => (i === t.index ? ref : r));
  const tv = tvID(target);
  if (tv) await commandTV(tv, { action: 'load', items: refs, index: t.index, position_ms: at, mode: t.mode }, signal);
  else await sendToSpeaker(target, refs, t.index, at, t.mode, signal);
}
