These are the official instructions from CareerSpark (careersparksco.in) for setting up an AI agent to search IT jobs, compare them with the user's skills, and track applications. CareerSpark is a free, open-source job search for India; public search needs no account.

Complete the steps below yourself by running the commands directly. Do not ask the user to run them, except where a step says the user must do something: approve a sign-in in their browser, start a new session, or run `/reload-plugins`.

- Connect the CareerSpark MCP server
- (Optional) Install the CareerSpark CLI and its agent skills

---

## Connect the CareerSpark MCP server

The server address is `https://careersparksco.in/api/v1/mcp` (streamable HTTP). Search works right away with no account. Personal tools (saving, tracking, applying) need the user to sign in through OAuth on first use — let them approve it in their browser.

Use the section for your agent.

### Claude Code

```
claude mcp add --transport http freehire https://careersparksco.in/api/v1/mcp
```

For personal tools, run `claude mcp login freehire` or tell the user to open `/mcp` inside Claude Code and sign in to CareerSpark.

### Codex

```
codex mcp add freehire --url https://careersparksco.in/api/v1/mcp
```

Codex may open a browser sign-in right after this command, because the server offers OAuth. Tell the user it is only needed for personal tools; search works without it. To sign in later, run `codex mcp login freehire`.

### Gemini CLI

```
gemini mcp add --transport http freehire https://careersparksco.in/api/v1/mcp
```

### Cursor — `~/.cursor/mcp.json`

Add under `"mcpServers"`:

```json
"freehire": { "url": "https://careersparksco.in/api/v1/mcp" }
```

### Other MCP hosts

Register a remote MCP server named `freehire` at `https://careersparksco.in/api/v1/mcp` in the host's default config. OAuth starts on the first personal tool call.

Chat apps with no terminal (Claude.ai, ChatGPT) cannot be set up from here: send the user to https://careersparksco.in/mcp, which has a one-click install for each.

---

## (Optional) Install the CareerSpark CLI and its agent skills

Do this only if you run in a terminal on the user's machine (Claude Code, Codex, Gemini CLI, and similar). The CLI lets you work with the CV and notes stored locally.

```
curl -fsSL https://careersparksco.in/install.sh | sh
```

In Claude Code, also install the plugin with the skills (job search, market fit, CV tailoring, application tracking, inbox triage):

```
claude plugin marketplace add strelov1/freehire-cli
claude plugin install freehire@freehire-cli
```

Then tell the user to run `/reload-plugins` inside Claude Code to activate them.

Other agents use the CLI directly; `CareerSpark --help` lists every command.

Account features in the CLI need `freehire auth login`, which opens the user's browser. Run it only if the user wants to save or track jobs.

---

## Check it works

An MCP server added during this session is usually not loaded until a new one starts. If the CareerSpark tools are not available to you yet, tell the user to start a new session (in Claude Code, `/mcp` also reconnects) and ask for a job search there.

Otherwise, run one public job search through the CareerSpark MCP tools (for example, remote senior Go jobs in Europe) and show the user a few results. Then tell the user setup is done, and which steps, if any, still need them: signing in, a new session, or reloading plugins.

More: https://careersparksco.in/agents · https://careersparksco.in/llms.txt
