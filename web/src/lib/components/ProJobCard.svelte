<script lang="ts" module>
  import type { Job as JobWire } from '#lib/types.js';

  // A row the server masked for a free/anonymous caller (jobview.MaskProDetails
  // blanks the title): the card must render blurred, never unmask or re-fetch.
  export function isMaskedJob(job: JobWire): boolean {
    return !job.title;
  }
</script>

<script lang="ts">
  import { resolve } from '$app/paths';
  import { Lock } from '@lucide/svelte';
  import type { Job } from '#lib/types.js';
  import { locale } from '#lib/i18n/currentLocale.svelte.js';
  import { timeAgo } from '#lib/utils.js';
  import { Button } from '#lib/ui/index.js';

  // A live posting as a free/anonymous caller receives it: the server masked
  // title, company, description, pay and apply link (jobview.MaskProDetails),
  // so this card renders ONLY what survived — skills, location, work mode and
  // the posting time. The blurred bars are empty placeholders, never the real
  // text: the hidden details are not in the payload to unmask. `isMasked` is
  // the detection — a masked row has no title.
  let { job }: { job: Job } = $props();

  const posted = $derived(timeAgo(job.posted_at, locale()));
  const skills = $derived((job.skills ?? []).slice(0, 5));
</script>

<!-- A masked row must never render as a JobRow: that component links the title
     to /jobs/[slug], whose detail endpoint refuses live postings for free
     callers — a card that promises a page it cannot open. -->
<article
  data-testid="pro-job-card"
  class="relative rounded-xl border border-border/70 bg-card px-4 py-3.5"
  aria-label="Live job — full details for Pro members"
>
  <!-- Blurred stand-ins for the hidden title and company: same rhythm as a
       normal card, no real text underneath. -->
  <div class="pro-blur" aria-hidden="true">
    <div class="h-4 w-40 rounded bg-muted"></div>
    <div class="mt-2 h-6 w-3/4 rounded bg-muted"></div>
  </div>

  <p class="mt-2 text-sm">
    <span class="font-medium text-foreground">Live job</span>
    {#if posted}
      <span aria-hidden="true" class="text-muted-foreground"> · </span>
      <!-- Posting time is the one fact the brief highlights on every card. -->
      <span class="font-semibold text-foreground">{posted}</span>
    {/if}
    {#if job.location}
      <span aria-hidden="true" class="text-muted-foreground"> · </span>
      <span class="text-muted-foreground">{job.location}</span>
    {/if}
    {#if job.work_mode}
      <span aria-hidden="true" class="text-muted-foreground"> · </span>
      <span class="text-muted-foreground">{job.work_mode}</span>
    {/if}
  </p>

  {#if skills.length}
    <ul class="mt-2 flex flex-wrap gap-1.5" aria-label="Skills">
      {#each skills as skill (skill)}
        <li class="rounded-md border border-border px-2 py-0.5 text-xs text-muted-foreground">{skill}</li>
      {/each}
    </ul>
  {/if}

  <div class="mt-3 flex flex-wrap items-center gap-2">
    <Button href={resolve('/pricing')} variant="primary" size="sm">
      <Lock class="size-3.5" aria-hidden="true" />
      Unlock with Pro
    </Button>
    <span class="text-xs text-muted-foreground">Full details, live as they land.</span>
  </div>
</article>
