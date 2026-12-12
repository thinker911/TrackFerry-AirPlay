// A wide screen scrolls the page column (`.shell > .content`), not the document, so that the bottom
// bar sits below the rows instead of over them — a bar over moving rows is what a television kept a
// stale copy of. A phone still scrolls the document, as its address bar collapses on scroll. Anything
// that reads or moves the scroll position goes through here.

const wide = () => matchMedia('(min-width: 761px)').matches;

/** The box that scrolls, or null when the document does. */
export function scroller(): HTMLElement | null {
  return wide() ? document.querySelector<HTMLElement>('.shell > .content') : null;
}

/** How far the page is scrolled. */
export function scrollAt(): number {
  return scroller()?.scrollTop ?? window.scrollY;
}

/** Back to the top, optionally gliding. */
export function scrollHome(smooth = false): void {
  const box = scroller();
  const behavior: ScrollBehavior = smooth ? 'smooth' : 'auto';
  if (box) { if (box.scrollTop > 0) box.scrollTo({ top: 0, behavior }); }
  else window.scrollTo({ top: 0, behavior });
}

/** Move by a number of pixels; a negative one goes up. */
export function scrollBy(delta: number): void {
  const box = scroller();
  if (box) box.scrollTo({ top: Math.max(0, box.scrollTop + delta) });
  else window.scrollTo({ top: Math.max(0, window.scrollY + delta) });
}

/** What counts as on screen: the column's own box, or the window's when the document scrolls. */
export function scrollBox(): { top: number; height: number; at: number; total: number } {
  const box = scroller();
  if (!box) return { top: 0, height: innerHeight, at: window.scrollY, total: document.documentElement.scrollHeight };
  return { top: box.getBoundingClientRect().top, height: box.clientHeight, at: box.scrollTop, total: box.scrollHeight };
}

/** Scroll events of whichever box scrolls. Captured, because they do not bubble out of the column. */
export function onScroll(f: () => void): () => void {
  const options: AddEventListenerOptions = { capture: true, passive: true };
  document.addEventListener('scroll', f, options);
  return () => document.removeEventListener('scroll', f, options);
}
