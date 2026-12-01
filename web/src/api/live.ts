/**
 * Whether the event stream is connected. Kept apart from events.ts so that
 * queries.ts can read it without importing the stream (which imports the
 * query keys).
 */
let open = false;

export function setStreamOpen(v: boolean): void {
  open = v;
}

export function streamIsOpen(): boolean {
  return open;
}
