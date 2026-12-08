import { useState } from 'react';
import { api } from '../api';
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
  const load = async () => {
    try {
      const all = (await api.syncOffsets()).offsets;
      setMs(all[id] ?? 0);
    } catch { /* unknown reads as no adjustment */ } finally { setKnown(true); }
  };
  const save = async (next: number) => {
    const was = ms, want = Math.max(-limit, Math.min(limit, next));
    setMs(want); setBusy(true); setError('');
    try {
      const all = (await api.setSyncOffset(id, want)).offsets;
      setMs(all[id] ?? 0);
    } catch (e) {
      setMs(was);
      setError((e as Error).message);
    } finally { setBusy(false); }
  };
  return <>
    <button type="button" className="pick-delay" data-set={ms !== 0} aria-haspopup="dialog"
      aria-label={`${name}的同步延时：${ms} 毫秒`}
      onClick={() => { setOpen(true); if (!known) void load(); }}>
      <b>{show(ms)[0]}</b><small>{show(ms)[1]}</small>
    </button>
    {open && <Sheet title={`延时 · ${name}`} onClose={() => { if (!busy) setOpen(false); }}>
      <p className="muted">同步播放时，这台设备的声音比其它设备晚多少毫秒。正数让它等一等，负数让它提前一点；这个值会一直沿用，直到你下次手动改。改完当前这首会重排一次。</p>
      <div className="delay-now"><b>{ms > 0 ? `+${ms}` : ms}</b><small>毫秒{Math.abs(ms) >= 1000 ? `（${(Math.abs(ms) / 1000).toFixed(1)} 秒）` : ''}</small></div>
      <div className="delay-steps">
        {steps.map((s) => <button key={s} type="button" className="btn btn-quiet" disabled={busy}
          onClick={() => void save(ms + s)}>{s > 0 ? `+${s}` : s}</button>)}
      </div>
      <div className="delay-foot">
        <button type="button" className="btn btn-quiet" disabled={busy || ms === 0} onClick={() => void save(0)}>归零</button>
      </div>
      {error && <p className="field-error" role="alert">{error}</p>}
    </Sheet>}
  </>;
}
