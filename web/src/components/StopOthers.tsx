import { useState } from 'react';
import { api } from '../api';

/** One device that is playing along with the chosen one and can be told to stop. */
export interface Extra { id: string; name: string; /** stopped through the TV/output API instead of a speaker */ output: boolean }

/**
 * Stops every other output so only the chosen one keeps playing. Mirrors and
 * synchronized groups leave other rooms running; this is the way back.
 */
export function StopOthers({ others, className = 'btn btn-quiet' }: { others: Extra[]; className?: string }) {
  const [busy, setBusy] = useState(false);
  const [left, setLeft] = useState<Extra[]>([]);
  const [error, setError] = useState('');
  const stop = async () => {
    setBusy(true); setError('');
    const failed: Extra[] = [];
    for (const d of others) {
      try {
        if (d.output) await api.tvCommand(d.id, { action: 'stop' });
        else await api.press(d.id, 'stop');
      } catch { failed.push(d); }
    }
    setLeft(failed);
    setBusy(false);
    if (failed.length) setError(`${failed.map((d) => d.name).join('、')} 没有停下，可以再点一次`);
  };
  if (!others.length && !left.length) return null;
  const pending = left.length ? left : others;
  return <>
    <button type="button" className={className} disabled={busy} onClick={() => void stop()}>
      {busy ? '正在让其它设备停下…' : `只留这台（其它 ${pending.length} 台停下）`}
    </button>
    {error && <p className="field-error" role="alert">{error}</p>}
  </>;
}
