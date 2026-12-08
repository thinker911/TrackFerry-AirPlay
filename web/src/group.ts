import type { PlayMode, TVRef } from './api';

/** The group the page last sent out, kept so the same group can be asked to line up again
 * after a delay is changed: the server cannot know a group that is made of both speakers
 * and cast outputs, because each protocol is told separately. */
export interface SentGroup {
  targets: string[];
  refs: TVRef[];
  index: number;
  mode: PlayMode;
  at: number;
}

let sent: SentGroup | null = null;

export const rememberGroup = (group: SentGroup) => { sent = group; };
export const lastGroup = () => sent;
export const forgetGroup = () => { sent = null; };
