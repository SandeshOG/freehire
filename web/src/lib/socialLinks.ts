// External profile links shared by every surface that shows the social row
// (Footer, the /signin brand panel) — one place so the URLs can't drift between
// them. Only profiles CareerSpark itself owns belong here: Freehire's LinkedIn
// and Telegram accounts were removed with the B4 branding sweep (no CareerSpark
// equivalents exist yet — do not invent handles, add them here when created).
/** The community invite. Exported because the header menu offers the same room the
 *  footer's socials row does, and it used to carry its own copy of the URL — the
 *  drift this file's own comment warns about, one import away from being real. */
export const DISCORD_URL = 'https://discord.gg/79cgB9RRfx';

export const SOCIAL_LINKS: { provider: string; label: string; href: string }[] = [
  { provider: 'discord', label: 'Discord', href: DISCORD_URL },
];
