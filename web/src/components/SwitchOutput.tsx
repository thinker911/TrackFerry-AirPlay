import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { Device } from '../api';
import { deviceTitle } from '../copy';
import { connected, HERE, lookAt } from '../ear';
import { checkedSpeaker, give, giveToGroup, take, type Taken } from '../handoff';
import { setTook, tookNote } from '../took';
import { hereName, hereSong, useHere } from '../here';
import { onSpeaker, useLive } from '../live';
import { tvID, tvTarget, useTVOutputs } from '../tv';
import { Sheet } from './Sheet';
import { StopOthers, type Extra } from './StopOthers';
import { SyncDelay } from './SyncDelay';
import { hereIcon, outputIcon, speakerIcon } from './SpeakerChip';
import { useToast } from './Toast';

export const switchIcon = <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 9.5V6.5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2h-5.5M3 13.5a6 6 0 0 1 6 6M3 17a2.5 2.5 0 0 1 2.5 2.5" /></svg>;

/** Whether source has something that can be moved to another output. */
export function useMovable(source: string) {
  const { flows } = useLive();
  const h = useHere();
  const tv = useTVOutputs().find((d) => d.online && d.id === tvID(source));
  if (source === HERE) return !!hereSong(h) && !h.waiting;
  if (tvID(source)) return !!tv && !!tv.playback.current.title && tv.playback.phase !== 'buffering' && tv.playback.phase !== 'idle';
  return !!checkedSpeaker(flows, source);
}

/** Moves what source plays to any other output: this device, a speaker or a television. */
interface Choice { id: string; name: string; icon: ReactNode; groupable: boolean; playing: boolean; output: boolean; fixed?: boolean }

export function SwitchOutput({ source, devices, className = 'foot-btn' }: { source: string; devices: Device[]; className?: string }) {
  const { flows } = useLive();
  const televisions = useTVOutputs().filter((d) => d.online);
  const movable = useMovable(source);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState('');
  const [taken, setTaken] = useState<Taken | null>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const [toast, say] = useToast();
  const op = useRef<AbortController>(undefined);
  useEffect(() => () => op.current?.abort(), []);
  // Read ahead: this device may only start playing inside the tap itself.
  useEffect(() => {
    if (!open || source === HERE) return;
    const c = new AbortController();
    take(source, c.signal).then(setTaken, (e) => { if (!c.signal.aborted) { setOpen(false); say({ tone: 'bad', text: (e as Error).message }); } });
    // The source may be paused, moved or changed while the sheet stays open: read it again.
    const again = setInterval(() => { take(source, c.signal).then(setTaken, () => {}); }, 4000);
    return () => { clearInterval(again); c.abort(); };
  }, [open, source, say]);
  if (!movable) return null;
  // The output that is making the sound can join the group as well: with two speakers, the
  // one already playing has to be a member, or there is nothing to synchronize the other to.
  const speakerSelf = connected(devices).find((d) => d.device_id === source);
  const tvSelf = televisions.find((d) => tvTarget(d.id) === source);
  const selfGroupable = !!speakerSelf || (!!tvSelf && tvSelf.kind === 'airplay');
  const self: Choice[] = selfGroupable
    ? [{ id: source, name: speakerSelf ? deviceTitle(speakerSelf) : tvSelf!.name, icon: speakerSelf ? speakerIcon : outputIcon(tvSelf!.kind), groupable: true, playing: true, output: !!tvSelf, fixed: true }]
    : [];
  // Only speakers and AirPlay / HomePods synchronize: when the page or a plain television is
  // playing there is no group to offer, since they cannot take part in it.
  const choices: Choice[] = [
    ...self,
    ...(source !== HERE ? [{ id: HERE, name: hereName, icon: hereIcon, groupable: false, playing: false, output: false }] : []),
    ...connected(devices).filter((d) => d.device_id !== source).map((d) => ({ id: d.device_id, name: deviceTitle(d), icon: speakerIcon, groupable: true, playing: onSpeaker(flows, d.device_id)?.player?.phase === 'playing', output: false })),
    ...televisions.filter((d) => tvTarget(d.id) !== source).map((d) => ({ id: tvTarget(d.id), name: d.name, icon: outputIcon(d.kind), groupable: d.kind === 'airplay', playing: d.playback.phase === 'playing', output: true })),
  ];
  // Only speakers and AirPlay / HomePods synchronize: when the page or a plain television is
  // playing there is no group to offer, since neither can take part in it.
  const canGroup = selfGroupable && choices.filter((d) => d.groupable).length > 1;
  if (!choices.length) return null;
  const blocked = (id: string) => {
    if (id === HERE) return taken ? '' : '正在读取进度…';
    return '';
  };
  const toggleSelected = (target: string) => {
    if (choices.some((d) => d.id === target && d.fixed)) return; // the playing one is always in
    setSelected((old) => old.includes(target) ? old.filter((id) => id !== target) : [...old, target]);
  };
  const move = (target: string) => {
    if (op.current) return;
    const job = op.current = new AbortController();
    const signal = job.signal;
    setBusy(target);
    setSelected([]);
    setTook();
    // Toward this device nothing may be awaited before give: the tap has to start the sound.
    const run = target === HERE ? give(taken!, target, signal) : take(source, signal).then((t) => give(t, target, signal));
    run.then(() => {
      setOpen(false);
      lookAt(target);
      const n = tookNote();
      if (n) say({ tone: 'ok', text: `已换过去${n}` });
    }, (e) => {
      if (signal.aborted) return;
      setOpen(false);
      say({ tone: 'bad', text: (e as Error).message });
    }).finally(() => {
      op.current = undefined;
      if (!signal.aborted) { setBusy(''); setTaken(null); }
    });
  };
  const moveGroup = () => {
    if (selected.length < 2 || op.current) return;
    const job = op.current = new AbortController();
    const signal = job.signal;
    const targets = [...selected];
    setBusy('group');
    setTook();
    take(source, signal).then((snapshot) => giveToGroup(snapshot, targets, signal)).then(() => {
      setOpen(false);
      setSelected([]);
      say({ tone: 'ok', text: `已向 ${targets.length} 台设备发起同步投放` });
    }, (e) => {
      if (!signal.aborted) say({ tone: 'bad', text: (e as Error).message });
    }).finally(() => {
      op.current = undefined;
      if (!signal.aborted) { setBusy(''); setTaken(null); }
    });
  };
  return <>
    <button type="button" className={className} title="切换输出" aria-label="切换输出" aria-haspopup="dialog" onClick={() => { setSelected(selfGroupable ? [source] : []); setOpen(true); }}>{switchIcon}</button>
    {open && <Sheet title="切换输出" onClose={() => { if (!busy) { setOpen(false); setTaken(null); setSelected([]); } }}>
      <div className="picks">{choices.map((d) => {
        const why = blocked(d.id);
        const rowBusy = !!busy;
        return <div className={d.groupable ? 'pick-choice pick-choice-groupable' : 'pick-choice'} key={d.id}>
          <button type="button" className="pick-main" disabled={rowBusy || !!d.fixed || !!why} aria-busy={busy === d.id || undefined} onClick={() => move(d.id)}>
            <i>{d.icon}</i><span><b>{d.name}</b>{(d.fixed || why || busy === d.id) && <small>{d.fixed ? (canGroup ? '正在放 · 已在组里' : '正在放') : busy === d.id ? '正在等它接上…' : why}</small>}</span>
            {d.playing && <em className="eq" aria-hidden="true"><u /><u /><u /></em>}
            {busy === d.id && <span className="spinner spinner-tiny" />}
          </button>
          {canGroup && d.groupable && selected.includes(d.id) && <SyncDelay id={tvID(d.id) || d.id} name={d.name} />}
          {canGroup && d.groupable && <button type="button" className="pick-select" disabled={rowBusy || !!d.fixed || !!why} aria-label={d.fixed ? `${d.name}正在放，已在同步组里` : `选择${d.name}加入同步播放`} aria-pressed={d.fixed || selected.includes(d.id)} onClick={() => toggleSelected(d.id)}><span className="pick-radio" /></button>}
        </div>;
      })}</div>
      {(() => {
        const others: Extra[] = choices.filter((d) => d.playing).map((d) => ({ id: d.id, name: d.name, output: d.output }));
        return others.length ? <div className="pick-only-foot">
          <small>另外 {others.length} 台也在放：{others.map((d) => d.name).join('、')}</small>
          <StopOthers others={others} />
        </div> : null;
      })()}
      {canGroup && <div className="pick-group-foot">
        <small>{selected.length < 2 ? '正在放的这台已在组里：再勾一台就能同步' : `已选择 ${selected.length} 台音箱 · 点「延时」可单独微调`}</small>
        <button type="button" className="btn btn-primary" disabled={!!busy || selected.length < 2} onClick={moveGroup}>{busy === 'group' ? '正在同步投放…' : selected.length < 2 ? '再选一台才能同步' : `确定同步投放（${selected.length} 台）`}</button>
      </div>}
    </Sheet>}
    {toast}
  </>;
}
