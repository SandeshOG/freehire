<script lang="ts">
  import { goto } from '$app/navigation';
  import { resolve } from '$app/paths';
  import { page } from '$app/state';
  import { api } from '#lib/api.js';
  import { signinUrl } from '#lib/signin.js';
  import { Button } from '#lib/ui/index.js';

  // CareerSpark paywall: the detail load answers 402 when the caller is not a
  // Pro subscriber (or is signed out). Any other status falls back to the
  // generic message — this page only owns the 402.
  const isPaywall = $derived(page.status === 402);

  let busy = $state(false);
  let checkoutError = $state('');

  async function subscribe() {
    busy = true;
    checkoutError = '';
    try {
      const session = await api.razorpayCheckout();
      // The hosted Razorpay page is a full navigation away from the app.
      location.href = session.url;
    } catch (e) {
      // Signed out (the checkout is cookie-only): send them to sign in and
      // back here. Anything else is a real failure — say so, don't retry in
      // a loop.
      if (e instanceof Error && 'status' in e && (e as { status?: number }).status === 401) {
        await goto(signinUrl({ returnTo: page.url.pathname + page.url.search, mode: 'login' }));
        return;
      }
      checkoutError = 'Checkout is unavailable right now — please try again in a moment.';
    } finally {
      busy = false;
    }
  }
</script>

<div class="mx-auto w-full max-w-3xl px-4 py-16 text-center">
  {#if isPaywall}
    <p class="text-xs font-semibold tracking-widest text-muted-foreground uppercase">CareerSpark Pro</p>
    <h1 class="mt-2 text-2xl font-bold tracking-tight sm:text-3xl">This job is for Pro members</h1>
    <p class="mx-auto mt-3 max-w-md text-sm text-muted-foreground sm:text-base">
      Full job details — the complete description, salary, and apply link — are ₹79/month.
      The list and search stay free for everyone.
    </p>
    <div class="mt-6 flex flex-col items-center gap-3">
      <Button variant="primary" onclick={subscribe} disabled={busy}>
        {busy ? 'Opening checkout…' : 'Subscribe — ₹79/month'}
      </Button>
      {#if checkoutError}
        <p class="text-sm text-destructive" role="alert">{checkoutError}</p>
      {/if}
      <p class="text-xs text-muted-foreground">
        Paid securely via Razorpay · UPI, cards &amp; netbanking · cancel anytime
      </p>
    </div>
    <div class="mt-8 flex items-center justify-center gap-4">
      <a href={resolve('/jobs')} class="text-sm font-medium text-foreground hover:underline">Browse free jobs</a>
      <a href={resolve('/my/plan')} class="text-sm font-medium text-foreground hover:underline">My plan</a>
    </div>
  {:else}
    <h1 class="text-2xl font-semibold tracking-tight">{page.status}</h1>
    <p class="mt-2 text-sm text-muted-foreground">
      {page.error?.message ?? 'Something went wrong.'}
    </p>
    <div class="mt-4 flex items-center justify-center gap-4">
      {#if page.status >= 500}
        <Button variant="primary" onclick={() => location.reload()}>Reload</Button>
      {/if}
      <a href={resolve('/jobs')} class="text-sm font-medium text-foreground hover:underline">Browse jobs</a>
    </div>
  {/if}
</div>
