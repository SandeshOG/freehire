// The signed-in user's plan standing — one myPlan read, shared by every surface
// that gates on Pro (match lock, CV workspace lock, nav lock). Mirrors
// profileStore: a UserResource singleton, load-once, dropped on sign-out by the
// shared reset sweep, so a same-tab handoff never sees the previous user's plan.
//
// Callers load it only when signed in (a signed-out load would 401) and treat
// "not loaded yet" as "don't show the score" — the match state stays `loading`
// until the plan settles, so a free viewer never flashes a percent on the way to
// the locked state.
import { api } from '#lib/api.js';
import type { PlanState } from '#lib/types.js';
import { UserResource } from '#lib/userResource.svelte.js';

class PlanStore extends UserResource<PlanState | null> {
  #plan = $state.raw<PlanState | null>(null);

  get plan(): PlanState | null {
    return this.#plan;
  }

  // Pro or Ultra with a live entitlement — the same rule as the Pro-only feed
  // (JobsView), so the two cannot disagree about who is Pro.
  get isPro(): boolean {
    const p = this.#plan;
    return (
      (p?.plan === 'pro' || p?.plan === 'ultra') &&
      (!p.pro_until || new Date(p.pro_until).getTime() > Date.now())
    );
  }

  protected load(): Promise<PlanState | null> {
    return api.myPlan();
  }

  protected apply(plan: PlanState | null) {
    this.#plan = plan;
  }

  protected clearState() {
    this.#plan = null;
  }
}

export const planStore = new PlanStore();
