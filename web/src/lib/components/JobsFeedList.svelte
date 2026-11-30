<script lang="ts">
  import States from './States.svelte';
  import type { Job } from '#lib/types.js';
  import JobRow from './JobRow.svelte';
  import ProJobCard, { isMaskedJob } from './ProJobCard.svelte';
  import { spendApplyCredit } from '#lib/applyCredits.js';
  import { track } from '#lib/analytics.js';
  import type { JobRowProps } from './JobRow.props';

  // The feed's rows on one surface, or why a page whose search matched shows none.
  let {
    jobs,
    clientMatches,
    minMatch,
    serverMatch,
    holdingOver,
    onHide,
    hideCompany,
  }: {
    jobs: Job[];
    clientMatches: ReadonlyMap<string, JobRowProps['clientMatch']>;
    minMatch: number | null;
    serverMatch: boolean;
    holdingOver: boolean;
    onHide: (slug: string) => void;
    hideCompany: boolean;
  } = $props();

  // A card takes applications through GET /apply/:slug, which spends one of
  // the caller's 3 free applies for today server-side (or bypasses the quota
  // for Pro) and redirects to the employer — the real company link is never in
  // the page. Same condition JobRow uses for its own Apply control.
  const canApply = (job: Job) => (job.apply_url || job.url || job.direct_apply) && !job.closed_at;

  function onDirectApply(job: Job) {
    track('job_apply', { slug: job.public_slug, source: job.source });
    spendApplyCredit();
  }
</script>

{#if jobs.length === 0}
  <!-- The search DID match on this page — the client-side post-filters removed
       every row. Saying "no matching jobs" here would blame the search for the
       reader's own settings, and the two causes are worth telling apart because
       one of them is a slider they can move. The paginator below still renders,
       so this is somewhere to leave rather than a dead end. -->
  <States
    state="empty"
    message={minMatch === null || serverMatch
      ? 'Every job on this page is one you hid.'
      : 'Every job on this page is hidden or below your match threshold.'}
  />
{:else}
  <!-- Busy while held-over rows stand in for a reload underneath them (see
       `holdover`): the rows are real but about to be replaced. -->
  <!-- One list surface with hairline dividers rather than a stack of separately framed
       cards: twenty bordered boxes read as a wall. Round the end rows so popovers can extend past the list. -->
  <div
    class="flex flex-col divide-y divide-border/70 rounded-xl border border-border/70 bg-card"
    aria-busy={holdingOver}
  >
    {#each jobs as job (job.public_slug)}
      {#if isMaskedJob(job)}
        <!-- Masked live row: blurred Pro card, never a JobRow (its title link
             would promise a detail page the server refuses for free callers). -->
        <div class="p-2">
          <ProJobCard {job} />
        </div>
      {:else}
        <JobRow {job} clientMatch={clientMatches.get(job.public_slug)} {onHide} {hideCompany} flat>
          {#snippet footer()}
            {#if canApply(job)}
              <!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- /apply/:slug is a backend route, not a SvelteKit route, so resolve() cannot name it -->
              <a
                href="/apply/{job.public_slug}"
                onclick={() => onDirectApply(job)}
                class="inline-flex items-center gap-1.5 rounded-md bg-brand px-3 py-1.5 text-sm font-medium text-brand-foreground transition-opacity hover:opacity-90"
              >
                Direct Apply Link
              </a>
            {/if}
          {/snippet}
        </JobRow>
      {/if}
    {/each}
  </div>
{/if}
