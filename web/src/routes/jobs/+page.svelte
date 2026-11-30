<script lang="ts">
  import { page } from '$app/state';
  import JobsView from '#lib/components/JobsView.svelte';
  import Seo from '#lib/components/Seo.svelte';
  import { jobsFeedSeo, jsonLdScript, siteOrganizationJsonLd } from '#lib/seo.js';
  import type { PageData } from './$types';

  let { data }: { data: PageData } = $props();

  const origin = $derived(page.url.origin);
  // Each paginated page is canonical to itself: pointing them all at `/jobs` would
  // declare the deeper rows duplicates of the first twenty, which is how the rows
  // the page links to stop being indexed. Filters too, see jobsFeedSeo. The feed
  // rewrites its filters with replaceState, which moves page.shallow.url, not page.url.
  const seo = $derived(jobsFeedSeo(page.shallow?.url ?? page.url));
  // Page 2 onward says so, or every page competes for one SERP entry under one title.
  const title = $derived(
    data.pageNumber > 1
      ? `Indian jobs — page ${data.pageNumber} · CareerSpark`
      : 'Indian jobs · CareerSpark',
  );
  // Who publishes this. The site-level WebSite + SearchAction pair stays on the
  // homepage, which is the URL search engines treat as the site; the feed names only
  // the publisher, so the entity is stated on the page a searcher actually lands on
  // without the feed claiming to BE the site.
  const jsonLd = $derived(jsonLdScript([siteOrganizationJsonLd(origin)]));
</script>

<Seo
  {title}
  description="Indian jobs from leading Indian job boards and India-filtered company boards — deduplicated and tagged by stack, seniority and location. CareerSpark Pro (₹79/month) unlocks full job details."
  canonical={seo.canonical}
  robots={seo.robots}
/>

<svelte:head>
  <!-- eslint-disable-next-line svelte/no-at-html-tags -- non-executable JSON-LD built by jsonLdScript, which escapes `<`; raw injection is the only way to emit a structured-data <script> -->
  {@html jsonLd}
</svelte:head>

<div class="mx-auto w-full max-w-6xl px-4 py-6">
  <!-- CareerSpark hero: the list is India-only and details are Pro. The h1 stays
       a real heading (search engines and assistive tech), now visible — the feed
       below is the content, this is the frame. -->
  <header class="mb-5">
    <h1 class="text-2xl font-bold tracking-tight sm:text-3xl">Jobs in India</h1>
    <p class="mt-1 text-sm text-muted-foreground sm:text-base">
      Every Indian opening from leading Indian job boards and India-filtered
      company boards — in one feed.
    </p>
    <p class="mt-2 inline-flex items-center gap-1.5 rounded-full border border-border bg-card px-3 py-1 text-xs font-medium">
      <span aria-hidden="true">◆</span>
      Full job details are Pro — ₹79/month, cancel anytime.
      <a href="/my/plan" class="underline underline-offset-2 hover:text-foreground">See plans →</a>
    </p>
  </header>
  <h2 class="sr-only">Job listings</h2>
  <JobsView initial={data.initial} initialParams={data.filterParams} currentPage={data.pageNumber} />
</div>
