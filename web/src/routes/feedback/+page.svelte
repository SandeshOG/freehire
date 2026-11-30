<script lang="ts">
  import { page } from '$app/state';
  import { resolve } from '$app/paths';
  import { api } from '#lib/api.js';
  import Seo from '#lib/components/Seo.svelte';
  import { Button } from '#lib/ui/index.js';

  // The one feedback form: a problem, an idea, or praise. Public — no sign-in.
  // The server logs the submission for the team; nothing is stored.
  const canonical = $derived(`${page.url.origin}/feedback`);

  let kind = $state<'problem' | 'idea' | 'praise'>('problem');
  let message = $state('');
  let email = $state('');
  // Named formState, not state: a `let state` in a component that calls $state
  // breaks svelte-check — the rune identifier collides with the variable.
  let formState = $state<'idle' | 'sending' | 'sent' | 'error'>('idle');

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    if (formState === 'sending' || !message.trim()) return;
    formState = 'sending';
    try {
      await api.submitSiteFeedback({ kind, message: message.trim(), email: email.trim() || undefined, page: '/feedback' });
      formState = 'sent';
    } catch {
      formState = 'error';
    }
  }
</script>

<Seo
  title="Feedback — CareerSpark"
  description="Found a problem, have an idea, or want to say something went well? Tell us — a person reads it."
  {canonical}
/>

<div class="mx-auto w-full max-w-2xl px-4 py-6">
  <header class="flex flex-col gap-3">
    <p class="font-mono text-xs text-muted-foreground">// feedback</p>
    <h1 class="text-4xl font-semibold leading-none tracking-tighter">Feedback</h1>
    <p class="text-base leading-relaxed text-muted-foreground">
      Found a problem, have an idea, or want to say something went well? Tell us — a person reads it.
    </p>
  </header>

  {#if formState === 'sent'}
    <p class="mt-8 rounded-lg border border-border bg-card px-4 py-3 text-sm" role="status">
      Thanks — your feedback is in. <a href={resolve('/jobs')} class="font-medium underline underline-offset-2">Back to jobs →</a>
    </p>
  {:else}
    <form class="mt-8 flex flex-col gap-4" onsubmit={submit}>
      <label class="flex flex-col gap-1.5 text-sm font-medium">
        What is this about?
        <select
          bind:value={kind}
          class="rounded-lg border border-input bg-transparent px-3 py-2 text-sm text-foreground focus-visible:border-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:bg-input/30"
        >
          <option value="problem">A problem</option>
          <option value="idea">An idea</option>
          <option value="praise">Praise</option>
        </select>
      </label>
      <label class="flex flex-col gap-1.5 text-sm font-medium">
        Your feedback
        <textarea
          bind:value={message}
          required
          maxlength={2000}
          rows={6}
          placeholder="What happened, or what would you change?"
          class="rounded-lg border border-input bg-transparent px-3 py-2 text-sm text-foreground focus-visible:border-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:bg-input/30"
        ></textarea>
      </label>
      <label class="flex flex-col gap-1.5 text-sm font-medium">
        Email <span class="font-normal text-muted-foreground">(optional — only if you want a reply)</span>
        <input
          type="email"
          bind:value={email}
          maxlength={320}
          placeholder="you@example.com"
          class="rounded-lg border border-input bg-transparent px-3 py-2 text-sm text-foreground focus-visible:border-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:bg-input/30"
        />
      </label>
      {#if formState === 'error'}
        <p class="text-sm text-destructive" role="alert">Something went wrong sending that — please try again.</p>
      {/if}
      <div>
        <Button type="submit" variant="primary" disabled={formState === 'sending' || !message.trim()}>
          {formState === 'sending' ? 'Sending…' : 'Send feedback'}
        </Button>
      </div>
    </form>
  {/if}
</div>
