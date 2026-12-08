import { useState, type ReactNode } from 'react';
import type { Device } from '../api';
import { deviceTitle } from '../copy';
import { connected, HERE } from '../ear';
import { handheld, hereName, hereSong, useHere } from '../here';
import { onDeck, onSpeaker, phaseText, songOf, useLive } from '../live';
import { giveToGroup, take } from '../handoff';
import { Cover } from './Cover';
import { Sheet } from './Sheet';
import { watchText } from './Speaker';
import { StopOthers, type Extra } from './StopOthers';
import { SyncDelay } from './SyncDelay';
import { useToast } from './Toast';
import { tvTarget, tvID, tvPhase, useTVOutputs } from '../tv';

export const speakerIcon = <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><rect x="6" y="2.5" width="12" height="19" rx="5" fill="none" stroke="currentColor" strokeWidth="1.6" /><path d="M9.4 6.5h5.2" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" /><circle cx="12" cy="14.5" r="2.6" fill="none" stroke="currentColor" strokeWidth="1.6" /></svg>;
export const hereIcon = handheld
  ? <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><rect x="6.5" y="2.5" width="11" height="19" rx="2.8" /><path d="M10.5 18.6h3" /></svg>
  : <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><rect x="4.5" y="5" width="15" height="10" rx="1.6" /><path d="M2.5 18.5h19" /></svg>;
export const tvIcon = <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><rect x="3" y="4" width="18" height="13" rx="2" /><path d="M8 21h8m-4-4v4" /></svg>;
export const castIcon = <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><path d="M3 9V6a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-6" /><path d="M3 13a7 7 0 0 1 7 7M3 17a3 3 0 0 1 3 3" /><circle cx="3.6" cy="20" r=".6" fill="currentColor" /></svg>;
/** A TrackFerry TV, or a DLNA / Chromecast device played on like one. */
export const outputIcon = (kind?: string) => (kind ? castIcon : tvIcon);
const allIcon = <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path d="M5 15V9M10 19V5M15 16V8M20 13.5v-3" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" /></svg>;

/** Which speaker it is about, in a word; a tap changes it. all: "" may be chosen too. */
export function SpeakerChip({ devices, value, onChange, all = false, title = '看哪台音箱', bare = '', showTitle = false, televisions = false, inline = false, group = false, say }: { devices: Device[]; /** Words on the chip instead of the chosen name. */ say?: string; value: string; onChange: (id: string) => void; all?: boolean; title?: string; /** A word without a button around it; what it says when none is chosen. */ bare?: string; /** Offer the synchronized handoff circles beside the list. */ group?: boolean; showTitle?: boolean; televisions?: boolean; inline?: boolean }) {
  const { flows, pulses } = useLive();
  const [open, setOpen] = useState(false);
  const list = connected(devices);
  const h = useHere(), mine = hereSong(h), local = value === HERE;
  const candidates = useTVOutputs();
  const tvs = televisions ? candidates.filter((item) => item.online) : [];
  const tv = tvs.find((item) => item.id === tvID(value));
  const d = list.find((x) => x.device_id === value);
  const on = (id: string) => onSpeaker(flows, id)?.player?.phase === 'playing';
  const busy = local ? h.on : tv ? tv.playback.phase === 'playing' : d ? on(d.device_id) : list.some((x) => on(x.device_id));
  const only = list.length === 1 && !value ? list[0] : null;
  const name = local ? hereName : tv ? tv.name : d ? deviceTitle(d) : only ? deviceTitle(only) : bare || '全部音箱';
  const pick = (id: string) => { onChange(id); setOpen(false); };
  // The same group handoff as the switch-output sheet: on a phone this list is the one that
  // opens, so the circles have to be here too. Shown only when something is playing somewhere.
  const [selected, setSelected] = useState<string[]>([]);
  const [grouping, setGrouping] = useState(false);
  const playingHere = local && h.on;
  const playingTV = !!tv && tv.playback.phase === 'playing';
  const deck = list.find((x) => on(x.device_id));
  const source = playingHere ? HERE : playingTV && tv ? tvTarget(tv.id) : deck ? deck.device_id : '';
  // Only speakers and AirPlay / HomePods synchronize; the page and the televisions never join.
  const sourceGroupable = (!!source && !source.startsWith('tv:') && list.some((x) => x.device_id === source))
    || (!!source && source.startsWith('tv:') && tvs.some((item) => item.kind === 'airplay' && tvTarget(item.id) === source));
  const crowd = [
    ...(sourceGroupable ? [source] : []),
    ...list.filter((x) => x.device_id !== source).map((x) => x.device_id),
    ...tvs.filter((item) => item.kind === 'airplay' && tvTarget(item.id) !== source).map((item) => tvTarget(item.id)),
  ];
  // The source has to be one of them: a page or a television playing means no group at all.
  const canGroup = group && sourceGroupable && crowd.length > 1;
  // Everything else that is making sound right now: a mirror or an old group left it playing.
  const others: Extra[] = [
    ...list.filter((x) => x.device_id !== source && on(x.device_id)).map((x) => ({ id: x.device_id, name: deviceTitle(x), output: false })),
    ...tvs.filter((t) => tvTarget(t.id) !== source && t.playback.phase === 'playing').map((t) => ({ id: t.id, name: t.name, output: true })),
  ];
  const toggle = (id: string) => {
    if (sourceGroupable && id === source) return; // the playing one is always in
    setSelected((old) => (old.includes(id) ? old.filter((x) => x !== id) : [...old, id]));
  };
  const [toast, tell] = useToast();
  const moveGroup = () => {
    if (selected.length < 2 || grouping) return;
    const c = new AbortController();
    const targets = [...selected];
    setGrouping(true);
    take(source, c.signal)
      .then((snapshot) => giveToGroup(snapshot, targets, c.signal))
      .then(() => { setSelected([]); setOpen(false); }, (error) => tell({ tone: 'bad', text: (error as Error).message }))
      .finally(() => setGrouping(false));
  };
  // offset is the device id the server keeps the delay under: the cast id, without the tv: prefix.
  const row = (key: string, label: string, groupable: boolean, main: ReactNode, offset = key, fixed = false) => {
    if (!canGroup || !groupable) return main;
    return <div className="pick-choice" key={key}>
      {main}
      {selected.includes(key) && <SyncDelay id={offset} name={label} />}
      <button type="button" className="pick-select" disabled={grouping || fixed} aria-pressed={fixed || selected.includes(key)} aria-label={fixed ? `${label}正在放，已在组里` : `选择${label}加入同步播放`} onClick={() => toggle(key)}><span className="pick-radio" /></button>
    </div>;
  };
  const options = (
    <div className="picks">
      <button type="button" aria-pressed={local} onClick={() => pick(HERE)}>
        <i>{mine ? <Cover cover={mine.cover} title={mine.title} artist={mine.artist} /> : hereIcon}</i>
        <span><b>{hereName}</b>{mine && <small>{`${h.on ? '' : '停着　'}${mine.title}`}</small>}</span>
        {h.on && <em className="eq" aria-hidden="true"><u /><u /><u /></em>}
      </button>
      {all && list.length > 1 && <button type="button" aria-pressed={!value} onClick={() => pick('')}><i>{allIcon}</i><span><b>全部音箱</b><small>{list.length} 台一起看</small></span></button>}
      {tvs.map((item) => {
        const self = item.kind === 'airplay' && tvTarget(item.id) === source;
        return row(tvTarget(item.id), item.name, item.kind === 'airplay',
          <button type="button" key={item.id} className={canGroup ? 'pick-main' : undefined} aria-pressed={tv?.id === item.id} onClick={() => pick(tvTarget(item.id))}>
            <i>{tvIcon}</i><span><b>{item.name}</b><small>{self && canGroup ? '正在放 · 已在组里' : item.playback.current.title || tvPhase[item.playback.phase]}</small></span>
            {item.playback.phase === 'playing' && <em className="eq" aria-hidden="true"><u /><u /><u /></em>}
          </button>, item.id, self);
      })}
      {list.map((x) => {
        const f = onDeck(flows, x.device_id);
        const song = f && songOf(f);
        const p = pulses[x.device_id];
        const self = x.device_id === source;
        return row(x.device_id, deviceTitle(x), true,
          <button key={x.device_id} type="button" className={canGroup ? 'pick-main' : undefined} aria-pressed={value === x.device_id || only === x} onClick={() => pick(x.device_id)}>
            <i>{song ? <Cover cover={song.cover} title={song.title ?? ''} artist={song.artist} /> : speakerIcon}</i>
            <span><b>{deviceTitle(x)}</b><small>{self && canGroup ? '正在放 · 已在组里' : song ? `${f?.player?.phase && f.player.phase !== 'playing' ? `${phaseText[f.player.phase]}　` : ''}${song.title}` : p ? watchText[p.state] : '没有在听'}</small></span>
            {on(x.device_id) && <em className="eq" aria-hidden="true"><u /><u /><u /></em>}
          </button>, x.device_id, self);
      })}
      {!!others.length && <div className="pick-only-foot">
        <small>另外 {others.length} 台也在放：{others.map((d) => d.name).join('、')}</small>
        <StopOthers others={others} />
      </div>}
      {canGroup && <div className="pick-group-foot">
        <small>{selected.length < 2 ? '正在放的这台已在组里：再勾一台就能同步' : `已选择 ${selected.length} 台音箱 · 点「延时」可单独微调`}</small>
        <button type="button" className="btn btn-primary" disabled={grouping || selected.length < 2} onClick={moveGroup}>{grouping ? '正在同步投放…' : selected.length < 2 ? '再选一台才能同步' : `确定同步投放（${selected.length} 台）`}</button>
      </div>}
    </div>
  );
  return (
    <>
      <button type="button" className={bare ? 'chip chip-bare' : 'chip glass'} onClick={() => { if (!open) setSelected(sourceGroupable ? [source] : []); setOpen(!open); }} aria-haspopup={inline ? undefined : 'dialog'} aria-expanded={open} aria-label={`${title}：${name}`}>
        {busy && !showTitle ? <em className="eq" aria-hidden="true"><u /><u /><u /></em> : local ? hereIcon : tv ? tvIcon : d || only ? speakerIcon : allIcon}
        {showTitle && <small className="chip-purpose">{title}</small>}
        <b>{say ?? name}</b>
        <svg viewBox="0 0 12 8" width="11" height="8" aria-hidden="true"><path d="M1 1.5l5 5 5-5" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" /></svg>
      </button>
      {open && inline && <div className="output-inline" role="group" aria-label={title}>{options}</div>}
      {open && !inline && (
        <Sheet title={title} onClose={() => setOpen(false)}>
          {options}
        </Sheet>
      )}
      {toast}
    </>
  );
}
