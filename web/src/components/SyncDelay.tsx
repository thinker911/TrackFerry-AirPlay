import { useEffect, useRef, useState } from 'react';
import { api } from '../api';
import { regroup } from '../handoff';
import { lastGroup } from '../group';
import { applyMeasured, measureGroup, type Measured, type Want } from '../measure';
import { tvID } from '../tv';
import { Sheet } from './Sheet';

/** The server caps it at the same value; ten seconds covers a device that starts late. */
const limit = 10000;
const steps = [-500, -100, -50, 50, 100, 500];

/** Milliseconds read as "ms" up close, as seconds once they pass a second: the chip is narrow. */
function show(ms: number): [string, string] {
  if (Math.abs(ms) >= 1000) {
    const s = (Math.abs(ms) / 1000).toFixed(1);
    return [ms < 0 ? `-${s}` : `+${s}`, 's'];
  }
  return [ms > 0 ? `+${ms}` : ms < 0 ? `${ms}` : '延时', 'ms'];
}

/** How many milliseconds later than the rest of a synchronized group this device is heard. */
export function SyncDelay({ id, name }: { id: string; name: string }) {
  const [open, setOpen] = useState(false);
  const [ms, setMs] = useState(0);
  const [known, setKnown] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  // Several taps in a row are one adjustment: the group is only moved again once they stop,
  // otherwise every 50 ms step would restart the song.
  const settle = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; clearTimeout(settle.current); }, []);
  const load = async () => {
    try {
      const all = (await api.syncOffsets()).offsets;
      setMs(all[id] ?? 0);
    } catch { /* unknown reads as no adjustment */ } finally { setKnown(true); }
  };
  const save = async (next: number) => {
    const was = ms, want = Math.max(-limit, Math.min(limit, next));
    setMs(want); setBusy(true); setError(''); setNotice('');
    try {
      const all = (await api.setSyncOffset(id, want)).offsets;
      setMs(all[id] ?? 0);
      const group = lastGroup();
      const mine = !!group && group.targets.some((t) => t === id || tvID(t) === id);
      if (!mine) {
        setNotice('这台不在刚同步的那一组里，新的延时从它下次开播起生效');
        setBusy(false);
        return;
      }
      setNotice('正在按新延时重排这一组…');
      clearTimeout(settle.current);
      settle.current = setTimeout(() => {
        void regroup().then(() => { if (alive.current) setNotice('已按新延时从头重排'); },
          (e) => { if (alive.current) setNotice((e as Error).message); })
          .finally(() => { if (alive.current) setBusy(false); });
      }, 900);
    } catch (e) {
      setMs(was);
      setError((e as Error).message);
      setBusy(false);
    }
  };
  // 测一测: the group plays one tone each, the phone records them, the difference is
  // written back — no guessing at which device is late and by how much.
  const [stage, setStage] = useState('');
  const [results, setResults] = useState<Measured[] | null>(null);
  const measure = async () => {
    setError(''); setNotice(''); setResults(null); setBusy(true);
    try {
      const group = lastGroup();
      if (!group) throw new Error('这一页还不知道正在同步的是哪一组：先投放一次再测');
      const [cast, devs] = await Promise.all([api.castList(), api.devices()]);
      const names = new Map<string, string>();
      const airplay = new Set<string>();
      for (const d of cast.devices) { names.set(d.id, d.name); if (d.kind === 'airplay') airplay.add(d.id); }
      for (const d of devs.devices) if (!names.has(d.device_id)) names.set(d.device_id, d.name);
      const wants: Want[] = group.targets.slice(0, 4).map((target) => {
        const castID = tvID(target);
        const key = castID || target;
        return { id: key, name: names.get(key) ?? key, airplay: castID ? airplay.has(castID) : false };
      });
      const found = await measureGroup(wants, (text) => { if (alive.current) setStage(text); });
      if (alive.current) { setResults(found); setStage(''); }
    } catch (e) {
      if (alive.current) { setError((e as Error).message); setStage(''); }
    } finally { if (alive.current) setBusy(false); }
  };
  const applyResults = async () => {
    if (!results) return;
    setBusy(true); setError('');
    try {
      await applyMeasured(results);
      setNotice('已按实测差值写好，整组从头重排一次');
      setResults(null);
      clearTimeout(settle.current);
      settle.current = setTimeout(() => {
        void regroup().catch(() => {}).finally(() => { if (alive.current) setBusy(false); });
      }, 600);
    } catch (e) {
      setError((e as Error).message);
      setBusy(false);
    }
  };

  return <>
    <button type="button" className="pick-delay" data-set={ms !== 0} aria-haspopup="dialog"
      aria-label={`${name}的同步延时：${ms} 毫秒`}
      onClick={() => { setOpen(true); if (!known) void load(); }}>
      <b>{show(ms)[0]}</b><small>{show(ms)[1]}</small>
    </button>
    {open && <Sheet title={`延时 · ${name}`} onClose={() => { if (!busy) setOpen(false); }}>
      <p className="muted">同步播放时，这台设备的声音比其它设备晚多少毫秒。正数让它等一等，负数让它提前一点；这个值会一直沿用，直到你下次手动改。</p>
      <div className="delay-now"><b>{ms > 0 ? `+${ms}` : ms}</b><small>毫秒{Math.abs(ms) >= 1000 ? `（${(Math.abs(ms) / 1000).toFixed(1)} 秒）` : ''}</small></div>
      <div className="delay-steps">
        {steps.map((s) => <button key={s} type="button" className="btn btn-quiet" disabled={busy}
          onClick={() => void save(ms + s)}>{s > 0 ? `+${s}` : s}</button>)}
      </div>
      <div className="delay-foot">
        <button type="button" className="btn btn-quiet" disabled={busy || ms === 0} onClick={() => void save(0)}>归零</button>
        <button type="button" className="btn" disabled={busy} onClick={() => void measure()}>测一测（最多 4 台）</button>
      </div>
      {stage && <p className="muted" role="status">{stage}</p>}
      {results && <>
        <p className="muted">手机录了 4 秒，差值相对最先响的那台：</p>
        <ul className="measure-list">
          {results.map((r) => <li key={r.id}><b>{r.name}</b><span>{r.deltaMs === 0 ? '最先响' : `晚 ${r.deltaMs} 毫秒`}</span></li>)}
        </ul>
        <div className="delay-foot">
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void applyResults()}>写进延时</button>
          <button type="button" className="btn btn-quiet" disabled={busy} onClick={() => setResults(null)}>不写</button>
        </div>
      </>}
      {notice && <p className="muted" role="status">{notice}</p>}
      {error && <p className="field-error" role="alert">{error}</p>}
    </Sheet>}
  </>;
}
