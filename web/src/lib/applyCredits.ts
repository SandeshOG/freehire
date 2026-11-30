// CareerSpark's free applies: 3 direct applies per UTC day. The server enforces
// the quota (GET /apply/:slug spends one, 402 once spent); this is only the
// display count for the feed's credits pill. It lives in localStorage under
// a day key and resets with the day, and is synced from the server read
// (GET /api/v1/applies-left) whenever the feed mounts — the server count wins
// when it is higher, so the pill can only understate, never grant. Refresh /
// VPN / clear-cache never restores a spent credit server-side.

export const FREE_APPLIES_PER_DAY = 3;

function dayKey(now = new Date()): string {
  return `cs:apply-credits:${now.toISOString().slice(0, 10)}`;
}

function readUsed(now = new Date()): number {
  try {
    return Number(localStorage.getItem(dayKey(now)) ?? 0) || 0;
  } catch {
    return 0;
  }
}

/** Free applies left today, from this browser's own count of /apply clicks. */
export function creditsLeft(now = new Date()): number {
  return Math.max(0, FREE_APPLIES_PER_DAY - readUsed(now));
}

/** Record one spent free apply (call when an /apply link is followed). */
export function spendApplyCredit(now = new Date()): void {
  try {
    localStorage.setItem(dayKey(now), String(readUsed(now) + 1));
    window.dispatchEvent(new CustomEvent('cs:apply-credit-spent'));
  } catch {
    // Storage disabled: the pill just keeps showing 3; the server still enforces.
  }
}

/** Sync the display count from the server (GET /api/v1/applies-left). Silent
 *  no-op on any failure, for unlimited Pro, or when the endpoint is absent —
 *  the local count stands and the server still enforces. */
export async function syncCreditsFromServer(now = new Date()): Promise<void> {
  try {
    const res = await fetch('/api/v1/applies-left', { credentials: 'include' });
    if (!res.ok) return;
    const data = (await res.json())?.data;
    if (!data || data.unlimited) return;
    const left = Math.max(0, Math.min(FREE_APPLIES_PER_DAY, Number(data.applies_left ?? FREE_APPLIES_PER_DAY)));
    const used = FREE_APPLIES_PER_DAY - left;
    // Take the higher used count of the two sources: spends on another device
    // (or before a cache clear) must not make the pill overstate.
    localStorage.setItem(dayKey(now), String(Math.max(readUsed(now), used)));
    window.dispatchEvent(new CustomEvent('cs:apply-credit-spent'));
  } catch {
    // Offline / endpoint absent: keep the local count.
  }
}
